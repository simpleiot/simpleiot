package client

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestExpression(t *testing.T) {
	values := map[string]float64{"a": 3, "b": 4, "zero": 0}
	names := map[string]bool{"a": true, "b": true, "zero": true}

	for s, want := range map[string]float64{
		"a":                          3,
		"-a + 2*b":                   5,
		"(a + b) * 1.5e1":            105,
		"b % a":                      1,
		"max(a, b, 2)":               4,
		"min(a, b)":                  3,
		"avg(a, b)":                  3.5,
		"a*1.8 + 32":                 37.4,
		"when(a > b, 1, 2)":          2,
		"when(zero != 0, 1/zero, 7)": 7,
		"a < b && !zero || zero":     1,
		"clamp(10, a, b)":            4,
		"sqrt(pow(a,2)+pow(b,2))":    5,
		"round(2.6) + floor(2.6)":    5,
	} {
		x, err := parseExpression(s, names)
		if err != nil {
			t.Errorf("%v: %v", s, err)
			continue
		}
		got, err := x.eval(values)
		if err != nil || math.Abs(got-want) > 1e-9 {
			t.Errorf("%v = %v, %v; want %v", s, got, err, want)
		}
	}

	for _, s := range []string{"a/zero", "sqrt(-a)", "zero/zero"} {
		x, err := parseExpression(s, names)
		if err != nil {
			t.Errorf("%v: %v", s, err)
			continue
		}
		if v, err := x.eval(values); err == nil {
			t.Errorf("%v = %v, want an error", s, v)
		}
	}
}

func TestExpressionRefused(t *testing.T) {
	for _, s := range []string{
		"", "a +", "c", "a.b", "a[0]", `"text"`, "'x'", "2i", "a ^ 2", "a << 2", "&a", "*a", "<-a",
		"func() {}()", "os.Exit(1)", "max()", "max(a...)", "abs(a, a)", "print(a)", "max",
		"[]int{1}", "a; a", "a.(int)", "struct{}{}", "a = 1", "true",
		strings.Repeat("a+", 600) + "a",
	} {
		if _, err := parseExpression(s, map[string]bool{"a": true, "b": true}); err == nil {
			t.Errorf("%.20q should be refused", s)
		}
	}
	for _, n := range []string{"", "1a", "a b", "a-b", "max", "if", "func"} {
		if checkExpressionName(n) == nil {
			t.Errorf("the name %q should be refused", n)
		}
	}
}

// The largest expression runs in little time
func TestExpressionBounded(t *testing.T) {
	names := map[string]bool{"a": true}
	for _, s := range []string{
		strings.Repeat("(", 499) + "a" + strings.Repeat(")", 499),
		strings.Repeat("- ", 499) + "a",
		strings.Repeat("exp(", 199) + "a" + strings.Repeat(")", 199),
		strings.Repeat("a*", 499) + "a",
	} {
		x, err := parseExpression(s, names)
		if err != nil {
			t.Errorf("%.20v: %v", s, err)
			continue
		}
		start := time.Now()
		_, _ = x.eval(map[string]float64{"a": 1})
		if d := time.Since(start); d > 50*time.Millisecond {
			t.Errorf("%.20v took %v", s, d)
		}
	}
}
