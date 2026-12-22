// Package chart draws control charts, small lines and scatter plots as SVG.
package chart

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"strings"
	"time"
)

// Point is one point with the limits that are valid for it.
type Point struct {
	Value                float64
	Label                string // batch
	Title                string // tooltip
	Link                 string
	At                   time.Time
	Bad, Marked          bool // outside the specification, or a rule is broken
	HasLimits            bool
	Center, Lower, Upper float64
}

// Mark is a change at the process.
type Mark struct {
	At   time.Time
	Text string
}

// Control describes a control chart.
type Control struct {
	Points    []Point
	Unit      string
	Low, High *float64 // specification
	Marks     []Mark
	Trend     []float64 // values of the trend line for the last points and beyond
	Ahead     int       // how many of them lie in the future
	Format    func(float64) string
}

const (
	width, height           = 1000.0, 360.0
	left, right, top, floor = 70.0, 90.0, 18.0, 40.0
)

type builder struct{ strings.Builder }

func (b *builder) add(format string, a ...any) { fmt.Fprintf(b, format, a...) }

// scale maps values to pixels.
type scale struct{ min, max float64 }

func newScale(v []float64) scale {
	s := scale{math.Inf(1), math.Inf(-1)}
	for _, x := range v {
		s.min, s.max = min(s.min, x), max(s.max, x)
	}
	if s.min > s.max {
		return scale{0, 1}
	}
	pad := (s.max - s.min) * .06
	if pad == 0 {
		pad = max(math.Abs(s.max)*.05, 1e-9)
	}
	return scale{s.min - pad, s.max + pad}
}

func (s scale) y(v float64) float64 {
	return height - floor - (v-s.min)/(s.max-s.min)*(height-floor-top)
}

// ticks gives about five round values inside the scale.
func (s scale) ticks() []float64 {
	step := math.Pow(10, math.Floor(math.Log10((s.max-s.min)/5)))
	for _, f := range []float64{1, 2, 5, 10} {
		if (s.max-s.min)/(step*f) <= 6 {
			step *= f
			break
		}
	}
	var out []float64
	for v := math.Ceil(s.min/step) * step; v <= s.max+step*1e-9 && len(out) < 12; v += step {
		out = append(out, v)
	}
	return out
}

// Draw returns the chart. Without points it is empty.
func (c Control) Draw() template.HTML {
	n := len(c.Points)
	if n == 0 {
		return ""
	}
	var core []float64
	for _, p := range c.Points {
		core = append(core, p.Value)
		if p.HasLimits {
			core = append(core, p.Lower, p.Upper)
		}
	}
	s := newScale(core)
	var far []string
	for _, l := range []*float64{c.Low, c.High} { // a distant limit would press the line flat
		if l == nil {
			continue
		}
		wide := newScale(append(append([]float64{}, core...), *l))
		if wide.max-wide.min > 5*(s.max-s.min) {
			far = append(far, c.Format(*l))
			continue
		}
		core = append(core, *l)
	}
	for _, v := range c.Trend {
		if v >= s.min-(s.max-s.min) && v <= s.max+(s.max-s.min) {
			core = append(core, v)
		}
	}
	s = newScale(core)
	total := max(n+c.Ahead, 2)
	x := func(i int) float64 { return left + (width-left-right)*float64(i)/float64(total-1) }

	var b builder
	b.add(`<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="Control chart, %d points">`, width, height, n)
	for _, v := range s.ticks() {
		b.add(`<line class="grid-line" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/><text class="tick" x="%g" y="%.1f" text-anchor="end">%s</text>`, left, width-right, s.y(v), s.y(v), left-8, s.y(v)+4, html.EscapeString(c.Format(v)))
	}
	used := []float64{}
	note := func(v float64, class, text string) {
		y := s.y(v)
		for _, u := range used { // labels must not cover each other
			if math.Abs(u-y) < 13 {
				return
			}
		}
		used = append(used, y)
		b.add(`<text class="%s-text" x="%g" y="%.1f">%s</text>`, class, width-right+6, y+4, html.EscapeString(text))
	}
	inside := func(v *float64) bool { return v != nil && *v >= s.min && *v <= s.max }
	for _, l := range []*float64{c.High, c.Low} {
		if inside(l) {
			b.add(`<line class="spec" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/>`, left, width-right, s.y(*l), s.y(*l))
			note(*l, "spec", "Spec "+c.Format(*l))
		}
	}
	for i := 0; i < n; { // one step for every set of limits
		j := i
		for j < n && c.Points[j].HasLimits == c.Points[i].HasLimits && c.Points[j].Center == c.Points[i].Center && c.Points[j].Upper == c.Points[i].Upper {
			j++
		}
		if p := c.Points[i]; p.HasLimits {
			half := (width - left - right) / float64(total-1) / 2
			from, to := max(left, x(i)-half), min(width-right, x(j-1)+half)
			for _, l := range []struct {
				v     float64
				class string
			}{{p.Upper, "control"}, {p.Center, "center"}, {p.Lower, "control"}} {
				b.add(`<line class="%s" x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f"/>`, l.class, from, to, s.y(l.v), s.y(l.v))
			}
		}
		i = j
	}
	if p := c.Points[n-1]; p.HasLimits {
		note(p.Upper, "control", "UCL "+c.Format(p.Upper))
		note(p.Lower, "control", "LCL "+c.Format(p.Lower))
		note(p.Center, "center", "Mean "+c.Format(p.Center))
	}
	for _, m := range c.Marks {
		if m.At.Before(c.Points[0].At) {
			continue
		}
		i := 0
		for i < n && c.Points[i].At.Before(m.At) {
			i++
		}
		px := (x(max(i-1, 0)) + x(min(i, n-1))) / 2
		if i == n {
			px = x(n-1) + 6
		}
		b.add(`<g><title>%s: %s</title><line class="event" x1="%.1f" x2="%.1f" y1="%g" y2="%g"/><circle class="event-dot" cx="%.1f" cy="%g" r="5"/></g>`, m.At.Local().Format("2 Jan 2006"), html.EscapeString(m.Text), px, px, top, height-floor, px, top)
	}
	b.add(`<polyline class="line" points="`)
	for i, p := range c.Points {
		b.add("%.1f,%.1f ", x(i), s.y(p.Value))
	}
	b.add(`"/>`)
	if len(c.Trend) > 1 {
		b.add(`<polyline class="trend" points="`)
		first := n + c.Ahead - len(c.Trend)
		for i, v := range c.Trend {
			if v >= s.min && v <= s.max {
				b.add("%.1f,%.1f ", x(first+i), s.y(v))
			}
		}
		b.add(`"/>`)
	}
	for i, p := range c.Points {
		px, py := x(i), s.y(p.Value)
		if p.Link != "" {
			b.add(`<a href="%s">`, html.EscapeString(p.Link))
		}
		switch {
		case p.Bad:
			b.add(`<rect class="bad" x="%.1f" y="%.1f" width="12" height="12">`, px-6, py-6)
		case p.Marked:
			b.add(`<path class="marked" d="M%.1f %.1fl7 7-7 7-7-7z">`, px, py-7)
		default:
			b.add(`<circle class="dot" cx="%.1f" cy="%.1f" r="4">`, px, py)
		}
		b.add(`<title>%s</title>`, html.EscapeString(p.Title))
		b.add(`%s`, map[bool]string{true: "</rect>", false: ""}[p.Bad])
		if !p.Bad {
			b.add(`%s`, map[bool]string{true: "</path>", false: "</circle>"}[p.Marked])
		}
		if p.Link != "" {
			b.add(`</a>`)
		}
	}
	every := (n + 7) / 8
	for i := 0; i < n; i += every {
		b.add(`<text class="tick" x="%.1f" y="%g" text-anchor="middle">%s</text>`, x(i), height-floor+18, html.EscapeString(short(c.Points[i].Label, 13)))
	}
	b.add(`<text class="tick" x="%g" y="%g">%s</text>`, 4.0, 12.0, html.EscapeString(c.Unit))
	if len(far) > 0 {
		b.add(`<text class="spec-text" x="%g" y="%g" text-anchor="end">Not in the picture: specification limit %s</text>`, width-right, height-4, html.EscapeString(strings.Join(far, " and ")))
	}
	b.add(`</svg>`)
	return template.HTML(b.String()) // all texts are escaped above
}

func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// Spark draws a small line without axes. The last point is marked.
func Spark(v []float64, low, high *float64, bad bool) template.HTML {
	if len(v) < 2 {
		return ""
	}
	s := newScale(v)
	x := func(i int) float64 { return 3 + 134*float64(i)/float64(len(v)-1) }
	y := func(a float64) float64 { return 33 - (a-s.min)/(s.max-s.min)*30 }
	var b builder
	b.add(`<svg class="spark" viewBox="0 0 140 36" aria-hidden="true">`)
	for _, l := range []*float64{low, high} {
		if l != nil && *l >= s.min && *l <= s.max {
			b.add(`<line class="spec" x1="0" x2="140" y1="%.1f" y2="%.1f"/>`, y(*l), y(*l))
		}
	}
	b.add(`<polyline class="line" points="`)
	for i, a := range v {
		b.add("%.1f,%.1f ", x(i), y(a))
	}
	class := "dot"
	if bad {
		class = "bad"
	}
	b.add(`"/><circle class="%s" cx="%.1f" cy="%.1f" r="3.5"/></svg>`, class, x(len(v)-1), y(v[len(v)-1]))
	return template.HTML(b.String())
}

// Dot is one point of a scatter plot.
type Dot struct {
	X, Y  float64
	Title string
}

// Scatter draws two parameters against each other.
func Scatter(dots []Dot, xName, yName string, format func(float64) string) template.HTML {
	if len(dots) == 0 {
		return ""
	}
	var xs, ys []float64
	for _, d := range dots {
		xs, ys = append(xs, d.X), append(ys, d.Y)
	}
	sx, sy := newScale(xs), newScale(ys)
	x := func(v float64) float64 { return left + (v-sx.min)/(sx.max-sx.min)*(width-left-30) }
	var b builder
	b.add(`<svg class="chart" viewBox="0 0 %g %g" role="img" aria-label="Scatter plot, %d batches">`, width, height, len(dots))
	for _, v := range sy.ticks() {
		b.add(`<line class="grid-line" x1="%g" x2="%g" y1="%.1f" y2="%.1f"/><text class="tick" x="%g" y="%.1f" text-anchor="end">%s</text>`, left, width-30, sy.y(v), sy.y(v), left-8, sy.y(v)+4, html.EscapeString(format(v)))
	}
	for _, v := range sx.ticks() {
		b.add(`<line class="grid-line" x1="%.1f" x2="%.1f" y1="%g" y2="%g"/><text class="tick" x="%.1f" y="%g" text-anchor="middle">%s</text>`, x(v), x(v), top, height-floor, x(v), height-floor+16, html.EscapeString(format(v)))
	}
	for _, d := range dots {
		b.add(`<circle class="dot big" cx="%.1f" cy="%.1f" r="5"><title>%s</title></circle>`, x(d.X), sy.y(d.Y), html.EscapeString(d.Title))
	}
	b.add(`<text class="tick" x="%g" y="%g" text-anchor="end">%s</text><text class="tick" x="4" y="12">%s</text></svg>`, width-30, height-4, html.EscapeString(xName), html.EscapeString(yName))
	return template.HTML(b.String())
}
