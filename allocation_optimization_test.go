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
		prefix := strings.Repeat("é", 40)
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
