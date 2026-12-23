package regexp2

import (
	"errors"
	"strings"
	"testing"
)

func TestReplaceViewFuncOrder(t *testing.T) {
	for _, tc := range []struct {
		opt  RegexOptions
		want string
	}{
		{None, "é1-2-3"},
		{RightToLeft, "é3-2-1"},
	} {
		re := MustCompile(`(?<10>[abc])`, tc.opt)
		next := '1'
		got, err := re.ReplaceViewFunc("éa-b-c", func(v MatchView) string {
			if i, n, ok := v.GroupRange(10); !ok || n != 1 || i < 1 || v.GroupCount() != 2 {
				t.Fatalf("invalid sparse group: %d, %d, %v", i, n, ok)
			}
			value := string(next)
			next++
			return value
		}, -1, -1)
		if got != tc.want || err != nil {
			t.Fatalf("got %q, %v; want %q", got, err, tc.want)
		}
	}
}

func TestReplaceViewFuncWholeInput(t *testing.T) {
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
			eval := func(MatchView) string { return "X" }
			got, err := re.ReplaceViewFunc(tc.input, eval, -1, tc.count)
			if err != nil || got != tc.want {
				t.Fatalf("ReplaceViewFunc(%q, %v) = %q, %v", tc.pattern, opt, got, err)
			}
			out, err := re.AppendReplaceViewFunc([]byte("prefix"), tc.input, eval, -1, tc.count)
			if err != nil || string(out) != "prefix"+tc.want {
				t.Fatalf("AppendReplaceViewFunc(%q, %v) = %q, %v", tc.pattern, opt, out, err)
			}
		}
	}
}

func TestReplaceViewFuncErrors(t *testing.T) {
	re := MustCompile(`x|(?:$){100}`, OptionMaxBacktrackingStackSize(64))
	if got, err := re.ReplaceViewFunc("x", nil, -1, -1); err == nil || got != "" {
		t.Fatalf("nil evaluator: got %q, %v", got, err)
	}
	calls := 0
	got, err := re.ReplaceViewFunc("x", func(MatchView) string {
		calls++
		return "changed"
	}, -1, -1)
	if !errors.Is(err, ErrBacktrackingStackLimit) || got != "" || calls != 1 {
		t.Fatalf("got %q, %v after %d callbacks", got, err, calls)
	}
}

func TestReplaceViewFuncResultOwnsStorage(t *testing.T) {
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile("猫", opt)
		input := strings.Repeat("猫-", 256)
		got, err := re.ReplaceViewFunc(input, func(MatchView) string { return "犬" }, -1, -1)
		if err != nil {
			t.Fatal(err)
		}
		for range 10 {
			if _, err := re.ReplaceViewFunc(input, func(MatchView) string { return "魚" }, -1, -1); err != nil {
				t.Fatal(err)
			}
		}
		if got != strings.Repeat("犬-", 256) {
			t.Fatal("buffer reuse changed the retained result")
		}
	}
}

func TestReplaceViewFuncAllocs(t *testing.T) {
	skipIfAllocsUnreliable(t)
	for _, opt := range []RegexOptions{None, RightToLeft} {
		re := MustCompile("(猫)", opt)
		for _, tc := range []struct {
			input, replacement, want string
			allocs                   float64
		}{
			{"no match", "X", "no match", 0},
			{"猫", "replacement", "replacement", 0},
			{"猫猫猫", "", "", 0},
			{"猫:猫", "犬", "犬:犬", 1},
			{strings.Repeat("猫:", 512), "犬", strings.Repeat("犬:", 512), 1},
			{strings.Repeat("猫:", 512), "猫", strings.Repeat("猫:", 512), 0},
		} {
			allocs := testing.AllocsPerRun(100, func() {
				got, err := re.ReplaceViewFunc(tc.input, func(v MatchView) string {
					if _, n, ok := v.GroupRange(1); !ok || n != 1 {
						t.Fatal("missing capture")
					}
					return tc.replacement
				}, -1, -1)
				if err != nil || got != tc.want {
					t.Fatalf("got %q, %v; want %q", got, err, tc.want)
				}
			})
			if allocs > tc.allocs {
				t.Fatalf("opt %v, %d bytes: got %v allocs/op, want at most %v", opt, len(tc.input), allocs, tc.allocs)
			}
		}
	}
}
