package regexp2

import (
	"errors"
	"strings"
	"testing"
)

func TestAppendReplaceFuncParity(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		for _, tc := range []struct {
			pattern, input string
			start, count   int
		}{
			{`(a)?b`, "ab b ab", -1, -1},
			{`(猫)`, "é猫a猫猫", 5, 1},
			{`(a*)`, "aa猫a", -1, -1},
			{`(.)`, "a猫\xffb界", -1, -1},
			{`(a)`, "\xffaé\xfeabc", -1, -1},
			{`(a)`, "abc", -1, 0},
			{`(a)`, "aaa", -1, -2},
			{`(a)`, "a", -1, 1},
			{`(a)`, "猫a", 1, 1},
			{`(x)`, "abc", 4, 1},
			{`(x)`, "abc", -1, -1},
			{`()`, "", -1, -1},
		} {
			re := MustCompile(tc.pattern, opt)
			eval := func(m Match) string {
				g := m.GroupByNumber(1)
				if len(g.Captures) == 0 {
					return ""
				}
				return "猫" + string(rune('A'+g.RuneIndex))
			}
			view := func(m MatchView) string {
				i, _, ok := m.GroupRange(1)
				if !ok {
					return ""
				}
				return "猫" + string(rune('A'+i))
			}
			want, err := re.ReplaceFunc(tc.input, eval, tc.start, tc.count)
			got, viewErr := re.ReplaceViewFunc(tc.input, view, tc.start, tc.count)
			if (err != nil) != (viewErr != nil) || got != want {
				t.Fatalf("ReplaceViewFunc %q on %q, opt %v: got %q, %v; want %q, %v", tc.pattern, tc.input, opt, got, viewErr, want, err)
			}

			for _, capacity := range []int{3, 256} {
				dst := append(make([]byte, 0, capacity), ">>>"...)
				check := func(got []byte, gotErr error) {
					t.Helper()
					if (err != nil) != (gotErr != nil) || string(got) != ">>>"+want {
						t.Fatalf("%q on %q, opt %v: got %q, %v; want >>>%s, %v", tc.pattern, tc.input, opt, got, gotErr, want, err)
					}
				}
				check(re.AppendReplaceFunc(dst, tc.input, eval, tc.start, tc.count))
				check(re.AppendReplaceViewFunc(dst, tc.input, view, tc.start, tc.count))
			}
		}
	}
}

func TestAppendReplaceFuncRetainedMatches(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile(`([a-z]+)`, opt)
		var saved []Match
		dst, err := re.AppendReplaceFunc(nil, "one two three", func(m Match) string {
			saved = append(saved, m)
			return "ok"
		}, -1, -1)
		if err != nil || string(dst) != "ok ok ok" || len(saved) != 3 {
			t.Fatalf("got %q, %v and %d matches", dst, err, len(saved))
		}
		for range 10 {
			dst, err = re.AppendReplaceFunc(dst[:0], "foo bar baz", func(Match) string { return "X" }, -1, -1)
			if err != nil {
				t.Fatal(err)
			}
		}
		if got := saved[1].GroupByNumber(1).String(); got != "two" {
			t.Fatalf("retained group = %q", got)
		}
	}
}

func TestAppendReplaceFuncPartialError(t *testing.T) {
	re := MustCompile(`x|(?:$){100}`, OptionMaxBacktrackingStackSize(64))
	dst := append(make([]byte, 0, 32), "prefix"...)
	calls := 0
	check := func(got []byte, err error) {
		t.Helper()
		if calls != 1 || !errors.Is(err, ErrBacktrackingStackLimit) || string(got) != "prefix" {
			t.Fatalf("got %q, %v after %d callbacks", got, err, calls)
		}
		calls = 0
	}
	check(re.AppendReplaceFunc(dst, "x", func(Match) string {
		calls++
		return "hello"
	}, -1, -1))
	check(re.AppendReplaceViewFunc(dst, "x", func(MatchView) string {
		calls++
		return "hello"
	}, -1, -1))
}

func TestAppendReplaceFuncAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile(`(猫)`, opt)
		input := strings.Repeat("猫:", 32)
		want := strings.Repeat("犬:", 32)
		dst := make([]byte, 0, len(want))
		allocs := testing.AllocsPerRun(100, func() {
			got, err := re.AppendReplaceViewFunc(dst, input, func(v MatchView) string {
				if _, n, ok := v.GroupRange(1); ok && n == 1 {
					return "犬"
				}
				return ""
			}, -1, -1)
			if err != nil || string(got) != want {
				t.Fatalf("got %q, %v", got, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("AppendReplaceViewFunc(%v) = %v allocs/op", opt, allocs)
		}
	}
}

func BenchmarkAppendReplaceFunc(b *testing.B) {
	input := strings.Repeat("a:", 32)
	for _, tc := range []struct {
		name string
		opt  RegexOptions
	}{{"LTR", None}, {"RTL", RightToLeft}} {
		re := MustCompile("a", tc.opt)
		eval := func(Match) string { return "b" }
		b.Run(tc.name+"/ReplaceFunc", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := re.ReplaceFunc(input, eval, -1, -1); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(tc.name+"/Match", func(b *testing.B) {
			dst := make([]byte, 0, len(input))
			b.ReportAllocs()
			for b.Loop() {
				var err error
				dst, err = re.AppendReplaceFunc(dst[:0], input, eval, -1, -1)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(tc.name+"/ReplaceViewFunc", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := re.ReplaceViewFunc(input, func(MatchView) string { return "b" }, -1, -1); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(tc.name+"/View", func(b *testing.B) {
			dst := make([]byte, 0, len(input))
			b.ReportAllocs()
			for b.Loop() {
				var err error
				dst, err = re.AppendReplaceViewFunc(dst[:0], input, func(MatchView) string { return "b" }, -1, -1)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestAppendReplaceFuncOwnedAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile("a", opt)
		for _, tc := range []struct {
			input, want string
			limit       float64
		}{
			{"a:", "b:", 1},
			{strings.Repeat("a:", 32), strings.Repeat("b:", 32), 3},
			{strings.Repeat("a:", 512), strings.Repeat("b:", 512), 7},
			{"none", "none", 0},
		} {
			dst := make([]byte, 0, len(tc.want))
			allocs := testing.AllocsPerRun(100, func() {
				got, err := re.AppendReplaceFunc(dst, tc.input, func(Match) string { return "b" }, -1, -1)
				if err != nil || string(got) != tc.want {
					t.Fatalf("got %q, %v", got, err)
				}
			})
			if allocs > tc.limit {
				t.Fatalf("AppendReplaceFunc(%v) = %v allocs/op, want at most %v", opt, allocs, tc.limit)
			}
		}
	}
}

func TestAppendReplaceFuncCaptureHistory(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		for _, tc := range []struct {
			pattern, input string
		}{
			{`(?<unit>[a-z])+(猫)?`, "é🐈 ab猫 z qrs猫"},
			{`(?<10>a)?b`, strings.Repeat("ab b ", 140)},
			{`(猫)+`, "é猫猫\xff猫猫猫"},
			{`(a*)`, "a猫a"},
		} {
			re := MustCompile(tc.pattern, opt)
			var kept []Match
			got, err := re.AppendReplaceFunc([]byte("prefix"), tc.input, func(m Match) string {
				kept = append(kept, m)
				return m.String()
			}, -1, -1)
			if err != nil || string(got) != "prefix"+tc.input || len(kept) < 2 {
				t.Fatalf("%q (%v): %q, %v, %d matches", tc.pattern, opt, got, err, len(kept))
			}

			_, err = re.AppendReplaceFunc(got[:0], tc.input, func(Match) string { return "X" }, -1, -1)
			if err != nil {
				t.Fatal(err)
			}

			want, err := re.FindStringMatch(tc.input)
			for i := range kept {
				if err != nil || want == nil {
					t.Fatalf("unexpected match %d: %v", i, err)
				}
				for _, n := range re.GetGroupNumbers() {
					group := kept[i].GroupByNumber(n)
					ref := want.GroupByNumber(n)
					if len(group.Captures) != len(ref.Captures) {
						t.Fatalf("match %d group %d: capture count mismatch", i, n)
					}
					for j, c := range group.Captures {
						w := ref.Captures[j]
						start, size := c.ByteRange()
						ws, wl := w.ByteRange()
						if start != ws || size != wl || c.RuneIndex != w.RuneIndex || c.RuneLength != w.RuneLength || c.String() != w.String() || string(c.Runes()) != string(w.Runes()) {
							t.Fatalf("%q match %d group %d capture %d differs", tc.pattern, i, n, j)
						}
					}
				}
				want, err = re.FindNextMatch(want)
			}
			if err != nil || want != nil {
				t.Fatalf("incomplete matches: %v", err)
			}
		}
	}
}
