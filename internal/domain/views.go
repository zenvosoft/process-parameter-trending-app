package domain

import (
	"encoding/csv"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/platform/audit"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/fault"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/store"
	"zenvosoft.com/process-parameter-trending-app/internal/spc"
)

// Status of a parameter, the worst first.
const (
	StatusOutside = "outside" // the latest point violates the specification
	StatusAlarm   = "alarm"
	StatusDrift   = "drift"
	StatusWarning = "warning"
	StatusSilent  = "silent" // a reading is late
	StatusNew     = "new"    // no control limits yet
	StatusGood    = "good"
)

var weight = map[string]int{StatusOutside: 0, StatusAlarm: 1, StatusDrift: 2, StatusWarning: 3, StatusSilent: 4, StatusNew: 5, StatusGood: 6}

// StatusLabel is the wording shown to people.
func StatusLabel(s string) string {
	switch s {
	case StatusOutside:
		return "Outside the specification"
	case StatusAlarm:
		return "Alarm open"
	case StatusDrift:
		return "Drifting"
	case StatusWarning:
		return "Warning open"
	case StatusSilent:
		return "Reading is late"
	case StatusNew:
		return "No control limits yet"
	}
	return "Stable"
}

// View is a parameter with everything that is calculated from its readings.
type View struct {
	Parameter Parameter
	Settings  Settings
	Points    []Point
	Limits    Limits // valid now, ID 0 = none
	Forecast  Forecast
	Ability   Ability
	Open      []Signal
	Status    string
	LateSince time.Time
}

// Last is the latest point.
func (v View) Last() Point {
	if len(v.Points) == 0 {
		return Point{}
	}
	return v.Points[len(v.Points)-1]
}

// StatusText is the readable status.
func (v View) StatusText() string { return StatusLabel(v.Status) }

// ForecastText describes the trend.
func (v View) ForecastText() string { return v.Forecast.Text(v.Parameter) }

// Drifting reports whether a limit is near on the trend line.
func (v View) Drifting() bool {
	return v.Forecast.Line.Real && v.Forecast.Toward && int64(v.Forecast.Steps) <= v.Settings.Horizon
}

func (s *Service) view(tx *store.Tx, p Parameter, list []Reading, signals []Signal) View {
	v := View{Parameter: p, Settings: s.rules(tx), Points: makePoints(p, list), Status: StatusGood}
	stages := s.stages(tx, p.ID)
	judge(p, v.Points, stages)
	v.Limits = validAt(stages, time.Now())
	behind := 0
	for _, g := range signals {
		if g.Open() {
			v.Open = append(v.Open, g)
			continue
		}
		if g.Rule == RuleDrift {
			for i, x := range v.Points {
				if has(g.Keys, x.Key) {
					behind = max(behind, i+1)
				}
			}
		}
	}
	if len(v.Points) > 0 {
		v.Forecast = forecast(p, v.Points, v.Settings.Window, behind)
		v.Ability = ability(p, v.Points)
	}
	set := func(status string) {
		if weight[status] < weight[v.Status] {
			v.Status = status
		}
	}
	if v.Limits.ID == 0 {
		set(StatusNew)
	}
	if p.Every > 0 && p.Active {
		since := time.Time{}
		for _, r := range list {
			if r.At.After(since) {
				since = r.At
			}
		}
		if since.IsZero() {
			since = p.CreatedAt
		}
		if since = since.Add(time.Duration(p.Every) * time.Hour); time.Now().After(since) {
			v.LateSince = since
			set(StatusSilent)
		}
	}
	for _, g := range v.Open {
		switch {
		case g.Alarm():
			set(StatusAlarm)
		case g.Rule == RuleDrift:
			set(StatusDrift)
		default:
			set(StatusWarning)
		}
	}
	if p.Drift && v.Drifting() {
		set(StatusDrift)
	}
	if v.Last().Outside {
		set(StatusOutside)
	}
	return v
}

// Views calculates all parameters, the worst first.
func (s *Service) Views(q, process, status string, activeOnly bool) ([]View, error) {
	var out []View
	err := s.db.View(func(tx *store.Tx) error {
		readings, signals := map[int64][]Reading{}, map[int64][]Signal{}
		for _, r := range s.readings.List(tx, nil) {
			readings[r.ParameterID] = append(readings[r.ParameterID], r)
		}
		for _, g := range s.signals.List(tx, nil) {
			signals[g.ParameterID] = append(signals[g.ParameterID], g)
		}
		list := s.parameters.List(tx, func(p Parameter) bool {
			return (p.Active || !activeOnly) && (process == "" || p.Process == process) && contains(q, p.Code, p.Name, p.Process)
		})
		byName(list)
		for _, p := range list {
			if v := s.view(tx, p, readings[p.ID], signals[p.ID]); status == "" || v.Status == status {
				out = append(out, v)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i].Parameter.Active, out[j].Parameter.Active; a != b {
			return a
		}
		return weight[out[i].Status] < weight[out[j].Status]
	})
	return out, err
}

func contains(q string, fields ...string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return q == ""
}

// Processes lists the processes that parameters name.
func (s *Service) Processes() ([]string, error) {
	list, err := s.Parameters(false)
	var out []string
	for _, p := range list {
		if !has(out, p.Process) {
			out = append(out, p.Process)
		}
	}
	return out, err
}

// Detail is a parameter with its records.
type Detail struct {
	View
	Stages  []Limits // all, the newest first
	Events  []Event
	Latest  []Reading // the newest first
	Closed  []Signal
	History []audit.Entry
}

// Show returns one parameter with everything around it.
func (s *Service) Show(id int64) (Detail, error) {
	var d Detail
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.parameters.Get(tx, id)
		if err != nil {
			return err
		}
		readings := s.of(tx, id)
		signals := s.signals.List(tx, func(g Signal) bool { return g.ParameterID == id })
		d.View = s.view(tx, p, readings, signals)
		d.Stages = s.limits.List(tx, func(l Limits) bool { return l.ParameterID == id })
		sort.SliceStable(d.Stages, func(i, j int) bool { return d.Stages[i].From.After(d.Stages[j].From) })
		d.Events = s.events.List(tx, func(e Event) bool { return e.Process == p.Process })
		sort.SliceStable(d.Events, func(i, j int) bool { return d.Events[i].At.After(d.Events[j].At) })
		newest(readings)
		d.Latest = readings[:min(len(readings), 15)]
		for i := len(signals) - 1; i >= 0; i-- {
			if !signals[i].Open() && len(d.Closed) < 10 {
				d.Closed = append(d.Closed, signals[i])
			}
		}
		d.History = s.log.For(tx, "parameter", id)
		return nil
	})
	return d, err
}

func newest(list []Reading) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].At.Equal(list[j].At) {
			return list[i].At.After(list[j].At)
		}
		return list[i].ID > list[j].ID
	})
}

// ReadingRow is a reading with its parameter.
type ReadingRow struct {
	Reading   Reading
	Parameter Parameter
}

// Outside reports whether the value violates the specification.
func (r ReadingRow) Outside() bool { return r.Parameter.Outside(r.Reading.Value) }

// Readings lists readings, the newest first. Only is "outside" or "excluded".
func (s *Service) Readings(q string, parameter int64, only string) ([]ReadingRow, error) {
	var out []ReadingRow
	err := s.db.View(func(tx *store.Tx) error {
		params := map[int64]Parameter{}
		for _, p := range s.parameters.List(tx, nil) {
			params[p.ID] = p
		}
		list := s.readings.List(tx, func(r Reading) bool {
			return (parameter == 0 || r.ParameterID == parameter) && contains(q, r.Lot) &&
				(only != "outside" || !r.Excluded && params[r.ParameterID].Outside(r.Value)) && (only != "excluded" || r.Excluded)
		})
		newest(list)
		for _, r := range list {
			out = append(out, ReadingRow{r, params[r.ParameterID]})
		}
		return nil
	})
	return out, err
}

// LotRow is a batch with a summary.
type LotRow struct {
	Lot      string
	First    time.Time
	Readings int
	Outside  int
	Signals  int // open ones that started with this batch
}

// Lots lists batches, the newest first.
func (s *Service) Lots(q string) ([]LotRow, error) {
	var out []LotRow
	err := s.db.View(func(tx *store.Tx) error {
		params := map[int64]Parameter{}
		for _, p := range s.parameters.List(tx, nil) {
			params[p.ID] = p
		}
		index := map[string]int{}
		for _, r := range s.readings.List(tx, func(r Reading) bool { return contains(q, r.Lot) }) {
			k := strings.ToLower(r.Lot)
			i, ok := index[k]
			if !ok {
				i = len(out)
				index[k] = i
				out = append(out, LotRow{Lot: r.Lot, First: r.At})
			}
			if r.At.Before(out[i].First) {
				out[i].First = r.At
			}
			out[i].Readings++
			if !r.Excluded && params[r.ParameterID].Outside(r.Value) {
				out[i].Outside++
			}
		}
		for _, g := range s.signals.List(tx, Signal.Open) {
			if i, ok := index[strings.ToLower(g.Lot)]; ok {
				out[i].Signals++
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].First.After(out[j].First) })
	return out, err
}

// LotLine is one parameter within a batch.
type LotLine struct {
	Parameter Parameter
	Point     Point
	Readings  []Reading
}

// Lot returns all parameters of one batch. Missing are active parameters of
// the same processes without a reading.
func (s *Service) Lot(lot string) (lines []LotLine, missing []Parameter, signals []Signal, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		mine := map[int64][]Reading{}
		for _, r := range s.readings.List(tx, func(r Reading) bool { return same(r.Lot, lot) }) {
			mine[r.ParameterID] = append(mine[r.ParameterID], r)
		}
		if len(mine) == 0 {
			return store.ErrNotFound
		}
		processes := map[string]bool{}
		list := s.parameters.List(tx, nil)
		byName(list)
		for _, p := range list {
			if len(mine[p.ID]) == 0 {
				continue
			}
			processes[p.Process] = true
			line := LotLine{Parameter: p, Readings: mine[p.ID]}
			each := p
			each.Mode = ModeBatch // one line for the batch
			points := makePoints(each, s.of(tx, p.ID))
			judged := makePoints(p, s.of(tx, p.ID))
			judge(p, judged, s.stages(tx, p.ID))
			for _, x := range points {
				if same(x.Lot, lot) {
					line.Point = x
				}
			}
			for _, x := range judged {
				if same(x.Lot, lot) {
					line.Point.Limits = x.Limits
					for _, r := range x.Rules {
						if !has(line.Point.Rules, r) {
							line.Point.Rules = append(line.Point.Rules, r)
						}
					}
				}
			}
			lines = append(lines, line)
		}
		for _, p := range list {
			if p.Active && processes[p.Process] && len(mine[p.ID]) == 0 {
				missing = append(missing, p)
			}
		}
		signals = s.signals.List(tx, func(g Signal) bool { return same(g.Lot, lot) })
		return nil
	})
	return lines, missing, signals, err
}

// SignalRow is a signal with its parameter.
type SignalRow struct {
	Signal    Signal
	Parameter Parameter
}

// Signals lists signals: open alarms, open warnings, then closed ones.
func (s *Service) Signals(state string, parameter int64) ([]SignalRow, error) {
	var out []SignalRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, g := range s.signals.List(tx, func(g Signal) bool {
			return (state == "" || state == g.State || state == "todo" && g.Open()) && (parameter == 0 || g.ParameterID == parameter)
		}) {
			p, err := s.parameters.Get(tx, g.ParameterID)
			if err != nil {
				return err
			}
			out = append(out, SignalRow{g, p})
		}
		return nil
	})
	rank := func(g Signal) int {
		switch {
		case !g.Open():
			return 2
		case g.Alarm():
			return 0
		}
		return 1
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Signal, out[j].Signal
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return a.ID > b.ID
	})
	return out, err
}

// Signal returns one signal, its parameter with the chart, and its history.
func (s *Service) Signal(id int64) (Signal, View, []Event, []audit.Entry, error) {
	var g Signal
	var v View
	var events []Event
	var history []audit.Entry
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if g, err = s.signals.Get(tx, id); err != nil {
			return err
		}
		p, err := s.parameters.Get(tx, g.ParameterID)
		if err != nil {
			return err
		}
		v = s.view(tx, p, s.of(tx, p.ID), s.signals.List(tx, func(x Signal) bool { return x.ParameterID == p.ID }))
		events = s.events.List(tx, func(e Event) bool { return e.Process == p.Process })
		history = s.log.For(tx, "signal", id)
		return nil
	})
	return g, v, events, history, err
}

// Pair holds two parameters measured in the same batch.
type Pair struct {
	Lot  string
	X, Y float64
}

// Comparison shows whether two parameters move together.
type Comparison struct {
	X, Y  Parameter
	Pairs []Pair
	R     float64
	Known bool
	Real  bool
}

// Compare pairs the batch means of two parameters.
func (s *Service) Compare(x, y int64) (Comparison, error) {
	var c Comparison
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		if c.X, err = s.parameters.Get(tx, x); err != nil {
			return err
		}
		if c.Y, err = s.parameters.Get(tx, y); err != nil {
			return err
		}
		a, b := c.X, c.Y
		a.Mode, b.Mode = ModeBatch, ModeBatch
		other := map[string]float64{}
		for _, p := range makePoints(b, s.of(tx, y)) {
			other[p.Key] = p.Value
		}
		var vx, vy []float64
		for _, p := range makePoints(a, s.of(tx, x)) {
			if v, ok := other[p.Key]; ok {
				c.Pairs = append(c.Pairs, Pair{p.Lot, p.Value, v})
				vx, vy = append(vx, p.Value), append(vy, v)
			}
		}
		c.R, c.Known = spc.Correlation(vx, vy)
		c.Real = c.Known && spc.RealCorrelation(c.R, len(vx))
		return nil
	})
	return c, err
}

// ReportRow is one parameter in a period.
type ReportRow struct {
	Parameter Parameter
	Points    int
	Mean      float64
	Spread    float64
	Min, Max  float64
	Outside   int // points outside the specification
	Ability   Ability
	Signals   int
	Alarms    int
	OpenNow   int
	Excluded  int
}

// Report covers a period, both days included.
func (s *Service) Report(from, to time.Time) ([]ReportRow, error) {
	var out []ReportRow
	end := to.AddDate(0, 0, 1)
	inside := func(t time.Time) bool { return !t.Before(from) && t.Before(end) }
	err := s.db.View(func(tx *store.Tx) error {
		list := s.parameters.List(tx, nil)
		byName(list)
		for _, p := range list {
			readings := s.of(tx, p.ID)
			points := makePoints(p, readings)
			judge(p, points, s.stages(tx, p.ID))
			row := ReportRow{Parameter: p}
			var used []Point
			var v []float64
			for _, x := range points {
				if !inside(x.At) {
					continue
				}
				if len(used) == 0 {
					row.Min, row.Max = x.Min, x.Max
				}
				used, v = append(used, x), append(v, x.Value)
				row.Min, row.Max = min(row.Min, x.Min), max(row.Max, x.Max)
				if x.Outside {
					row.Outside++
				}
			}
			row.Points, row.Mean, row.Spread = len(used), spc.Mean(v), spc.StdDev(v)
			if len(used) > 0 {
				row.Ability = ability(p, used)
			}
			for _, r := range readings {
				if r.Excluded && inside(r.At) {
					row.Excluded++
				}
			}
			for _, g := range s.signals.List(tx, func(g Signal) bool { return g.ParameterID == p.ID && inside(g.At) }) {
				row.Signals++
				if g.Alarm() {
					row.Alarms++
				}
				if g.Open() {
					row.OpenNow++
				}
			}
			if p.Active || row.Points > 0 {
				out = append(out, row)
			}
		}
		return nil
	})
	return out, err
}

var layouts = []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"}

// ParseTime reads a time with the year first. Times without a zone are local.
func ParseTime(text string) (time.Time, bool) {
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, strings.TrimSpace(text), time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ParseValues reads a table with the columns parameter, lot, time and value.
// It accepts commas, semicolons or tabs, and a decimal comma when the comma
// does not separate the columns.
func (s *Service) ParseValues(text string) ([]Value, error) {
	text = strings.TrimSpace(strings.NewReplacer("\ufeff", "", "\r\n", "\n", "\r", "\n").Replace(text))
	if text == "" {
		return nil, fault.Invalid("text", "Choose a file or paste the table.")
	}
	head, _, _ := strings.Cut(text, "\n")
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord, r.LazyQuotes, r.TrimLeadingSpace = -1, true, true
	for _, sep := range []rune{'\t', ';', ','} {
		if strings.ContainsRune(head, sep) {
			r.Comma = sep
			break
		}
	}
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fault.Invalid("text", "The table cannot be read: %v", err)
	}
	column := map[string]int{}
	for i, name := range rows[0] {
		column[strings.ToLower(strings.TrimSpace(name))] = i
	}
	for _, need := range []string{"parameter", "lot", "time", "value"} {
		if _, ok := column[need]; !ok {
			return nil, fault.Invalid("text", "The column %q is missing in the first line. Needed: parameter, lot, time, value.", need)
		}
	}
	list, err := s.Parameters(false)
	if err != nil {
		return nil, err
	}
	codes := map[string]int64{}
	for _, p := range list {
		codes[strings.ToLower(p.Code)] = p.ID
	}
	var out []Value
	var bad []string
	for i, row := range rows[1:] {
		cell := func(name string) string {
			if c := column[name]; c < len(row) {
				return strings.TrimSpace(row[c])
			}
			return ""
		}
		number := cell("value")
		if r.Comma != ',' {
			number = strings.Replace(number, ",", ".", 1)
		}
		id, ok1 := codes[strings.ToLower(cell("parameter"))]
		at, ok2 := ParseTime(cell("time"))
		v, err := strconv.ParseFloat(number, 64)
		problem := ""
		switch {
		case !ok1:
			problem = fmt.Sprintf("parameter %q does not exist", cell("parameter"))
		case cell("lot") == "" || len([]rune(cell("lot"))) > 60:
			problem = "the batch is missing or too long"
		case !ok2:
			problem = fmt.Sprintf("time %q, write it like 2026-12-31 14:05", cell("time"))
		case err != nil || math.IsNaN(v) || math.Abs(v) > 1e12:
			problem = fmt.Sprintf("value %q is no number", cell("value"))
		}
		if problem != "" {
			bad = append(bad, fmt.Sprintf("line %d: %s", i+2, problem))
			if len(bad) == 5 {
				break
			}
			continue
		}
		out = append(out, Value{ParameterID: id, Lot: cell("lot"), At: at, Value: v})
	}
	if len(bad) > 0 {
		return nil, fault.Invalid("text", "Nothing was imported. %s.", strings.Join(bad, "; "))
	}
	if len(out) == 0 {
		return nil, fault.Invalid("text", "There are no lines below the column names.")
	}
	return out, nil
}
