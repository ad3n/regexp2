package regexp2

import (
	"bytes"
	"errors"
	"slices"
	"unicode/utf8"
	"unsafe"

	"github.com/ad3n/regexp2/v2/helpers"
	"github.com/ad3n/regexp2/v2/syntax"
)

const (
	maxCachedReplaceParts = 1024
	replaceSpecials       = 4
	replaceLeftPortion    = -1
	replaceRightPortion   = -2
	replaceLastGroup      = -3
	replaceWholeString    = -4
)

type (
	// MatchEvaluator is a function that takes a match and returns a replacement string to be used
	MatchEvaluator func(Match) string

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

func writeUnmatched(buf *bytes.Buffer, input string, d *decodedInput, start, end int) {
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

// Replace Replaces all occurrences of the regex in the string with the
// replacement pattern.
//
// Note that the special case of no matches is handled on its own:
// with no matches, the input string is returned unchanged.
// The right-to-left case is split out because StringBuilder
// doesn't handle right-to-left string building directly very well.
func replace(regex *Regexp, data *syntax.ReplacerData, evaluator MatchEvaluator, input string, startAt, count int) (string, error) {
	if count < -1 {
		return "", errors.New("count too small")
	}
	if count == 0 {
		return input, nil
	}

	if evaluator == nil {
		if !regex.RightToLeft() {
			return replaceRunnerLTR(regex, data, input, startAt, count)
		}
		return replaceRunnerRTL(regex, data, input, startAt, count)
	}

	m, err := regex.FindStringMatchStartingAt(input, startAt)

	if err != nil {
		return "", err
	}
	if m == nil {
		return input, nil
	}

	var scratch [64]byte
	if len(input) <= len(scratch) {
		return replaceEvaluated(regex, evaluator, input, count, m, bytes.NewBuffer(scratch[:0]))
	}

	limit := regex.optimizations.MaxCachedReplaceBufferLength
	buf, pooledBuf := getPooledReplaceBuffer(0, limit)
	if pooledBuf != nil {
		defer putPooledReplaceBuffer(&buf, pooledBuf, limit)
	}

	return replaceEvaluated(regex, evaluator, input, count, m, &buf)
}

func replaceEvaluated(regex *Regexp, evaluator MatchEvaluator, input string, count int, m *Match, buf *bytes.Buffer) (string, error) {
	var err error

	if !regex.RightToLeft() {
		prevat := 0
		for m != nil {
			start, end := matchInputSpan(m)
			if start > prevat {
				buf.WriteString(input[prevat:start])
			}
			prevat = end
			buf.WriteString(evaluator(*m))

			count--
			if count == 0 {
				break
			}
			m, err = regex.FindNextMatch(m)
			if err != nil {
				return "", err
			}
		}

		if prevat < len(input) {
			buf.WriteString(input[prevat:])
		}
	} else {
		prevat := len(input)
		var al []string

		for m != nil {
			start, end := matchInputSpan(m)
			if end < prevat {
				al = append(al, input[end:prevat])
			}
			prevat = start
			al = append(al, evaluator(*m))

			count--
			if count == 0 {
				break
			}
			m, err = regex.FindNextMatch(m)
			if err != nil {
				return "", err
			}
		}

		if prevat > 0 {
			buf.WriteString(input[:prevat])
		}

		for i := len(al) - 1; i >= 0; i-- {
			buf.WriteString(al[i])
		}
	}

	return replacementResult(buf, input), nil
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

func replaceRunnerLTR(regex *Regexp, data *syntax.ReplacerData, input string, startAt, count int) (string, error) {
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
	buf, pooledBuf := getPooledReplaceBuffer(len(input), limit)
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
			writeUnmatched(&buf, input, &d, prevat, local)
		}
		prevat = local + m.RuneLength
		replacementImpl(data, &buf, m)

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
		writeUnmatched(&buf, input, &d, prevat, len(text))
	}
	return replacementResult(&buf, input), nil
}

func replaceRunnerRTL(regex *Regexp, data *syntax.ReplacerData, input string, startAt, count int) (string, error) {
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
		if cap(parts) <= maxCachedReplaceParts && keepCacheBytes(limit, cap(parts)*int(unsafe.Sizeof(""))) {
			clear(parts)
			runner.replaceParts = parts[:0]
		}

		regex.putRunner(runner)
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

	buf, pooledBuf := getPooledReplaceBuffer(len(input), limit)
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

	return replacementResult(&buf, input), nil
}

// Given a Match, emits into the StringBuilder the evaluated
// substitution pattern.
func replacementImpl(data *syntax.ReplacerData, buf *bytes.Buffer, m *Match) {
	for _, r := range data.Rules {

		if r >= 0 { // string lookup
			buf.WriteString(data.Strings[r])
		} else if r < -replaceSpecials { // group lookup
			m.groupValueAppendToBuf(-replaceSpecials-1-r, buf)
		} else {
			switch -replaceSpecials - 1 - r { // special insertion patterns
			case replaceLeftPortion:
				end := m.runeSliceIndex()
				for i := 0; i < end; i++ {
					buf.WriteRune(m.text.runes[i])
				}
			case replaceRightPortion:
				for i := m.runeSliceIndex() + m.RuneLength; i < len(m.text.runes); i++ {
					buf.WriteRune(m.text.runes[i])
				}
			case replaceLastGroup:
				m.groupValueAppendToBuf(m.GroupCount()-1, buf)
			case replaceWholeString:
				for i := 0; i < len(m.text.runes); i++ {
					buf.WriteRune(m.text.runes[i])
				}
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
