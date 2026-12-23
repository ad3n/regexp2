package regexp2

import (
	"slices"
	"strings"
	"testing"
)

func TestUnchangedReplaceAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	for _, tc := range []struct {
		name string
		opts RegexOptions
	}{
		{"LTR", None},
		{"RTL", RightToLeft},
	} {
		t.Run(tc.name, func(t *testing.T) {
			re := MustCompile(`猫`, tc.opts)
			const input = "a猫b猫c"
			allocs := testing.AllocsPerRun(100, func() {
				got, err := re.Replace(input, "$&", -1, -1)
				if err != nil || got != input {
					t.Fatalf("Replace = %q, %v; want %q", got, err, input)
				}
			})
			if allocs != 0 {
				t.Fatalf("allocs/op = %v, want 0", allocs)
			}
		})
	}
}

func TestSplitResultAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	re := MustCompile(`(,)`)
	input := strings.Repeat("abc,", 1000) + "abc"
	allocs := testing.AllocsPerRun(100, func() {
		got, err := re.Split(input, -1)
		if err != nil || len(got) != 2001 {
			t.Fatalf("Split returned %d parts, %v", len(got), err)
		}
	})
	if allocs != 1 {
		t.Fatalf("allocs/op = %v, want 1", allocs)
	}
}

func TestSplitResultOwnsStorage(t *testing.T) {
	re := MustCompile(`(-)(:)?`, RightToLeft)
	prefix := strings.Repeat("é", 40)
	got, err := re.Split(prefix+"-:猫-日", -1)
	if err != nil {
		t.Fatal(err)
	}

	for range 50 {
		other, err := re.Split(strings.Repeat("a", 80)+"-:b-c", -1)
		if err != nil {
			t.Fatal(err)
		}

		other[0] = "modified"
	}
	want := []string{prefix, ":", "-", "猫", "", "-", "日"}
	if !slices.Equal(got, want) {
		t.Fatalf("retained Split = %q, want %q", got, want)
	}
}

func TestReplaceFuncResultOwnsStorage(t *testing.T) {
	for _, opts := range []RegexOptions{None, RightToLeft} {
		re := MustCompile(`猫`, opts)
		prefix := strings.Repeat("é", 100)
		input := prefix + "a猫b猫c"
		var seen []Match
		first, err := re.ReplaceFunc(input, func(m Match) string {
			seen = append(seen, m)
			return "長"
		}, -1, -1)
		if err != nil {
			t.Fatal(err)
		}

		for range 50 {
			next, err := re.ReplaceFunc(input, func(Match) string { return "Z" }, -1, -1)
			if err != nil || next != prefix+"aZbZc" {
				t.Fatalf("ReplaceFunc = %q, %v", next, err)
			}
		}

		if first != prefix+"a長b長c" || len(seen) != 2 || seen[0].String() != "猫" || seen[1].String() != "猫" {
			t.Fatalf("retained replacement = %q, match count = %d", first, len(seen))
		}
	}
}

func TestReplacePatternMalformedCapture(t *testing.T) {
	for _, opts := range []RegexOptions{None, RightToLeft} {
		re := MustCompile(`(猫)(.)`, opts)
		got, err := re.Replace("é猫\xff界", "[$2|$1]", -1, -1)
		if err != nil || got != "é[�|猫]界" {
			t.Fatalf("Replace = %q, %v; want %q", got, err, "é[�|猫]界")
		}
	}
}

func BenchmarkReplacementAllocations(b *testing.B) {
	const input = "abcd needle efgh needle"
	re := MustCompile(`needle`)
	for name, f := range map[string]func() (string, error){
		"Unchanged": func() (string, error) { return re.Replace(input, "$&", -1, -1) },
		"Evaluator": func() (string, error) {
			return re.ReplaceFunc(input, func(Match) string { return "replacement" }, -1, -1)
		},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSplitFewParts(b *testing.B) {
	re := MustCompile(`(,)`)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := re.Split("abc,def", -1); err != nil {
			b.Fatal(err)
		}
	}
}

func TestReplaceLTRCaptureAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	re := MustCompile(`([a-z]+)`)
	input := strings.Repeat("abcdefghijklmnopqrstuvwxy: ", 32)
	want := strings.Repeat("<abcdefghijklmnopqrstuvwxy>: ", 32)
	allocs := testing.AllocsPerRun(100, func() {
		got, err := re.Replace(input, "<$1>", -1, -1)
		if err != nil || got != want {
			t.Fatalf("Replace = %q, %v; want %q", got, err, want)
		}
	})

	if allocs != 1 {
		t.Fatalf("allocs/op = %v, want 1", allocs)
	}
}

func BenchmarkReplaceLTRCapture(b *testing.B) {
	re := MustCompile(`([a-z]+)`)
	input := strings.Repeat("abcdefghijklmnopqrstuvwxy: ", 32)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := re.Replace(input, "<$1>", -1, -1); err != nil {
			b.Fatal(err)
		}
	}
}

func TestAppendReplaceParity(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		for _, tc := range []struct {
			pattern, input, replacement string
			start, count                int
		}{
			{`([a-z]+)`, "one two", "<$1>", -1, -1},
			{`(猫)(.)`, "é猫\xff界", "[$2|$1]", -1, -1},
			{`(猫)`, "a猫b猫", "$&:$+:$_:$':$`", -1, 1},
			{`(a)?b`, "b ab", "$1", -1, -1},
			{`a*`, "ba", "!", -1, -1},
			{`猫`, "猫猫", "犬", 3, 1},
			{`a`, "aaa", "", -1, -1},
			{`z`, "abc", "x", -1, -1},
			{`a`, "abc", "x", -1, 0},
			{`a`, "abc", "x", -1, -2},
			{`a`, "abc", "x", 4, 1},
			{`a`, "猫a", "x", 1, 1},
		} {
			re := MustCompile(tc.pattern, opt)
			want, err := re.Replace(tc.input, tc.replacement, tc.start, tc.count)
			for _, capacity := range []int{2, 128} {
				dst := append(make([]byte, 0, capacity), ">>"...)
				got, gotErr := re.AppendReplace(dst, tc.input, tc.replacement, tc.start, tc.count)
				if (gotErr != nil) != (err != nil) || string(got) != ">>"+want {
					t.Fatalf("AppendReplace(%q, %q, %v) = %q, %v; want >>%s, %v", tc.pattern, tc.input, opt, got, gotErr, want, err)
				}
			}
		}
	}
}

func TestReplaceReuseAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile(`([a-z]+)`, opt)
		input := strings.Repeat("abcdefghijklmnopqrstuvwxy: ", 32)
		want := strings.Repeat("<abcdefghijklmnopqrstuvwxy>: ", 32)
		dst := make([]byte, 0, len(want))
		allocs := testing.AllocsPerRun(100, func() {
			got, err := re.AppendReplace(dst, input, "<$1>", -1, -1)
			if err != nil || string(got) != want {
				t.Fatalf("AppendReplace = %q, %v", got, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("AppendReplace(%v) allocs/op = %v, want 0", opt, allocs)
		}

		allocs = testing.AllocsPerRun(100, func() {
			got, err := re.Replace("word", "literal", -1, -1)
			if err != nil || got != "literal" {
				t.Fatalf("Replace = %q, %v", got, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("literal Replace(%v) allocs/op = %v, want 0", opt, allocs)
		}
	}
}

func BenchmarkAppendReplaceLTRCapture(b *testing.B) {
	re := MustCompile(`([a-z]+)`)
	input := strings.Repeat("abcdefghijklmnopqrstuvwxy: ", 32)
	dst := make([]byte, 0, 1024)
	b.ReportAllocs()
	for b.Loop() {
		var err error
		dst, err = re.AppendReplace(dst[:0], input, "<$1>", -1, -1)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReplaceFuncLTRParts(b *testing.B) {
	benchmarkReplaceFuncParts(b, None)
}

func BenchmarkReplaceFuncRTLParts(b *testing.B) {
	benchmarkReplaceFuncParts(b, RightToLeft)
}

func benchmarkReplaceFuncParts(b *testing.B, opt RegexOptions) {
	re := MustCompile("a", opt)
	for _, tc := range []struct {
		name string
		n    int
	}{{"one", 1}, {"many", 32}, {"large", 512}} {
		input := strings.Repeat("a:", tc.n)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := re.ReplaceFunc(input, func(Match) string { return "b" }, -1, -1); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestReplaceFuncRTLPartsOrder(t *testing.T) {
	for _, limit := range []int{0, 16, 4096} {
		re := MustCompile(`[abc]`, RightToLeft, OptionMaxCachedReplaceBufferLength(limit))
		for _, tc := range []struct {
			count int
			want  string
		}{{-1, "猫3-2-1!"}, {1, "猫a-b-1!"}, {2, "猫a-2-1!"}} {
			next := '1'
			got, err := re.ReplaceFunc("猫a-b-c!", func(Match) string {
				value := string(next)
				next++
				return value
			}, -1, tc.count)
			if err != nil || got != tc.want {
				t.Fatalf("limit %d count %d: got %q, %v; want %q", limit, tc.count, got, err, tc.want)
			}
		}
	}
}

func TestReplaceFuncRetainedMatches(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		start, unicodeStart := 1, 2
		balanced := `(?<open>a)(?<-open>b)`
		input := "ab ab ab"
		if opt == RightToLeft {
			start, unicodeStart = 7, -1
			balanced = `(?<-open>b)(?<open>a)`
			input = "ba ba ba"
		}

		for _, tc := range []struct {
			pattern, input string
			start, count   int
		}{
			{`.`, strings.Repeat("猫a\xff", 70), -1, -1},
			{`(?<letters>[a-z])+(猫)?`, strings.Repeat("ab猫 c abcdef ", 50), -1, -1},
			{`(?<10>a)?b`, "ab b ab b", start, 3},
			{`a*`, "aa猫a", -1, -1},
			{balanced, input, -1, -1},
			{`猫`, "é猫a猫猫", unicodeStart, -1},
		} {
			t.Run(tc.pattern, func(t *testing.T) {
				re := MustCompile(tc.pattern, opt)
				var saved []Match
				got, err := re.ReplaceFunc(tc.input, func(m Match) string {
					saved = append(saved, m)
					return m.String()
				}, tc.start, tc.count)
				if err != nil || got != tc.input || len(saved) < 2 {
					t.Fatalf("ReplaceFunc returned %q, %v with %d matches", got, err, len(saved))
				}

				for range 3 {
					if _, err := re.ReplaceFunc(tc.input, func(Match) string { return "X" }, -1, -1); err != nil {
						t.Fatal(err)
					}
				}

				want, err := re.FindStringMatchStartingAt(tc.input, tc.start)
				for i := range saved {
					if err != nil || want == nil {
						t.Fatalf("unexpected match %d: %v", i, err)
					}
					m := &saved[i]
					if cap(m.Captures) != 1 || m.GroupCount() != want.GroupCount() {
						t.Fatalf("invalid group storage for match %d", i)
					}

					for _, number := range re.GetGroupNumbers() {
						g, w := m.GroupByNumber(number), want.GroupByNumber(number)
						if g.Name != w.Name || g.String() != w.String() || len(g.Captures) != len(w.Captures) {
							t.Fatalf("match %d group %d: got %v, want %v", i, number, g, w)
						}
						for j, c := range g.Captures {
							wc := w.Captures[j]
							if c.RuneIndex != wc.RuneIndex || c.RuneLength != wc.RuneLength || c.String() != wc.String() {
								t.Fatalf("match %d group %d capture %d differs", i, number, j)
							}
						}
					}

					want, err = re.FindNextMatch(want)
				}
				if err != nil || (want != nil && len(saved) != tc.count) {
					t.Fatalf("incomplete match sequence: %v", err)
				}
			})
		}
	}
}

func TestReplaceFuncBatchAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	for _, opt := range []RegexOptions{None, RightToLeft} {
		for _, tc := range []struct {
			pattern string
			n       int
			limit   float64
		}{
			{"a", 1, 2},
			{"a", 32, 4},
			{"(a)", 32, 4},
			{"a", 512, 8},
		} {
			input := strings.Repeat("a:", tc.n)
			want := strings.Repeat("b:", tc.n)
			re := MustCompile(tc.pattern, opt)
			allocs := testing.AllocsPerRun(100, func() {
				got, err := re.ReplaceFunc(input, func(Match) string { return "b" }, -1, -1)
				if err != nil || got != want {
					t.Fatalf("ReplaceFunc = %q, %v", got, err)
				}
			})
			if allocs > tc.limit {
				t.Fatalf("%s (%v, %d matches): got %v allocs/op, want at most %v", tc.pattern, opt, tc.n, allocs, tc.limit)
			}
		}
	}
}

func TestReplaceFuncWholeInput(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		for _, tc := range []struct {
			pattern, input string
			count          int
			want           string
		}{
			{"a+", "aaa", -1, "X"},
			{"a*", "aaa", -1, "XX"},
			{"a*", "aaa", 1, "X"},
			{"a*", "", -1, "X"},
		} {
			re := MustCompile(tc.pattern, opt)
			eval := func(Match) string { return "X" }
			got, err := re.ReplaceFunc(tc.input, eval, -1, tc.count)
			if err != nil || got != tc.want {
				t.Fatalf("ReplaceFunc(%q, %v): got %q, %v", tc.pattern, opt, got, err)
			}

			out, err := re.AppendReplaceFunc([]byte("prefix"), tc.input, eval, -1, tc.count)
			if err != nil || string(out) != "prefix"+tc.want {
				t.Fatalf("AppendReplaceFunc(%q, %v): got %q, %v", tc.pattern, opt, out, err)
			}
		}
	}
}

func TestReplaceFuncLTRContinuation(t *testing.T) {
	for _, tc := range []struct {
		pattern, input, want string
		start, count         int
	}{
		{`\Ga`, "éaaa a", "é123 a", 2, -1},
		{`a*`, "aa猫a", "12猫34", -1, -1},
		{`a`, "a:a:a:a", "a:1:2:a", 2, 2},
		{`\S*(\t|\s*b)c()`, "x\tc y\tc z\tc", "1 2 3", -1, -1},
		{`.+`, "abc", "1", -1, -1},
	} {
		re := MustCompile(tc.pattern)
		next := '1'
		got, err := re.ReplaceFunc(tc.input, func(Match) string {
			value := string(next)
			next++
			return value
		}, tc.start, tc.count)
		if err != nil || got != tc.want {
			t.Fatalf("%q: got %q, %v; want %q", tc.pattern, got, err, tc.want)
		}
	}
}

func TestReplaceFuncLTRNestedCallback(t *testing.T) {
	re := MustCompile(`([a-z]+)`)
	got, err := re.ReplaceFunc("one two three", func(m Match) string {
		nested, err := re.ReplaceFunc("a b", func(inner Match) string {
			return inner.GroupByNumber(1).String()
		}, -1, -1)
		if err != nil || nested != "a b" {
			t.Fatalf("nested replacement = %q, %v", nested, err)
		}

		next, err := re.FindNextMatch(&m)
		if err != nil {
			t.Fatal(err)
		}
		if next == nil {
			return "end"
		}

		return next.GroupByNumber(1).String()
	}, -1, -1)
	if err != nil || got != "two three end" {
		t.Fatalf("ReplaceFunc = %q, %v", got, err)
	}
}

func TestReplaceFuncGrowingOutput(t *testing.T) {
	unit := strings.Repeat("長", 1500)
	input := "α\xffa-猫-b\xfeω"
	want := "α\xff" + unit + "a-猫-" + unit + "b\xfeω"
	for _, opt := range []RegexOptions{None, RightToLeft} {
		for _, limit := range []int{0, 4096, -1} {
			re := MustCompile(`[ab]`, opt, OptionMaxCachedReplaceBufferLength(limit))
			eval := func(m Match) string { return unit + m.String() }
			got, err := re.ReplaceFunc(input, eval, -1, -1)
			if err != nil || got != want {
				t.Fatalf("ReplaceFunc(%v, %d): length %d, error %v", opt, limit, len(got), err)
			}

			out, err := re.AppendReplaceFunc([]byte("prefix"), input, eval, -1, -1)
			if err != nil || string(out) != "prefix"+want {
				t.Fatalf("AppendReplaceFunc(%v, %d): length %d, error %v", opt, limit, len(out), err)
			}
		}
	}
}
