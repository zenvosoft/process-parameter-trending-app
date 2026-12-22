// Package spc holds the statistics of control charts: limits from moving
// ranges, run rules, trend lines and capability. It works on plain numbers.
package spc

import "math"

// d2 is the mean of the range of two normal values with sigma 1.
const d2 = 1.128

// Base describes values that set control limits.
type Base struct {
	N     int
	Mean  float64
	MR    float64 // mean moving range
	Sigma float64 // MR / 1.128, the short-term spread
}

// Mean of values, 0 without values.
func Mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

// StdDev is the sample standard deviation (n-1), 0 with fewer than 2 values.
func StdDev(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	m, sum := Mean(v), 0.0
	for _, x := range v {
		sum += (x - m) * (x - m)
	}
	return math.Sqrt(sum / float64(len(v)-1))
}

// NewBase computes the center and the short-term spread of values in order.
//
//	sigma = mean of |x(i) - x(i-1)| / 1.128
func NewBase(v []float64) Base {
	b := Base{N: len(v), Mean: Mean(v)}
	for i := 1; i < len(v); i++ {
		b.MR += math.Abs(v[i] - v[i-1])
	}
	if len(v) > 1 {
		b.MR /= float64(len(v) - 1)
	}
	b.Sigma = b.MR / d2
	return b
}

// Rules that look at one or several points in order.
const (
	RuleBeyond = "beyond" // one point outside 3 sigma
	RuleRun    = "run"    // nine points in a row on one side of the center
	RuleTrend  = "trend"  // six points in a row rising, or falling
	RuleTwo    = "two"    // two of three points outside 2 sigma on one side
	RuleFour   = "four"   // four of five points outside 1 sigma on one side
)

// Flag marks the point at which a rule is broken. The window that broke it
// starts at Start.
type Flag struct {
	Index int
	Start int
	Rule  string
}

// Check applies the rules to z values, (x - center) / sigma, in order.
func Check(z []float64) []Flag {
	var out []Flag
	run, up, down := 0, 1, 1
	for i, x := range z {
		if math.Abs(x) > 3 {
			out = append(out, Flag{i, i, RuleBeyond})
		}
		switch {
		case x == 0:
			run = 0
		case run > 0 && x > 0, run == 0 && x > 0:
			run++
		case run < 0 && x < 0, run == 0 && x < 0:
			run--
		case x > 0:
			run = 1
		default:
			run = -1
		}
		if run >= 9 || run <= -9 {
			out = append(out, Flag{i, i - 8, RuleRun})
		}
		if i > 0 {
			switch {
			case x > z[i-1]:
				up, down = up+1, 1
			case x < z[i-1]:
				up, down = 1, down+1
			default:
				up, down = 1, 1
			}
		}
		if up >= 6 || down >= 6 {
			out = append(out, Flag{i, i - 5, RuleTrend})
		}
		if start, ok := zone(z, i, 3, 2, 2); ok {
			out = append(out, Flag{i, start, RuleTwo})
		}
		if start, ok := zone(z, i, 5, 4, 1); ok {
			out = append(out, Flag{i, start, RuleFour})
		}
	}
	return out
}

// zone reports whether need of the last size points up to i are outside limit
// on the side of point i, which must be one of them.
func zone(z []float64, i, size, need int, limit float64) (int, bool) {
	if math.Abs(z[i]) <= limit {
		return 0, false
	}
	n, start := 0, i
	for j := i; j >= 0 && j > i-size; j-- {
		if z[j]*z[i] > 0 && math.Abs(z[j]) > limit {
			n++
			start = j
		}
	}
	return start, n >= need
}

// Line is a straight line through values at positions 0, 1, 2 and so on.
type Line struct {
	N         int
	Slope     float64 // change per point
	Intercept float64
	T         float64 // slope / standard error
	Real      bool    // |T| is above the limit for 99 percent
}

// At gives the line at a position.
func (l Line) At(i int) float64 { return l.Intercept + l.Slope*float64(i) }

// MinTrend is the smallest number of points for a trend line.
const MinTrend = 8

// Fit puts a line through the values by least squares. The slope counts as
// real when it differs from zero with 99 percent confidence (two-sided t test
// with n-2 degrees of freedom).
func Fit(v []float64) Line {
	n := len(v)
	l := Line{N: n}
	if n < 3 {
		l.Intercept = Mean(v)
		return l
	}
	mx, my := float64(n-1)/2, Mean(v)
	sxx, sxy := 0.0, 0.0
	for i, y := range v {
		d := float64(i) - mx
		sxx += d * d
		sxy += d * (y - my)
	}
	l.Slope = sxy / sxx
	l.Intercept = my - l.Slope*mx
	rest := 0.0
	for i, y := range v {
		e := y - l.At(i)
		rest += e * e
	}
	se := math.Sqrt(rest / float64(n-2) / sxx)
	small := 1e-12 * (math.Abs(my) + 1)
	switch {
	case math.Abs(l.Slope) <= small:
	case se <= small: // a perfect line
		l.T = math.Copysign(999, l.Slope)
	default:
		l.T = max(-999, min(999, l.Slope/se))
	}
	l.Real = n >= MinTrend && math.Abs(l.T) > tLimit(n-2)
	return l
}

// tLimit is the 99.5 percent point of Student's t distribution, by the
// expansion of Cornish and Fisher. The error is below 0.02 from 6 degrees on.
func tLimit(df int) float64 {
	const z = 2.575829
	v := float64(df)
	z3, z5, z7 := math.Pow(z, 3), math.Pow(z, 5), math.Pow(z, 7)
	return z + (z3+z)/(4*v) + (5*z5+16*z3+3*z)/(96*v*v) + (3*z7+19*z5+17*z3-15*z)/(384*v*v*v)
}

// Steps tells after how many more points the line reaches the limit. It is 0
// when the line is already there, and ok is false when it leads away from it.
func (l Line) Steps(limit float64, upper bool) (int, bool) {
	now := l.At(l.N - 1)
	if upper && now >= limit || !upper && now <= limit {
		return 0, true
	}
	if l.Slope == 0 || upper != (l.Slope > 0) {
		return 0, false
	}
	steps := math.Ceil((limit-now)/l.Slope - 1e-9)
	if steps > 1e6 {
		return 0, false
	}
	return int(steps), true
}

// Capability compares the distance to the nearest limit with 3 sigma.
//
//	min(high - mean, mean - low) / (3 x sigma)
//
// With one limit only that side counts. ok is false without limits or spread.
func Capability(mean, sigma float64, low, high *float64) (float64, bool) {
	if sigma <= 0 || low == nil && high == nil {
		return 0, false
	}
	d := math.Inf(1)
	if high != nil {
		d = min(d, *high-mean)
	}
	if low != nil {
		d = min(d, mean-*low)
	}
	return d / (3 * sigma), true
}

// Correlation is Pearson's r. ok is false with fewer than 3 pairs or when one
// side does not change.
func Correlation(x, y []float64) (float64, bool) {
	if len(x) != len(y) || len(x) < 3 {
		return 0, false
	}
	mx, my := Mean(x), Mean(y)
	sxx, syy, sxy := 0.0, 0.0, 0.0
	for i := range x {
		dx, dy := x[i]-mx, y[i]-my
		sxx += dx * dx
		syy += dy * dy
		sxy += dx * dy
	}
	if sxx == 0 || syy == 0 {
		return 0, false
	}
	return sxy / math.Sqrt(sxx*syy), true
}

// RealCorrelation reports whether r differs from zero with 99 percent
// confidence: t = r x sqrt((n-2) / (1 - r²)).
func RealCorrelation(r float64, n int) bool {
	if n < MinTrend {
		return false
	}
	if r*r >= 1 {
		return true
	}
	return math.Abs(r)*math.Sqrt(float64(n-2)/(1-r*r)) > tLimit(n-2)
}
