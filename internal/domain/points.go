package domain

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/spc"
)

// Point is one point on a control chart.
type Point struct {
	Key     string
	Lot     string
	At      time.Time // of the first reading
	Value   float64   // the reading, or the mean of the batch
	Min     float64
	Max     float64
	N       int
	Limits  Limits // those valid at this time, ID 0 = none
	Rules   []string
	Outside bool // at least one reading violates the specification
}

// Text describes the point for a tooltip.
func (p Point) Text(unit string) string {
	out := fmt.Sprintf("%s, %s: %s %s", p.Lot, p.At.Local().Format("2 Jan 2006 15:04"), Number(p.Value), unit)
	if p.N > 1 {
		out += fmt.Sprintf(" (mean of %d, %s to %s)", p.N, Number(p.Min), Number(p.Max))
	}
	for _, r := range p.Rules {
		out += "\n" + RuleLabel(r)
	}
	return out
}

// makePoints turns readings into points in the order of time. Excluded
// readings do not count.
func makePoints(p Parameter, list []Reading) []Point {
	used := make([]Reading, 0, len(list))
	for _, r := range list {
		if !r.Excluded {
			used = append(used, r)
		}
	}
	sort.SliceStable(used, func(i, j int) bool {
		if !used[i].At.Equal(used[j].At) {
			return used[i].At.Before(used[j].At)
		}
		return used[i].ID < used[j].ID
	})
	out := make([]Point, 0, len(used))
	index, sums := map[string]int{}, map[string]float64{}
	for _, r := range used {
		if p.Mode != ModeBatch {
			out = append(out, Point{Key: fmt.Sprintf("r%d", r.ID), Lot: r.Lot, At: r.At, Value: r.Value, Min: r.Value, Max: r.Value, N: 1, Outside: p.Outside(r.Value)})
			continue
		}
		key := "b" + strings.ToLower(r.Lot)
		i, seen := index[key]
		if !seen {
			i = len(out)
			index[key] = i
			out = append(out, Point{Key: key, Lot: r.Lot, At: r.At, Min: r.Value, Max: r.Value})
		}
		x := &out[i]
		sums[key] += r.Value
		x.N++
		x.Value = sums[key] / float64(x.N)
		x.Min, x.Max = min(x.Min, r.Value), max(x.Max, r.Value)
		x.Outside = x.Outside || p.Outside(r.Value)
	}
	return out
}

// flag is a broken rule at a point.
type flag struct {
	spc.Flag
	Detail string
}

// judge gives every point its control limits and marks broken rules. New
// limits start a new count for the rules that look at several points.
func judge(p Parameter, points []Point, limits []Limits) []flag {
	var out []flag
	for i := range points {
		points[i].Limits = validAt(limits, points[i].At)
		if points[i].Outside {
			worst := points[i].Max
			if p.HasLow && points[i].Min < p.Low {
				worst = points[i].Min
			}
			out = append(out, flag{spc.Flag{Index: i, Start: i, Rule: RuleSpec}, fmt.Sprintf("%s%s, allowed: %s", Number(worst), p.after(), p.Range())})
		}
	}
	for start := 0; start < len(points); {
		l, end := points[start].Limits, start
		for end < len(points) && points[end].Limits.ID == l.ID {
			end++
		}
		if l.ID != 0 && l.Sigma > 0 {
			z := make([]float64, 0, end-start)
			for _, x := range points[start:end] {
				z = append(z, (x.Value-l.Center)/l.Sigma)
			}
			for _, f := range spc.Check(z) {
				if !p.uses(f.Rule) {
					continue
				}
				v := points[start+f.Index].Value
				f.Index, f.Start = f.Index+start, f.Start+start
				detail := fmt.Sprintf("%s%s, control limits %s to %s", p.Num(v), p.after(), p.Num(l.Lower()), p.Num(l.Upper()))
				if f.Rule != spc.RuleBeyond {
					side := "above"
					if v < l.Center {
						side = "below"
					}
					detail = fmt.Sprintf("%s to %s%s, now %s the center %s", p.Num(points[f.Start].Value), p.Num(v), p.after(), side, p.Num(l.Center))
				}
				out = append(out, flag{f, detail})
			}
		}
		start = end
	}
	for _, f := range out {
		points[f.Index].Rules = append(points[f.Index].Rules, f.Rule)
	}
	return out
}

func validAt(limits []Limits, at time.Time) Limits {
	var out Limits
	for _, l := range limits { // in the order of From
		if !l.From.After(at) {
			out = l
		}
	}
	return out
}

// Forecast is the trend line of the latest points.
type Forecast struct {
	Line    spc.Line
	Start   int // index of the first point used
	Toward  bool
	Upper   bool
	Limit   float64
	Steps   int
	Reached bool // the line is already at the limit
}

// Text describes the forecast.
func (f Forecast) Text(p Parameter) string {
	if f.Line.N < spc.MinTrend {
		return fmt.Sprintf("Not enough points for a trend line, %d are needed.", spc.MinTrend)
	}
	if !f.Line.Real {
		return fmt.Sprintf("No clear trend in the latest %d %s.", f.Line.N, p.Word())
	}
	way := "rises"
	if f.Line.Slope < 0 {
		way = "falls"
	}
	out := fmt.Sprintf("It %s by %s%s per 10 %s.", way, Number(round(math.Abs(f.Line.Slope)*10)), p.after(), p.Word())
	if !f.Toward {
		return out + " There is no specification limit on that side."
	}
	if f.Reached {
		return out + fmt.Sprintf(" The trend line is already at the limit %s%s.", Number(f.Limit), p.after())
	}
	return out + fmt.Sprintf(" If this goes on, it reaches the limit %s%s in about %d %s.", Number(f.Limit), p.after(), f.Steps, p.Word())
}

// round keeps three significant digits, more would pretend precision.
func round(v float64) float64 {
	if v == 0 {
		return 0
	}
	f := math.Pow(10, 2-math.Floor(math.Log10(math.Abs(v))))
	return math.Round(v*f) / f
}

// forecast fits a line to the latest points of the current control limits,
// not before the point with the index since.
func forecast(p Parameter, points []Point, window int64, since int) Forecast {
	n := len(points)
	start := max(since, n-int(window), 0)
	for start < n && points[start].Limits.ID != points[n-1].Limits.ID {
		start++
	}
	v := make([]float64, 0, n-start)
	for _, x := range points[start:] {
		v = append(v, x.Value)
	}
	f := Forecast{Line: spc.Fit(v), Start: start}
	if !f.Line.Real {
		return f
	}
	f.Upper = f.Line.Slope > 0
	switch {
	case f.Upper && p.HasHigh:
		f.Limit = p.High
	case !f.Upper && p.HasLow:
		f.Limit = p.Low
	default:
		return f
	}
	f.Steps, f.Toward = f.Line.Steps(f.Limit, f.Upper)
	f.Reached = f.Toward && f.Steps == 0
	return f
}

// Ability says how well the process fits into its specification.
type Ability struct {
	N      int
	Mean   float64
	Sigma  float64 // short-term, from moving ranges
	Spread float64 // standard deviation of all points
	Cpk    float64 // with Sigma
	Ppk    float64 // with Spread
	Known  bool
}

// ability uses the points of the current control limits. At least 10 points
// are needed.
func ability(p Parameter, points []Point) Ability {
	var v []float64
	for _, x := range points {
		if x.Limits.ID == points[len(points)-1].Limits.ID {
			v = append(v, x.Value)
		}
	}
	b := spc.NewBase(v)
	a := Ability{N: len(v), Mean: b.Mean, Sigma: b.Sigma, Spread: spc.StdDev(v)}
	if len(v) < 10 {
		return a
	}
	low, high := p.limits()
	var ok1, ok2 bool
	a.Cpk, ok1 = spc.Capability(a.Mean, a.Sigma, low, high)
	a.Ppk, ok2 = spc.Capability(a.Mean, a.Spread, low, high)
	a.Known = ok1 && ok2
	return a
}
