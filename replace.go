package regexp2

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"unicode/utf8"
	"unsafe"

	"github.com/ad3n/regexp2/v2/helpers"
	"github.com/ad3n/regexp2/v2/syntax"
)

const (
	maxCachedReplaceParts = 1024
	maxEvaluatorMatches   = 128
	maxEvaluatorGroups    = 256
	maxEvaluatorInts      = 1024
	replaceSpecials       = 4
	replaceLeftPortion    = -1
	replaceRightPortion   = -2
	replaceLastGroup      = -3
	replaceWholeString    = -4
)

type (
	// MatchEvaluator is a function that takes a match and returns a replacement string to be used
	MatchEvaluator func(Match) string

	evaluatorRoot struct {
		capture [1]Capture
		groups  [1][]int
		values  [2]int
	}

	evaluatorPair struct {
		capture [1]Capture
		groups  [2][]int
		values  [4]int
	}

	evaluatorBatch struct {
		counts  []int
		pairs   []evaluatorPair
		single  []evaluatorRoot
		roots   []Capture
		groups  [][]int
		values  []int
		current Match
		started bool
	}

	rtlReplacementText struct {
		runes  []rune
		mapper stringByteMapper
		ascii  bool
		valid  bool
	}
)

// Three very similar algorithms appear below: replace (pattern),
// replace (evaluator), and split.

func writeRunes(buf *bytes.Buffer, text []rune, start, end int) {
	for i := start; i < end; i++ {
		buf.WriteRune(text[i])
	}
}

func writeInputSpan(buf *bytes.Buffer, input string, d *decodedInput, start, end int) {
	// Equal byte/rune lengths can include invalid UTF-8, which must be re-encoded.
	if d.ascii {
		buf.WriteString(input[start:end])
	} else {
		writeRunes(buf, d.runes, start, end)
	}
}

func compactBalancedMatches(m *Match) {
	for cap := 0; cap < len(m.matchcount); cap++ {
		limit := m.matchcount[cap] * 2
		matcharray := m.matches[cap]

		var i, j int
		for i = 0; i < limit; i++ {
			if matcharray[i] < 0 {
				break
			}
		}

		for j = i; i < limit; i++ {
			if matcharray[i] < 0 {
				j--
			} else {
				if i != j {
					matcharray[j] = matcharray[i]
				}
				j++
			}
		}

		m.matchcount[cap] = j / 2
	}
	m.balancing = false
}

func replace(regex *Regexp, data *syntax.ReplacerData, input string, startAt, count int, dst *[]byte) (string, error) {
	if count < -1 {
		return "", errors.New("count too small")
	}
	if count == 0 {
		return input, nil
	}

	if regex.RightToLeft() {
		return replaceRunnerRTL(regex, data, input, startAt, count, dst)
	}

	return replaceRunnerLTR(regex, data, input, startAt, count, dst)
}

func (regex *Regexp) putReplaceRunner(runner *Runner, parts []string) {
	limit := regex.optimizations.MaxCachedReplaceBufferLength
	if cap(parts) <= maxCachedReplaceParts && keepCacheBytes(limit, cap(parts)*int(unsafe.Sizeof(""))) {
		clear(parts)
		runner.replaceParts = parts[:0]
	}

	regex.putRunner(runner)
}

func (re *Regexp) replaceFunc(dst *[]byte, input string, evaluator MatchEvaluator, startAt, count int) (string, error) {
	if count < -1 {
		return "", errors.New("count too small")
	}
	if count == 0 {
		return input, nil
	}

	if re.evaluatorKind == syntax.NtOne && re.capsize == 1 && re.evaluatorRune < utf8.RuneSelf &&
		startAt < 0 && len(input) <= inlineEvaluatorRunes && re.MatchTimeout == math.MaxInt64 {
		if result, ok := re.replaceSingleASCII(dst, input, evaluator); ok {
			return result, nil
		}
	}

	candidate, ok, err := re.findStringMatchStart(input, startAt)
	if err != nil {
		return "", err
	}
	if !ok {
		return input, nil
	}

	d := re.decodeStringInput(input, candidate)
	runner := re.getRunner()
	defer re.putRunner(runner)

	origin := re.stringSearchOrigin(input, startAt, d.runeStart)
	m, err := runner.firstEvaluatorMatch(d, origin, re.MatchTimeout)
	if err != nil || m == nil {
		d.release()
		if err != nil {
			return "", err
		}
		return input, nil
	}

	if d.pooled != nil {
		pooledMatchRuneBuffers.detach(d.pooled, cap(d.runes))
	}

	var batch evaluatorBatch
	text := batch.firstText(len(m.matchcount))
	text.resetString(input, d.runes, d.runeOffset, d.byteOffset)
	text.initialCaptureUsed = true
	text.ensureByteOffsets()
	m.text = text
	m.RuneIndex += d.runeOffset
	batch.current = *m
	batch.current.regex = re
	batch.current.balancing = false

	if m.RuneIndex == 0 && m.RuneLength == len(d.runes) && re.wholeMatchIsFinal(input, count) {
		return batch.evaluate(evaluator, m, 0, 0, 1), nil
	}

	if dst != nil {
		out, err := runner.appendEvaluated(*dst, input, evaluator, &batch, m, d.runeStart, count)
		if err != nil {
			return "", err
		}

		*dst = out
		return "", nil
	}

	var scratch [128]byte
	buf, handle := re.evaluatorBuffer(scratch[:0], len(input))
	if handle != nil {
		defer pooledByteBuffers.put(handle)
	}

	out, err := runner.appendEvaluated(buf, input, evaluator, &batch, m, d.runeStart, count)
	if err != nil {
		return "", err
	}
	if string(out) == input {
		return input, nil
	}

	return string(out), nil
}

func (re *Regexp) wholeMatchIsFinal(input string, count int) bool {
	return count == 1 || len(input) == 0 ||
		(re.code != nil && re.code.FindOptimizations != nil && re.code.FindOptimizations.MinRequiredLength > 0)
}

func (re *Regexp) evaluatorBuffer(scratch []byte, size int) ([]byte, *[]byte) {
	if size <= cap(scratch) {
		return scratch, nil
	}

	limit := re.optimizations.MaxCachedReplaceBufferLength
	if pooledByteBuffers.poolIndex(size, limit) < 0 {
		size = 0
	}

	pooled, handle := pooledByteBuffers.get(size, limit)
	if handle == nil {
		return scratch, nil
	}

	return pooled[:0], handle
}

func (runner *Runner) appendEvaluated(dst []byte, input string, evaluator MatchEvaluator, batch *evaluatorBatch, m *Match, previous, count int) ([]byte, error) {
	re := batch.current.regex
	text := m.text
	var err error
	rtl := re.RightToLeft()
	cursor := 0
	if rtl {
		cursor = -1
	}
	var last, suffix string

	out := dst
	for m != nil {
		start := m.RuneIndex - text.runeOffset
		end := start + m.RuneLength
		if text.byteOffsets == nil {
			start += text.byteOffset
			end += text.byteOffset
		} else {
			start = text.byteOffset + text.byteOffsets[start]
			end = text.byteOffset + text.byteOffsets[end]
		}

		if rtl {
			value := batch.evaluate(evaluator, m, m.textpos, previous-m.textpos, count)
			if cursor < 0 {
				last, suffix = value, input[end:]
			} else {
				out = appendRTLFragment(out, value, input[end:cursor])
			}
			cursor = start
		} else {
			out = append(out, input[cursor:start]...)
			out = append(out, batch.evaluate(evaluator, m, len(text.runes)-m.textpos, m.textpos-previous, count)...)
			cursor = end
		}

		count--
		if count == 0 {
			break
		}
		previous = m.textpos
		if re.evaluatorKind != 0 && re.MatchTimeout == math.MaxInt64 {
			if !runner.nextEvaluatorMatch(m, rtl) {
				break
			}
			continue
		}

		m, err = runner.scan(text.runes, text, previous, previous, m.RuneLength, scanCaptures, re.MatchTimeout)
		if err != nil {
			return dst, err
		}
	}

	if rtl {
		out = finishRTLAppend(out, len(dst), input[:cursor])
		out = append(out, last...)
		return append(out, suffix...), nil
	}

	return append(out, input[cursor:]...), nil
}

func appendRTLFragment(out []byte, value, gap string) []byte {
	offset := len(out)
	out = append(out, value...)
	out = append(out, gap...)
	slices.Reverse(out[offset:])
	return out
}

func finishRTLAppend(out []byte, base int, prefix string) []byte {
	slices.Reverse(out[base:])
	if len(prefix) == 0 {
		return out
	}

	if len(out) == base {
		return append(out, prefix...)
	}

	out = slices.Grow(out, len(prefix))
	end := len(out)
	out = out[:end+len(prefix)]
	copy(out[base+len(prefix):], out[base:end])
	copy(out[base:], prefix)
	return out
}

func (b *evaluatorBatch) firstText(groups int) *matchText {
	if groups == 1 {
		storage := new(struct {
			matchText
			root  [1]evaluatorRoot
			count [1]int
		})
		storage.count[0] = 1
		b.counts = storage.count[:]
		b.single = storage.root[:]
		return &storage.matchText
	}

	storage := new(struct {
		matchText
		intervals [2][]int
		values    [6]int
		counts    [3]int
	})
	b.roots = storage.initialCapture[:]
	if groups <= len(storage.intervals) {
		// Retained matches share immutable counts for a present [1,1]
		// or absent [1,0] second group.
		storage.counts = [3]int{1, 1, 0}
		b.counts = storage.counts[:]
		b.groups = storage.intervals[:]
		b.values = storage.values[:]
	} else {
		b.groups = make([][]int, groups)
	}
	return &storage.matchText
}

func (b *evaluatorBatch) size(remaining, step, count, groups int) int {
	size := 1 + remaining/max(1, step)
	if count > 0 {
		size = min(size, count)
	}

	if size > maxEvaluatorMatches && !b.started {
		size = 2
	}

	b.started = true
	return min(size, maxEvaluatorMatches, max(1, maxEvaluatorGroups/groups))
}

func (b *evaluatorBatch) evaluate(evaluator MatchEvaluator, m *Match, remaining, step, count int) string {
	if m.balancing {
		compactBalancedMatches(m)
	}

	out := &b.current
	out.Capture = m.Capture
	out.textpos = m.textpos
	n := len(m.matchcount)
	if n == 1 && m.matchcount[0] == 1 {
		if len(b.single) == 0 {
			b.single = make([]evaluatorRoot, b.size(remaining, step, count, n))
		}

		root := &b.single[0]
		b.single = b.single[1:]
		root.capture[0] = m.Capture
		root.values = [2]int{m.matches[0][0], m.matches[0][1]}
		root.groups[0] = root.values[:]
		out.Captures = root.capture[:]
		out.matches = root.groups[:]
		out.matchcount = b.counts
		return evaluator(*out)
	}

	if n == 2 && m.matchcount[0] == 1 && m.matchcount[1] <= 1 && len(b.roots) == 0 {
		if len(b.pairs) == 0 {
			b.pairs = make([]evaluatorPair, b.size(remaining, step, count, n))
		}

		pair := &b.pairs[0]
		b.pairs = b.pairs[1:]
		pair.capture[0] = m.Capture
		pair.values[0], pair.values[1] = m.matches[0][0], m.matches[0][1]
		pair.groups[0] = pair.values[:2:2]
		out.matchcount = b.counts[1:]
		if m.matchcount[1] == 1 {
			pair.values[2], pair.values[3] = m.matches[1][0], m.matches[1][1]
			pair.groups[1] = pair.values[2:]
			out.matchcount = b.counts[:2:2]
		}

		out.Captures = pair.capture[:]
		out.matches = pair.groups[:]
		return evaluator(*out)
	}

	needed := n
	for _, c := range m.matchcount {
		needed += 2 * c
	}

	if len(b.roots) == 0 {
		size := b.size(remaining, step, count, n)
		b.roots = make([]Capture, size)
		b.groups = make([][]int, size*n)
	}

	if len(b.values) < needed {
		b.values = make([]int, needed*min(len(b.roots), max(1, maxEvaluatorInts/needed)))
	}

	out.Captures = b.roots[:1:1]
	out.Captures[0] = out.Capture
	b.roots = b.roots[1:]
	out.matches = b.groups[:n:n]
	b.groups = b.groups[n:]
	out.matchcount = b.values[:n:n]
	copy(out.matchcount, m.matchcount)
	b.values = b.values[n:]
	for i, c := range m.matchcount {
		length := 2 * c
		out.matches[i] = b.values[:length:length]
		copy(out.matches[i], m.matches[i][:length])
		b.values = b.values[length:]
	}

	return evaluator(*out)
}

// matchInputSpan returns the UTF-8 byte range of m in its original string input.
func matchInputSpan(m *Match) (start, end int) {
	if m.text != nil && m.text.hasStringInput {
		start, length := m.ByteRange()
		return start, start + length
	}
	return m.RuneIndex, m.RuneIndex + m.RuneLength
}

func replacementResult(buf *bytes.Buffer, input string) string {
	if string(buf.Bytes()) == input {
		return input
	}

	return buf.String()
}

func replacementBuffer(dst *[]byte, size, limit int) (bytes.Buffer, *[]byte) {
	if dst != nil {
		return *bytes.NewBuffer(*dst), nil
	}

	return getPooledReplaceBuffer(size, limit)
}

func finishReplacement(dst *[]byte, buf *bytes.Buffer, input string, data *syntax.ReplacerData) string {
	if dst != nil {
		*dst = buf.Bytes()
		return ""
	}

	if len(data.Rules) == 1 && data.Rules[0] >= 0 {
		literal := data.Strings[data.Rules[0]]
		if string(buf.Bytes()) == literal {
			return literal
		}
	}

	return replacementResult(buf, input)
}

func replaceRunnerLTR(regex *Regexp, data *syntax.ReplacerData, input string, startAt, count int, dst *[]byte) (string, error) {
	if startAt > len(input) {
		return "", errors.New("startAt must be less than the length of the input string")
	}
	// Short inputs are cheaper to decode directly. For longer inputs, validate
	// startAt before rejecting a miss. Keep the original scan start: anchors
	// and replacement rules may need context before the candidate.
	if len(input) >= helpers.ASCIISearchMin {
		if _, ok, err := regex.findStringMatchStart(input, startAt); err != nil {
			return "", err
		} else if !ok {
			return input, nil
		}
	}

	runner := regex.getRunner()
	d := decodeInput(input, startAt, 0, regex.optimizations.MaxCachedRuneBufferLength)
	text := d.runes
	textInfo := runner.stringMatchText(input, text, 0, 0)
	defer func() {
		regex.putRunner(runner)
		d.release()
	}()
	runeStart := d.runeStart
	if startAt >= 0 && runeStart < 0 {
		return "", errors.New("startAt must align to the start of a valid rune in the input string")
	}
	if runeStart < 0 {
		runeStart = 0
	}

	m, err := runner.scan(text, textInfo, runeStart, runeStart, -1, scanCaptures, regex.MatchTimeout)
	if err != nil {
		return "", err
	}
	if m == nil {
		return input, nil
	}

	limit := regex.optimizations.MaxCachedReplaceBufferLength
	buf, pooledBuf := replacementBuffer(dst, len(input), limit)
	if pooledBuf != nil {
		defer putPooledReplaceBuffer(&buf, pooledBuf, limit)
	}

	prevat := 0
	for m != nil {
		if m.balancing {
			compactBalancedMatches(m)
		}

		local := m.runeSliceIndex()
		if local != prevat {
			writeInputSpan(&buf, input, &d, prevat, local)
		}
		prevat = local + m.RuneLength
		replacementImpl(data, &buf, m, input, &d)

		count--
		if count == 0 {
			break
		}

		m, err = runner.scan(text, textInfo, m.textpos, m.textpos, m.RuneLength, scanCaptures, regex.MatchTimeout)
		if err != nil {
			return "", err
		}
	}

	if prevat < len(text) {
		writeInputSpan(&buf, input, &d, prevat, len(text))
	}
	return finishReplacement(dst, &buf, input, data), nil
}

func replaceRunnerRTL(regex *Regexp, data *syntax.ReplacerData, input string, startAt, count int, dst *[]byte) (string, error) {
	if startAt > len(input) {
		return "", errors.New("startAt must be less than the length of the input string")
	}

	runner := regex.getRunner()
	d := decodeInput(input, startAt, 0, regex.optimizations.MaxCachedRuneBufferLength)
	text := d.runes
	textInfo := runner.stringMatchText(input, text, 0, 0)
	parts := runner.replaceParts
	runner.replaceParts = nil
	limit := regex.optimizations.MaxCachedReplaceBufferLength
	defer func() {
		regex.putReplaceRunner(runner, parts)
		d.release()
	}()

	runeStart := d.runeStart
	if startAt >= 0 && runeStart < 0 {
		return "", errors.New("startAt must align to the start of a valid rune in the input string")
	}
	if runeStart < 0 {
		runeStart = len(text)
	}

	m, err := runner.scan(text, textInfo, runeStart, runeStart, -1, scanCaptures, regex.MatchTimeout)
	if err != nil {
		return "", err
	}
	if m == nil {
		return input, nil
	}

	buf, pooledBuf := replacementBuffer(dst, len(input), limit)
	if pooledBuf != nil {
		defer putPooledReplaceBuffer(&buf, pooledBuf, limit)
	}

	source := rtlReplacementText{
		runes: text,
		ascii: d.ascii,
		valid: d.ascii || utf8.ValidString(input),
		mapper: stringByteMapper{
			input:   input,
			runePos: len(text),
			bytePos: len(input),
		},
	}

	prevat := len(text)
	literalReplacement := len(data.Rules) == 1 && data.Rules[0] >= 0

	for m != nil {
		if m.balancing {
			compactBalancedMatches(m)
		}

		local := m.runeSliceIndex()
		if end := local + m.RuneLength; end != prevat {
			parts = append(parts, source.span(end, prevat))
		}

		prevat = local
		switch {
		case literalReplacement:
			parts = append(parts, data.Strings[data.Rules[0]])
		default:
			parts = replacementImplRTL(data, parts, m, &source)
		}

		count--
		if count == 0 {
			break
		}

		m, err = runner.scan(text, textInfo, m.textpos, m.textpos, m.RuneLength, scanCaptures, regex.MatchTimeout)
		if err != nil {
			return "", err
		}
	}

	if prevat > 0 {
		buf.WriteString(source.span(0, prevat))
	}

	for _, part := range slices.Backward(parts) {
		buf.WriteString(part)
	}

	return finishReplacement(dst, &buf, input, data), nil
}

// Given a Match, emits into the StringBuilder the evaluated
// substitution pattern.
func replacementImpl(data *syntax.ReplacerData, buf *bytes.Buffer, m *Match, input string, d *decodedInput) {
	for _, r := range data.Rules {

		if r >= 0 { // string lookup
			buf.WriteString(data.Strings[r])
		} else if r < -replaceSpecials { // group lookup
			m.groupValueAppendToBuf(-replaceSpecials-1-r, buf, input, d)
		} else {
			switch -replaceSpecials - 1 - r { // special insertion patterns
			case replaceLeftPortion:
				writeInputSpan(buf, input, d, 0, m.runeSliceIndex())
			case replaceRightPortion:
				writeInputSpan(buf, input, d, m.runeSliceIndex()+m.RuneLength, len(d.runes))
			case replaceLastGroup:
				m.groupValueAppendToBuf(m.GroupCount()-1, buf, input, d)
			case replaceWholeString:
				writeInputSpan(buf, input, d, 0, len(d.runes))
			}
		}
	}
}

func (t *rtlReplacementText) span(start, end int) string {
	if t.ascii {
		return t.mapper.input[start:end]
	}

	if !t.valid {
		return string(t.runes[start:end])
	}

	byteEnd := t.mapper.byteIndex(end)
	if start == 0 {
		return t.mapper.input[:byteEnd]
	}

	return t.mapper.input[t.mapper.byteIndex(start):byteEnd]
}

func (t *rtlReplacementText) group(m *Match, group int) string {
	if m.matchcount[group] == 0 {
		return ""
	}

	start := m.matchIndex(group)
	return t.span(start, start+m.matchLength(group))
}

func replacementImplRTL(data *syntax.ReplacerData, parts []string, m *Match, source *rtlReplacementText) []string {
	for _, r := range slices.Backward(data.Rules) {
		switch {
		case r >= 0:
			parts = append(parts, data.Strings[r])
		case r < -replaceSpecials:
			parts = append(parts, source.group(m, -replaceSpecials-1-r))
		default:
			switch -replaceSpecials - 1 - r {
			case replaceLeftPortion:
				parts = append(parts, source.span(0, m.runeSliceIndex()))
			case replaceRightPortion:
				parts = append(parts, source.span(m.runeSliceIndex()+m.RuneLength, len(source.runes)))
			case replaceLastGroup:
				parts = append(parts, source.group(m, m.GroupCount()-1))
			case replaceWholeString:
				parts = append(parts, source.span(0, len(source.runes)))
			}
		}
	}

	return parts
}

// ReplaceViewFunc replaces matches with the strings returned by evaluator.
// It uses the same startAt byte offset and count as ReplaceFunc. The callback
// runs in search order and may only use its MatchView until it returns.
// GroupRange reports rune offsets relative to the original input.
func (re *Regexp) ReplaceViewFunc(input string, evaluator func(MatchView) string, startAt, count int) (string, error) {
	return re.replaceViewFunc(nil, input, evaluator, startAt, count)
}

// AppendReplaceViewFunc appends replacements in input order, invoking evaluator
// in search order. Each view is valid only during its callback. GroupRange
// reports rune offsets in input. On error the original dst is returned.
func (re *Regexp) AppendReplaceViewFunc(dst []byte, input string, evaluator func(MatchView) string, startAt, count int) ([]byte, error) {
	result, err := re.replaceViewFunc(&dst, input, evaluator, startAt, count)
	if err != nil {
		return dst, err
	}

	return append(dst, result...), nil
}

func (re *Regexp) replaceViewFunc(dst *[]byte, input string, evaluator func(MatchView) string, startAt, count int) (string, error) {
	if evaluator == nil {
		return "", errors.New("regexp2: nil match evaluator")
	}
	if count < -1 {
		return "", errors.New("count too small")
	}
	if count == 0 {
		return input, nil
	}

	_, ok, err := re.findStringMatchStart(input, startAt)
	if err != nil {
		return "", err
	}
	if !ok {
		return input, nil
	}

	d := decodeInput(input, startAt, 0, re.optimizations.MaxCachedRuneBufferLength)
	runner := re.getRunner()
	defer func() {
		re.putRunner(runner)
		d.release()
	}()

	pos := d.runeStart
	if pos < 0 {
		pos = 0
		if re.RightToLeft() {
			pos = len(d.runes)
		}
	}

	m, err := runner.scan(d.runes, nil, pos, pos, -1, scanCaptures, re.MatchTimeout)
	if err != nil {
		return "", err
	}
	if m == nil {
		return input, nil
	}
	if m.RuneIndex == 0 && m.RuneLength == len(d.runes) && re.wholeMatchIsFinal(input, count) {
		return evaluator(MatchView{match: m}), nil
	}

	if dst != nil {
		out, err := runner.appendViewMatches(*dst, input, evaluator, &d, m, count)
		if err != nil {
			return "", err
		}

		*dst = out
		return "", nil
	}

	var scratch [128]byte
	buf, handle := re.evaluatorBuffer(scratch[:0], len(input))
	if handle != nil {
		defer pooledByteBuffers.put(handle)
	}

	out, err := runner.appendViewMatches(buf, input, evaluator, &d, m, count)
	if err != nil {
		return "", err
	}
	if string(out) == input {
		return input, nil
	}

	return string(out), nil
}

func (runner *Runner) appendViewMatches(dst []byte, input string, evaluator func(MatchView) string, d *decodedInput, m *Match, count int) ([]byte, error) {
	rtl := runner.re.RightToLeft()
	mapper := stringByteMapper{input: input}
	cursor := 0
	if rtl {
		cursor = len(input)
		mapper.runePos = len(d.runes)
		mapper.bytePos = cursor
	}

	out := dst
	for m != nil {
		start, end := m.RuneIndex, m.RuneIndex+m.RuneLength
		if !d.ascii {
			if rtl {
				end = mapper.byteIndex(end)
				start = mapper.byteIndex(start)
			} else {
				start = mapper.byteIndex(start)
				end = mapper.byteIndex(end)
			}
		}

		value := evaluator(MatchView{match: m})
		if rtl {
			out = appendRTLFragment(out, value, input[end:cursor])
			cursor = start
		} else {
			out = append(out, input[cursor:start]...)
			out = append(out, value...)
			cursor = end
		}

		count--
		if count == 0 {
			break
		}
		var err error
		m, err = runner.scan(d.runes, nil, m.textpos, m.textpos, m.RuneLength, scanCaptures, runner.re.MatchTimeout)
		if err != nil {
			return dst, err
		}
	}

	if rtl {
		return finishRTLAppend(out, len(dst), input[:cursor]), nil
	}

	return append(out, input[cursor:]...), nil
}
