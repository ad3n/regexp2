package regexp2

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestEvaluatorSearchMatchesInterpreter(t *testing.T) {
	for _, opts := range []RegexOptions{None, RightToLeft, ECMAScript, ECMAScript | RightToLeft, IgnoreCase, IgnoreCase | RightToLeft} {
		for _, tc := range []struct{ pattern, input string }{
			{"a", "cat"},
			{"a", "banana"},
			{"b", "aaa"},
			{"猫", "猫a猫界猫"},
			{"ana", "bananana"},
			{"(abc)", "éabcabc!abc"},
			{"(?<letter>a)", "a猫aa"},
			{"[a-c]", "1abc猫aaa"},
			{"[a-z]+", "aéhello world b"},
			{"[^a]+", "aba猫a café aa"},
			{"k", "KkK-k"},
			{"(.)", "a\xffb猫\n"},
			{"(\\w+)", "foo 猫 bar_2"},
			{"(a)?b", "ab b ab b"},
			{"(a)+", "aa a aaa"},
			{"(a|bc)\\d", "a1:bc2:bc3:"},
			{"(a+?)", "a:aaa"},
			{"a*", "aa猫a"},
		} {
			re := MustCompile(tc.pattern, opts)
			for _, start := range []int{-1, 0, len(tc.input) / 2, len(tc.input)} {
				for _, count := range []int{-1, 1, 2} {
					want, err := re.FindStringMatchStartingAt(tc.input, start)
					var saved []Match
					got, gotErr := re.ReplaceFunc(tc.input, func(m Match) string {
						saved = append(saved, m)
						return m.String()
					}, start, count)
					if err != nil {
						if gotErr == nil || got != "" {
							t.Fatalf("%q start %d: expected error, got %q, %v", tc.pattern, start, got, gotErr)
						}
						continue
					}
					if gotErr != nil || got != tc.input {
						t.Fatalf("%q opt %v start %d: got %q, %v", tc.pattern, opts, start, got, gotErr)
					}

					for i := range saved {
						m := &saved[i]
						if want == nil || m.GroupCount() != want.GroupCount() || m.textpos+m.text.runeOffset != want.textpos+want.text.runeOffset {
							t.Fatalf("%q opt %v start %d: unexpected match %d", tc.pattern, opts, start, i)
						}
						for _, num := range re.GetGroupNumbers() {
							g, w := m.GroupByNumber(num), want.GroupByNumber(num)
							if g.Name != w.Name || len(g.Captures) != len(w.Captures) || g.String() != w.String() {
								t.Fatalf("%q opt %v start %d match %d: group %d differs", tc.pattern, opts, start, i, num)
							}
							for j, c := range g.Captures {
								ref := w.Captures[j]
								if c.RuneIndex != ref.RuneIndex || c.RuneLength != ref.RuneLength || c.String() != ref.String() {
									t.Fatalf("%q match %d group %d capture %d differs", tc.pattern, i, num, j)
								}
							}
						}
						want, err = re.FindNextMatch(want)
						if err != nil {
							t.Fatal(err)
						}
					}
					if want != nil && len(saved) != count {
						t.Fatalf("%q opt %v start %d: missing match after %d callbacks", tc.pattern, opts, start, len(saved))
					}
				}
			}
		}
	}
}

func TestEvaluatorSearchLimits(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile("a", opt, OptionMaxBacktrackingStackSize(1))
		_, err := re.ReplaceFunc("a", func(Match) string { return "X" }, -1, -1)
		if !errors.Is(err, ErrBacktrackingStackLimit) {
			t.Fatalf("stack limit: got %v", err)
		}

		re = MustCompile("a", opt)
		calls := 0
		_, err = re.ReplaceFunc(strings.Repeat("a", 10), func(m Match) string {
			calls++
			re.MatchTimeout = -time.Hour
			return m.String()
		}, -1, -1)
		if !errors.Is(err, ErrMatchTimeout) || calls != 1 {
			t.Fatalf("timeout: got %v after %d callbacks", err, calls)
		}
	}
}

func TestEvaluatorUnmarshalTimeout(t *testing.T) {
	var re Regexp
	if err := re.UnmarshalText([]byte("a")); err != nil {
		t.Fatal(err)
	}
	re.MatchTimeout = -time.Hour
	_, err := re.ReplaceFunc("aaaaaaa", func(Match) string {
		t.Fatal("called evaluator after timeout")
		return ""
	}, -1, -1)
	if !errors.Is(err, ErrMatchTimeout) {
		t.Fatalf("timeout: got %v", err)
	}
}

func BenchmarkEvaluatorSearch(b *testing.B) {
	for _, dir := range []struct {
		name string
		opt  RegexOptions
	}{{"LTR", None}, {"RTL", RightToLeft}} {
		for _, tc := range []struct{ name, pattern, input string }{
			{"single", "a", "a:"},
			{"group", "(a)", strings.Repeat("a:", 32)},
			{"words", "([a-z]+)", strings.Repeat("hello:", 32)},
			{"alternation", "(a|bc)\\d", strings.Repeat("a1:bc2:", 16)},
		} {
			re := MustCompile(tc.pattern, dir.opt)
			name := dir.name + "/" + tc.name
			b.Run(name+"/ReplaceFunc", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := re.ReplaceFunc(tc.input, func(Match) string { return "b" }, -1, -1); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run(name+"/ReplaceViewFunc", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := re.ReplaceViewFunc(tc.input, func(MatchView) string { return "b" }, -1, -1); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
