package regexp2

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ad3n/regexp2/v2/helpers"
	"github.com/ad3n/regexp2/v2/syntax"
)

const inlineEvaluatorRunes = 6

// Only specialize nonempty expressions whose captures all span the entire
// match. Other capture layouts require the interpreter's backtracking state.
func (re *Regexp) initEvaluatorSearch(node *syntax.RegexNode) {
	if re.debug || re.optimizations.MaxBacktrackingStackSize >= 0 && re.optimizations.MaxBacktrackingStackSize < 64 {
		return
	}

	groups := 0
	for node.T == syntax.NtCapture && node.N == -1 && len(node.Children) == 1 {
		groups++
		node = node.Children[0]
	}
	if groups > 2 || groups != re.capsize || node.Options&syntax.IgnoreCase != 0 {
		return
	}

	switch node.T {
	case syntax.NtOne, syntax.NtNotone:
		re.evaluatorRune = node.Ch
	case syntax.NtMulti:
		if len(re.code.Strings) != 1 || len(node.Str) == 0 {
			return
		}
	case syntax.NtSet, syntax.NtSetloop, syntax.NtSetloopatomic:
		if len(re.code.Sets) != 1 || (node.T != syntax.NtSet && (node.M != 1 || node.N != math.MaxInt32)) {
			return
		}
	default:
		return
	}

	re.evaluatorKind = node.T
}

func (r *Runner) firstEvaluatorMatch(d decodedInput, origin int, timeout time.Duration) (*Match, error) {
	if r.re.evaluatorKind == 0 || timeout != math.MaxInt64 {
		return r.scan(d.runes, nil, origin, d.runeStart, -1, scanCaptures, timeout)
	}

	r.Runtext = d.runes
	r.Runtextend = len(d.runes)
	r.Runtextstart = origin
	r.initMatch(nil)
	m := r.runmatch
	m.textpos = d.runeStart
	if !r.nextEvaluatorMatch(m, r.re.RightToLeft()) {
		return nil, nil
	}

	return m, nil
}

func (r *Runner) nextEvaluatorMatch(m *Match, rtl bool) bool {
	text := r.Runtext
	r.Runtextpos = m.textpos
	for r.re.findFirstChar(r) {
		start, end := r.Runtextpos, r.Runtextpos
		if rtl {
			start--
		} else {
			end++
		}
		if start < 0 || end > len(text) {
			return false
		}

		ok := false
		switch r.re.evaluatorKind {
		case syntax.NtOne:
			ok = text[start] == r.re.evaluatorRune
		case syntax.NtNotone:
			ok = text[start] != r.re.evaluatorRune
		case syntax.NtMulti:
			literal := r.code.Strings[0]
			if rtl {
				start = end - len(literal)
			} else {
				end = start + len(literal)
			}
			if start < 0 || end > len(text) {
				return false
			}
			ok = slices.Equal(text[start:end], literal)
		default:
			set := r.code.Sets[0]
			ok = set.Contains(text[start])
			if ok && r.re.evaluatorKind != syntax.NtSet {
				if rtl {
					for start > 0 && set.Contains(text[start-1]) {
						start--
					}
				} else {
					for end < len(text) && set.Contains(text[end]) {
						end++
					}
				}
			}
		}
		if !ok {
			if rtl {
				r.Runtextpos--
			} else {
				r.Runtextpos++
			}
			continue
		}

		m.textpos = end
		if rtl {
			m.textpos = start
		}
		setCaptureFields(&m.Capture, start, end-start)
		for i, group := range m.matches {
			if m.matchcount[i] == 0 {
				m.addMatch(i, start, end-start)
				continue
			}
			group[0], group[1] = start, end-start
		}

		return true
	}
	return false
}

func (re *Regexp) replaceSingleASCII(dst *[]byte, input string, evaluator MatchEvaluator) (string, bool) {
	ch := byte(re.evaluatorRune)
	at := strings.IndexByte(input, ch)
	if at < 0 {
		return input, true
	}
	if strings.IndexByte(input[at+1:], ch) >= 0 || !helpers.IsASCII(input) {
		return "", false
	}

	storage := new(struct {
		matchText
		runes     [inlineEvaluatorRunes]rune
		intervals [1][]int
		values    [3]int
	})
	for i := 0; i < len(input); i++ {
		storage.runes[i] = rune(input[i])
	}
	text := &storage.matchText
	text.resetString(input, storage.runes[:len(input):len(input)], 0, 0)
	storage.values = [3]int{1, at, 1}
	storage.intervals[0] = storage.values[1:]
	m := Match{regex: re, matches: storage.intervals[:], matchcount: storage.values[:1:1]}
	m.text = text
	if re.options&ECMAScript == 0 {
		m.Name = "0"
	}
	pos := at + 1
	if re.RightToLeft() {
		pos = at
	}
	m.tidy(pos)
	value := evaluator(m)
	if dst != nil {
		out := append(*dst, input[:at]...)
		out = append(out, value...)
		*dst = append(out, input[at+1:]...)
		return "", true
	}

	if len(value) == 1 && value[0] == ch {
		return input, true
	}

	return input[:at] + value + input[at+1:], true
}
