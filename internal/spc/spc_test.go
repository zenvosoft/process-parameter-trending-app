package spc

import (
	"math"
	"testing"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// The flow rate example of the NIST/SEMATECH e-Handbook, section 6.3.2.2:
// mean 50.81, moving range 1.8778, limits 45.8159 and 55.8041.
func TestLimitsNIST(t *testing.T) {
	b := NewBase([]float64{49.6, 47.6, 49.9, 51.3, 47.8, 51.2, 52.6, 52.4, 53.6, 52.1})
	if !near(b.Mean, 50.81, 1e-9) || !near(b.MR, 1.8778, 1e-4) || !near(b.Mean+3*b.Sigma, 55.8041, 1e-3) || !near(b.Mean-3*b.Sigma, 45.8159, 1e-3) {
		t.Errorf("%+v", b)
	}
	if one := NewBase([]float64{5}); one.Sigma != 0 || one.Mean != 5 {
		t.Errorf("one value: %+v", one)
	}
	if none := NewBase(nil); none.Mean != 0 || none.Sigma != 0 {
		t.Errorf("no value: %+v", none)
	}
}

func rules(z ...float64) map[string][]int {
	m := map[string][]int{}
	for _, f := range Check(z) {
		m[f.Rule] = append(m[f.Rule], f.Index)
	}
	return m
}

func TestRules(t *testing.T) {
	if m := rules(0.1, 3.0, 3.01, -3.5); len(m[RuleBeyond]) != 2 || m[RuleBeyond][0] != 2 {
		t.Errorf("beyond: %v", m)
	}
	eight := []float64{.1, .3, .2, .4, .1, .5, .2, .3}
	if m := rules(eight...); len(m) != 0 {
		t.Errorf("eight on one side are allowed: %v", m)
	}
	if m := rules(append(eight, .1)...); len(m[RuleRun]) != 1 || m[RuleRun][0] != 8 {
		t.Errorf("nine: %v", m)
	}
	if m := rules(append(append(eight, 0), .1, .2)...); len(m[RuleRun]) != 0 {
		t.Errorf("a point on the center ends the run: %v", m)
	}
	if m := rules(-.5, -.4, -.2, .1, .3); len(m) != 0 {
		t.Errorf("five rising are allowed: %v", m)
	}
	if m := rules(-.5, -.4, -.2, .1, .3, .4); len(m[RuleTrend]) != 1 || m[RuleTrend][0] != 5 {
		t.Errorf("six rising: %v", m)
	}
	if m := rules(.5, .4, .2, -.1, -.1, -.3, -.4); len(m[RuleTrend]) != 0 {
		t.Errorf("equal values end the trend: %v", m)
	}
	if m := rules(2.1, 0, 2.2); len(m[RuleTwo]) != 1 || m[RuleTwo][0] != 2 {
		t.Errorf("two of three: %v", m)
	}
	if m := rules(2.1, 0, -2.2); len(m[RuleTwo]) != 0 {
		t.Errorf("both sides do not count together: %v", m)
	}
	if m := rules(1.1, 1.2, -.3, 1.5, 1.3); len(m[RuleFour]) != 1 || m[RuleFour][0] != 4 {
		t.Errorf("four of five: %v", m)
	}
	if m := rules(1.1, 1.2, 1.4, 1.5, .3); len(m[RuleFour]) != 1 || m[RuleFour][0] != 3 {
		t.Errorf("the last point must be outside itself: %v", m)
	}
}

func TestFit(t *testing.T) {
	v := []float64{1, 2.9, 5.1, 7, 9, 11, 13, 15.1, 16.9, 19} // about 1 + 2i
	l := Fit(v)
	if !near(l.Slope, 2, .02) || !near(l.Intercept, 1, .06) || !l.Real {
		t.Errorf("%+v", l)
	}
	if n, ok := l.Steps(24.9, true); !ok || n != 3 {
		t.Errorf("steps %d %v", n, ok)
	}
	if _, ok := l.Steps(0, false); ok {
		t.Error("the line leads away from the lower limit")
	}
	if n, ok := l.Steps(18, true); !ok || n != 0 {
		t.Error("already there")
	}
	if f := Fit([]float64{5, 5, 5, 5, 5, 5, 5, 5, 5}); f.Real || f.Slope != 0 {
		t.Errorf("flat: %+v", f)
	}
	if f := Fit([]float64{1, 2, 3, 4, 5}); f.Real {
		t.Error("five points are too few")
	}
	if f := Fit([]float64{1, 2, 3, 4, 5, 6, 7, 8}); !f.Real || math.IsInf(f.T, 0) || math.IsNaN(f.T) {
		t.Errorf("perfect line: %+v", f)
	}
	if f := Fit([]float64{4, 6, 5, 4, 6, 5, 6, 4, 5, 6}); f.Real {
		t.Errorf("noise: %+v", f)
	}
	for df, want := range map[int]float64{6: 3.707, 10: 3.169, 18: 2.878, 60: 2.660} {
		if !near(tLimit(df), want, .02) {
			t.Errorf("t(%d) = %v, table %v", df, tLimit(df), want)
		}
	}
}

func TestCapability(t *testing.T) {
	low, high := 98.0, 102.0
	if c, ok := Capability(100, .5, &low, &high); !ok || !near(c, 4.0/3, 1e-9) {
		t.Errorf("%v %v", c, ok)
	}
	if c, _ := Capability(101, .5, &low, &high); !near(c, 2.0/3, 1e-9) {
		t.Errorf("off center: %v", c)
	}
	if c, _ := Capability(103, .5, nil, &high); c >= 0 {
		t.Errorf("outside: %v", c)
	}
	if _, ok := Capability(1, 0, &low, nil); ok {
		t.Error("no spread")
	}
	if _, ok := Capability(1, 1, nil, nil); ok {
		t.Error("no limits")
	}
}

func TestCorrelation(t *testing.T) {
	x := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	r, ok := Correlation(x, []float64{8, 7, 6, 5, 4, 3, 2, 1})
	if !ok || !near(r, -1, 1e-12) || !RealCorrelation(r, 8) {
		t.Errorf("%v %v", r, ok)
	}
	if _, ok := Correlation(x, []float64{1, 1, 1, 1, 1, 1, 1, 1}); ok {
		t.Error("one side does not change")
	}
	if RealCorrelation(.5, 10) || !RealCorrelation(.8, 12) {
		t.Error("the table gives 0.765 for n = 10 and 0.708 for n = 12")
	}
	if s := StdDev([]float64{2, 4, 4, 4, 5, 5, 7, 9}); !near(s, 2.13809, 1e-5) {
		t.Errorf("s = %v", s)
	}
}
