package tools

import "testing"

func TestLimitLookback(t *testing.T) {
	ok := map[string]string{
		"":                         "newer_than:30d",
		"from:alice":               "(from:alice) newer_than:30d",
		"a OR b":                   "(a OR b) newer_than:30d",
		`subject:"x (y"`:           `(subject:"x (y") newer_than:30d`,
		"{from:a from:b} (c OR d)": "({from:a from:b} (c OR d)) newer_than:30d",
		"x after:2020/01/01":       "(x after:2020/01/01) newer_than:30d",
	}
	for in, want := range ok {
		got, err := limitLookback(in, 30)
		if err != nil || got != want {
			t.Errorf("limitLookback(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"x) OR (y", `x "`, "(x", "x}", "{x)", "x) OR older_than:1y OR (y"} {
		if got, err := limitLookback(in, 30); err == nil {
			t.Errorf("limitLookback(%q) = %q, want an error", in, got)
		}
	}
	if got, _ := limitLookback("x) OR (y", 0); got != "x) OR (y" {
		t.Errorf("no lookback should leave the query alone, got %q", got)
	}
}
