package domain

import (
	"strings"
	"testing"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/spc"
)

var start = time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)

func series(values ...float64) []Reading {
	var out []Reading
	for i, v := range values {
		r := Reading{Lot: "L" + string(rune('A'+i)), At: start.AddDate(0, 0, i), Value: v}
		r.ID = int64(i + 1)
		out = append(out, r)
	}
	return out
}

func TestPoints(t *testing.T) {
	p := Parameter{Mode: ModeBatch, HasHigh: true, High: 10}
	list := []Reading{{Lot: "A", At: start, Value: 9}, {Lot: "B", At: start.Add(time.Hour), Value: 5}, {Lot: "a", At: start.Add(2 * time.Hour), Value: 11}, {Lot: "B", At: start, Value: 100, Excluded: true}}
	x := makePoints(p, list)
	if len(x) != 2 || x[0].Value != 10 || x[0].N != 2 || !x[0].Outside || x[1].Value != 5 || x[1].Outside {
		t.Errorf("%+v", x)
	}
	p.Mode = ModeEach
	if x = makePoints(p, list); len(x) != 3 || x[2].Value != 11 || !x[2].Outside {
		t.Errorf("%+v", x)
	}
}

func TestJudgeStages(t *testing.T) {
	p := Parameter{Mode: ModeEach, Run: true}
	points := makePoints(p, series(1.1, 1.2, 1.1, 1.3, 1.2, 1.1, 1.2, 1.1, 1.2, 1.1))
	one, two := Limits{Center: 1, Sigma: 1, From: start}, Limits{Center: 1, Sigma: 1, From: start.AddDate(0, 0, 5)}
	one.ID, two.ID = 1, 2
	if f := judge(p, points, []Limits{one}); len(f) != 2 || f[0].Index != 8 || f[0].Rule != spc.RuleRun {
		t.Errorf("one stage: %+v", f)
	}
	points = makePoints(p, series(1.1, 1.2, 1.1, 1.3, 1.2, 1.1, 1.2, 1.1, 1.2, 1.1))
	if f := judge(p, points, []Limits{one, two}); len(f) != 0 {
		t.Errorf("new limits start a new count: %+v", f)
	}
	p.Run = false
	if f := judge(p, points, []Limits{one}); len(f) != 0 {
		t.Errorf("the rule is off: %+v", f)
	}
}

func TestForecast(t *testing.T) {
	p := Parameter{Mode: ModeBatch, Unit: "bar", HasLow: true, Low: 0, HasHigh: true, High: 12}
	points := makePoints(p, series(1, 2, 3.1, 4, 4.9, 6, 7, 8, 9.1))
	f := forecast(p, points, 20, 0)
	if !f.Line.Real || !f.Toward || !f.Upper || f.Steps != 3 || !strings.Contains(f.Text(p), "in about 3 batches") {
		t.Errorf("%+v %s", f, f.Text(p))
	}
	if f = forecast(p, points, 20, 5); f.Line.N != 4 || f.Line.Real {
		t.Errorf("only points behind a closed signal count: %+v", f)
	}
	p.HasHigh = false
	if f = forecast(p, points, 20, 0); f.Toward || !strings.Contains(f.Text(p), "no specification limit on that side") {
		t.Errorf("%+v", f)
	}
	if f = forecast(p, makePoints(p, series(10, 9, 8, 7, 6, 5, 4, 3, 2)), 20, 0); f.Upper || f.Steps != 2 {
		t.Errorf("falling: %+v", f)
	}
}

func TestNumber(t *testing.T) {
	for v, want := range map[float64]string{0: "0", 0.1 + 0.2: "0.3", 1234567: "1234567", 7.25: "7.25", -0.00012345678: "-0.000123457", 100: "100", 99.99999999: "100"} {
		if got := Number(v); got != want {
			t.Errorf("Number(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestParseTime(t *testing.T) {
	for _, ok := range []string{"2026-12-31 14:05", "2026-12-31T14:05:00Z", "2026-12-31"} {
		if _, good := ParseTime(ok); !good {
			t.Errorf("%q was refused", ok)
		}
	}
	for _, bad := range []string{"12/31/2026", "31.12.2026", "", "2026-13-01"} {
		if _, good := ParseTime(bad); good {
			t.Errorf("%q was accepted", bad)
		}
	}
}
