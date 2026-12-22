package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/platform/audit"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/fault"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/store"
	"zenvosoft.com/process-parameter-trending-app/internal/spc"
)

// Service is the entry point to all operations.
type Service struct {
	db         *store.DB
	log        *audit.Log
	settings   *store.Table[Settings, *Settings]
	parameters *store.Table[Parameter, *Parameter]
	readings   *store.Table[Reading, *Reading]
	limits     *store.Table[Limits, *Limits]
	events     *store.Table[Event, *Event]
	signals    *store.Table[Signal, *Signal]
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db:         db,
		log:        log,
		settings:   store.NewTable[Settings](db, "settings"),
		parameters: store.NewTable[Parameter](db, "parameters"),
		readings:   store.NewTable[Reading](db, "readings"),
		limits:     store.NewTable[Limits](db, "limits"),
		events:     store.NewTable[Event](db, "events"),
		signals:    store.NewTable[Signal](db, "signals"),
	}
}

func (s *Service) rules(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return defaults()
}

// Settings returns the common settings.
func (s *Service) Settings() (Settings, error) {
	var v Settings
	err := s.db.View(func(tx *store.Tx) error {
		v = s.rules(tx)
		return nil
	})
	return v, err
}

// SaveSettings replaces the common settings.
func (s *Service) SaveSettings(actor string, v Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		old, exists := s.settings.First(tx, nil)
		var err error
		if exists {
			v.Meta = old.Meta
			err = s.settings.Update(tx, &v)
		} else {
			err = s.settings.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("trend over %d, warn %d before, %d points for limits, Cpk %s", v.Window, v.Horizon, v.Minimum, Number(v.Goal)))
	})
}

// SaveParameter adds a parameter when p.ID is zero and changes it otherwise.
// The way of making points is fixed once control limits exist.
func (s *Service) SaveParameter(actor string, p Parameter) (int64, error) {
	if p.HasLow && p.HasHigh && p.Low >= p.High {
		return 0, fault.Invalid("high", "The upper limit must be above the lower limit.")
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.parameters.First(tx, func(x Parameter) bool { return x.ID != p.ID && same(x.Code, p.Code) }); dup {
			return fault.Invalid("code", "Parameter %s already exists.", p.Code)
		}
		if p.ID == 0 {
			p.Active = true
			if err := s.parameters.Insert(tx, &p); err != nil {
				return err
			}
			return s.log.Add(tx, actor, "created", "parameter", p.ID, p.Label()+", "+p.Range())
		}
		old, err := s.parameters.Get(tx, p.ID)
		if err != nil {
			return err
		}
		if old.Mode != p.Mode && s.limits.Count(tx, func(l Limits) bool { return l.ParameterID == p.ID && l.Withdrawn == "" }) > 0 {
			return fault.Invalid("mode", "Control limits exist for the old way of making points. Withdraw them first.")
		}
		p.Meta = old.Meta
		if err := s.parameters.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "parameter", p.ID, fmt.Sprintf("%s, %s (before: %s), active %t", p.Label(), p.Range(), old.Range(), p.Active))
	})
	return p.ID, err
}

// Parameter returns one parameter.
func (s *Service) Parameter(id int64) (Parameter, error) {
	var p Parameter
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		p, err = s.parameters.Get(tx, id)
		return err
	})
	return p, err
}

// Parameters lists parameters by process and code.
func (s *Service) Parameters(activeOnly bool) ([]Parameter, error) {
	var out []Parameter
	err := s.db.View(func(tx *store.Tx) error {
		out = s.parameters.List(tx, func(p Parameter) bool { return p.Active || !activeOnly })
		return nil
	})
	byName(out)
	return out, err
}

func byName(list []Parameter) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Process != list[j].Process {
			return list[i].Process < list[j].Process
		}
		return list[i].Code < list[j].Code
	})
}

// Value is a reading on its way into the program.
type Value struct {
	ParameterID int64
	Lot         string
	At          time.Time
	Value       float64
}

// Result counts what was stored.
type Result struct {
	Added   int
	Skipped int // exactly the same reading was there already
	Signals []Signal
}

// Text describes the result.
func (r Result) Text() string {
	out := fmt.Sprintf("Values saved: %d.", r.Added)
	if r.Skipped > 0 {
		out += fmt.Sprintf(" Already there: %d.", r.Skipped)
	}
	if len(r.Signals) > 0 {
		out += fmt.Sprintf(" New signals: %d.", len(r.Signals))
	}
	return out
}

func key(parameter int64, lot string, at time.Time) string {
	return fmt.Sprintf("%d|%s|%d", parameter, strings.ToLower(lot), at.Unix())
}

// Add stores readings, all or none, and raises signals. Quiet is for old
// data: nothing is signalled then.
func (s *Service) Add(actor, source string, quiet bool, values []Value) (Result, error) {
	var res Result
	err := s.db.Update(func(tx *store.Tx) error {
		res = Result{}
		known, params := map[int64]Parameter{}, map[int64]time.Time{}
		var order []int64
		have := map[string]float64{}
		for _, r := range s.readings.List(tx, nil) {
			have[key(r.ParameterID, r.Lot, r.At)] = r.Value
		}
		for i, v := range values {
			p, ok := known[v.ParameterID]
			if !ok {
				var err error
				if p, err = s.parameters.Get(tx, v.ParameterID); err != nil {
					return fault.Invalid("", "Value %d: this parameter does not exist.", i+1)
				}
				if !p.Active {
					return fault.Invalid("", "%s is not in use.", p.Label())
				}
				known[p.ID] = p
				order = append(order, p.ID)
			}
			if v.Lot == "" {
				return fault.Invalid("lot", "%s: the batch is missing.", p.Code)
			}
			if v.At.After(time.Now().Add(5 * time.Minute)) {
				return fault.Invalid("at", "%s, batch %s: the time is in the future.", p.Code, v.Lot)
			}
			k := key(p.ID, v.Lot, v.At)
			if old, dup := have[k]; dup {
				if old != v.Value {
					return fault.Invalid("", "%s, batch %s has another value at the same time: %s. Exclude that one first and enter the new value one minute later.", p.Code, v.Lot, Number(old))
				}
				res.Skipped++
				continue
			}
			have[k] = v.Value
			r := Reading{ParameterID: p.ID, Lot: v.Lot, At: v.At.UTC(), Value: v.Value, Source: source, By: actor}
			if err := s.readings.Insert(tx, &r); err != nil {
				return err
			}
			res.Added++
			if first, seen := params[p.ID]; !seen || r.At.Before(first) {
				params[p.ID] = r.At
			}
		}
		if res.Added == 0 {
			return nil
		}
		if !quiet {
			for _, id := range order {
				if first, touched := params[id]; touched {
					raised, err := s.raise(tx, known[id], first)
					if err != nil {
						return err
					}
					res.Signals = append(res.Signals, raised...)
				}
			}
		}
		return s.log.Add(tx, actor, "added readings", "reading", 0, fmt.Sprintf("%d values by %s", res.Added, source))
	})
	return res, err
}

func (s *Service) of(tx *store.Tx, p int64) []Reading {
	return s.readings.List(tx, func(r Reading) bool { return r.ParameterID == p })
}

func (s *Service) stages(tx *store.Tx, p int64) []Limits {
	out := s.limits.List(tx, func(l Limits) bool { return l.ParameterID == p && l.Withdrawn == "" })
	sort.SliceStable(out, func(i, j int) bool { return out[i].From.Before(out[j].From) })
	return out
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// raise looks at the points from a time on and opens signals. An open signal
// of the same rule takes further points. After a closed one, the rules that
// look at several points start to count again behind it.
func (s *Service) raise(tx *store.Tx, p Parameter, from time.Time) ([]Signal, error) {
	points := makePoints(p, s.of(tx, p.ID))
	flags := judge(p, points, s.stages(tx, p.ID))
	index := map[string]int{}
	first := len(points)
	for i, x := range points {
		index[x.Key] = i
		if !x.At.Before(from) {
			first = min(first, i)
		}
	}
	if p.Mode == ModeBatch { // a late reading can belong to an earlier point
		for _, r := range s.of(tx, p.ID) {
			if !r.At.Before(from) {
				if i, ok := index["b"+strings.ToLower(r.Lot)]; ok {
					first = min(first, i)
				}
			}
		}
	}
	set := s.rules(tx)
	open := map[string]Signal{}
	behind := map[string]int{} // index behind the last closed signal
	covered := map[string]bool{}
	for _, g := range s.signals.List(tx, func(g Signal) bool { return g.ParameterID == p.ID }) {
		if g.Open() {
			open[g.Rule] = g
			continue
		}
		for _, k := range g.Keys {
			covered[g.Rule+k] = true
			if i, ok := index[k]; ok {
				behind[g.Rule] = max(behind[g.Rule], i+1)
			}
		}
	}
	if p.Drift && len(points) > 0 {
		f := forecast(p, points, set.Window, behind[RuleDrift])
		if f.Line.Real && f.Toward && int64(f.Steps) <= set.Horizon {
			last := len(points) - 1
			flags = append(flags, flag{spc.Flag{Index: last, Start: f.Start, Rule: RuleDrift}, f.Text(p)})
		}
	}
	var raised []Signal
	for _, f := range flags {
		x := points[f.Index]
		if f.Index < first || covered[f.Rule+x.Key] || f.Start < behind[f.Rule] && f.Rule != RuleSpec && f.Rule != spc.RuleBeyond {
			continue
		}
		if (f.Rule == spc.RuleTwo || f.Rule == spc.RuleFour) && has(x.Rules, spc.RuleBeyond) {
			continue // the alarm of this point says more
		}
		if g, ok := open[f.Rule]; ok {
			if has(g.Keys, x.Key) {
				continue
			}
			g.Keys = append(append([]string{}, g.Keys...), x.Key)
			g.LastAt = x.At
			if err := s.signals.Update(tx, &g); err != nil {
				return nil, err
			}
			open[f.Rule] = g
			continue
		}
		g := Signal{ParameterID: p.ID, Rule: f.Rule, State: SignalOpen, Detail: f.Detail, Lot: x.Lot, At: x.At, LastAt: x.At, Value: x.Value, Keys: []string{x.Key}}
		if err := s.signals.Insert(tx, &g); err != nil {
			return nil, err
		}
		if err := s.log.Add(tx, "program", "raised", "signal", g.ID, p.Code+": "+g.RuleText()); err != nil {
			return nil, err
		}
		open[f.Rule] = g
		raised = append(raised, g)
	}
	return raised, nil
}

// Exclude takes a reading out of all charts and calculations. It stays
// visible in the lists. Restore brings it back.
func (s *Service) Exclude(actor string, id int64, exclude bool, reason string) (Reading, error) {
	var r Reading
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if r, err = s.readings.Get(tx, id); err != nil {
			return err
		}
		if r.Excluded == exclude {
			return fault.Invalid("", "The reading has this state already.")
		}
		r.Excluded, r.Reason, r.ExcludedBy = exclude, reason, actor
		action := "excluded"
		if !exclude {
			action, r.Reason, r.ExcludedBy = "restored", "", ""
		}
		if err := s.readings.Update(tx, &r); err != nil {
			return err
		}
		p, err := s.parameters.Get(tx, r.ParameterID)
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "reading", id, fmt.Sprintf("%s, batch %s, %s: %s", p.Code, r.Lot, Number(r.Value), reason))
	})
	return r, err
}

// Preview is what control limits would look like.
type Preview struct {
	Base   spc.Base
	Upper  float64
	Lower  float64
	Breaks []string // rules that the base itself breaks
	From   time.Time
	To     time.Time
	Enough bool
}

// base collects the points of a period, both days included.
func (s *Service) base(tx *store.Tx, p Parameter, from, to time.Time) Preview {
	v := Preview{From: from, To: to}
	end := to.AddDate(0, 0, 1)
	var values []float64
	for _, x := range makePoints(p, s.of(tx, p.ID)) {
		if !x.At.Before(from) && x.At.Before(end) {
			values = append(values, x.Value)
		}
	}
	v.Base = spc.NewBase(values)
	v.Upper, v.Lower = v.Base.Mean+3*v.Base.Sigma, v.Base.Mean-3*v.Base.Sigma
	v.Enough = int64(len(values)) >= s.rules(tx).Minimum && v.Base.Sigma > 0
	if v.Base.Sigma > 0 {
		z := make([]float64, 0, len(values))
		for _, x := range values {
			z = append(z, (x-v.Base.Mean)/v.Base.Sigma)
		}
		seen := map[string]int{}
		for _, f := range spc.Check(z) {
			if p.uses(f.Rule) {
				seen[f.Rule]++
			}
		}
		for _, r := range Rules {
			if seen[r] > 0 {
				v.Breaks = append(v.Breaks, fmt.Sprintf("%s (%d)", RuleLabel(r), seen[r]))
			}
		}
	}
	return v
}

// Preview calculates control limits from a period without saving them.
func (s *Service) Preview(id int64, from, to time.Time) (Preview, error) {
	var v Preview
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.parameters.Get(tx, id)
		if err != nil {
			return err
		}
		v = s.base(tx, p, from, to)
		return nil
	})
	return v, err
}

// SetLimits saves control limits, calculated from the period BaseFrom to
// BaseTo, or entered as Center and Sigma when no period is given.
func (s *Service) SetLimits(actor string, l Limits) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.parameters.Get(tx, l.ParameterID)
		if err != nil {
			return err
		}
		if !l.BaseFrom.IsZero() {
			if l.BaseTo.Before(l.BaseFrom) {
				return fault.Invalid("base_to", "The end is before the start.")
			}
			v := s.base(tx, p, l.BaseFrom, l.BaseTo)
			set := s.rules(tx)
			if int64(v.Base.N) < set.Minimum {
				return fault.Invalid("base_from", "This period has %d points. At least %d are needed, see Settings.", v.Base.N, set.Minimum)
			}
			l.Center, l.Sigma, l.Points = v.Base.Mean, v.Base.Sigma, v.Base.N
		}
		if l.Sigma <= 0 {
			return fault.Invalid("sigma", "The values do not differ, so there is no spread to calculate with. Check the resolution of the instrument.")
		}
		for _, x := range s.stages(tx, p.ID) {
			if x.From.Equal(l.From) {
				return fault.Invalid("from", "Control limits from this day on exist already. Withdraw them first.")
			}
		}
		l.By = actor
		if err := s.limits.Insert(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "set control limits", "parameter", p.ID, fmt.Sprintf("%s to %s, center %s, from %s: %s", Number(l.Lower()), Number(l.Upper()), Number(l.Center), l.From.Local().Format("2 Jan 2006"), l.Reason))
	})
}

// WithdrawLimits takes control limits out of use. They stay in the list.
func (s *Service) WithdrawLimits(actor string, id int64, reason string) (int64, error) {
	var l Limits
	err := s.db.Update(func(tx *store.Tx) error {
		var err error
		if l, err = s.limits.Get(tx, id); err != nil {
			return err
		}
		if l.Withdrawn != "" {
			return fault.Invalid("", "These control limits are already withdrawn.")
		}
		l.Withdrawn = reason
		if err := s.limits.Update(tx, &l); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "withdrew control limits", "parameter", l.ParameterID, reason)
	})
	return l.ParameterID, err
}

// AddEvent records a change at a process.
func (s *Service) AddEvent(actor string, parameter int64, at time.Time, text string) error {
	if at.After(time.Now().Add(5 * time.Minute)) {
		return fault.Invalid("event_at", "The time is in the future.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.parameters.Get(tx, parameter)
		if err != nil {
			return err
		}
		e := Event{Process: p.Process, At: at.UTC(), Text: text, By: actor}
		if err := s.events.Insert(tx, &e); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "recorded a change", "event", e.ID, p.Process+": "+text)
	})
}

// RemoveEvent deletes a change that was entered by mistake.
func (s *Service) RemoveEvent(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		e, err := s.events.Get(tx, id)
		if err != nil {
			return err
		}
		if err := s.events.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed a change", "event", id, e.Process+": "+e.Text)
	})
}

func (s *Service) changeSignal(actor, action string, id int64, fn func(g *Signal) (string, error)) error {
	return s.db.Update(func(tx *store.Tx) error {
		g, err := s.signals.Get(tx, id)
		if err != nil {
			return err
		}
		detail, err := fn(&g)
		if err != nil {
			return err
		}
		if err := s.signals.Update(tx, &g); err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "signal", id, detail)
	})
}

// Take shows the others who looks at a signal.
func (s *Service) Take(actor string, id int64) error {
	return s.changeSignal(actor, "took", id, func(g *Signal) (string, error) {
		if !g.Open() || g.TakenBy == actor {
			return "", fault.Invalid("", "%s is closed or already yours.", g.Number())
		}
		before := g.TakenBy
		g.State, g.TakenBy = SignalTaken, actor
		if before != "" {
			return "from " + before, nil
		}
		return "", nil
	})
}

// AddNote adds a remark to an open signal.
func (s *Service) AddNote(actor string, id int64, text string) error {
	return s.changeSignal(actor, "noted", id, func(g *Signal) (string, error) {
		if !g.Open() {
			return "", fault.Invalid("", "%s is closed.", g.Number())
		}
		g.Notes = append(append([]Note{}, g.Notes...), Note{time.Now().UTC(), actor, text})
		return text, nil
	})
}

// CloseSignal records what was found. An alarm needs process engineering.
func (s *Service) CloseSignal(actor string, engineer bool, id int64, result, cause, action string) error {
	return s.changeSignal(actor, "closed", id, func(g *Signal) (string, error) {
		if !g.Open() {
			return "", fault.Invalid("", "%s is already closed.", g.Number())
		}
		if g.Alarm() && !engineer {
			return "", fault.Denied("A value outside a limit must be closed by process engineering.")
		}
		if strings.HasSuffix(result, "corrected") && action == "" {
			return "", fault.Invalid("action", "Say what was corrected.")
		}
		g.State, g.Result, g.Cause, g.Action, g.ClosedBy, g.ClosedAt = SignalClosed, result, cause, action, actor, time.Now().UTC()
		return result + ": " + cause, nil
	})
}

// ReopenSignal takes a closure back.
func (s *Service) ReopenSignal(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		g, err := s.signals.Get(tx, id)
		if err != nil {
			return err
		}
		if g.Open() {
			return fault.Invalid("", "%s is open.", g.Number())
		}
		if x, dup := s.signals.First(tx, func(x Signal) bool { return x.ParameterID == g.ParameterID && x.Rule == g.Rule && x.Open() }); dup {
			return fault.Invalid("", "%s of the same rule is open. Work with that one.", x.Number())
		}
		g.State, g.TakenBy, g.Result, g.Cause, g.Action, g.ClosedBy, g.ClosedAt = SignalOpen, "", "", "", "", "", time.Time{}
		g.Notes = append(append([]Note{}, g.Notes...), Note{time.Now().UTC(), actor, "Reopened: " + reason})
		if err := s.signals.Update(tx, &g); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "reopened", "signal", id, reason)
	})
}
