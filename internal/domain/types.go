// Package domain holds parameters, readings, control limits and signals, with
// the rules that find drift. It knows nothing about HTTP.
package domain

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/platform/store"
	"zenvosoft.com/process-parameter-trending-app/internal/spc"
)

// Settings are common to all parameters. There is one record.
type Settings struct {
	store.Meta
	Company string  `json:"company"`
	Window  int64   `json:"window"`  // points for the trend line
	Horizon int64   `json:"horizon"` // warn when a limit is that many points away
	Minimum int64   `json:"minimum"` // points needed to calculate control limits
	Goal    float64 `json:"goal"`    // for Cpk
}

func defaults() Settings { return Settings{Window: 20, Horizon: 10, Minimum: 20, Goal: 1.33} }

// Ways to make points out of readings.
const (
	ModeEach  = "each"  // every reading is a point
	ModeBatch = "batch" // the mean of the readings of a batch is a point
)

// Parameter is something that is measured in every batch.
type Parameter struct {
	store.Meta
	Code    string  `json:"code"`
	Name    string  `json:"name"`
	Process string  `json:"process"`
	Unit    string  `json:"unit"`
	HasLow  bool    `json:"has_low"`
	Low     float64 `json:"low"` // specification
	HasHigh bool    `json:"has_high"`
	High    float64 `json:"high"`
	Mode    string  `json:"mode"`
	Every   int64   `json:"every"` // a reading is expected after that many hours, 0 = never late
	Run     bool    `json:"run"`   // which rules warn
	Trend   bool    `json:"trend"`
	Two     bool    `json:"two"`
	Four    bool    `json:"four"`
	Drift   bool    `json:"drift"`
	Advice  string  `json:"advice"` // what to check first
	Active  bool    `json:"active"`
}

// Label is the code and name together.
func (p Parameter) Label() string { return p.Code + " " + p.Name }

// Range describes the specification.
func (p Parameter) Range() string {
	switch {
	case p.HasLow && p.HasHigh:
		return Number(p.Low) + " to " + Number(p.High) + p.after()
	case p.HasLow:
		return "at least " + Number(p.Low) + p.after()
	case p.HasHigh:
		return "at most " + Number(p.High) + p.after()
	}
	return "no limits"
}

// after is the unit as it follows a number: nothing if there is no unit.
func (p Parameter) after() string {
	if p.Unit == "" {
		return ""
	}
	return " " + p.Unit
}

// Num prints a calculated value with five digits, enough for a trend and
// right for small numbers too.
func (p Parameter) Num(v float64) string {
	x, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 5, 64), 64)
	return Number(x)
}

// Exact prints a value as it was entered.
func (p Parameter) Exact(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// Outside reports whether a value violates the specification.
func (p Parameter) Outside(v float64) bool { return p.HasLow && v < p.Low || p.HasHigh && v > p.High }

func (p Parameter) limits() (low, high *float64) {
	if p.HasLow {
		low = &p.Low
	}
	if p.HasHigh {
		high = &p.High
	}
	return low, high
}

// Word is what one point on the chart stands for.
func (p Parameter) Word() string {
	if p.Mode == ModeBatch {
		return "batches"
	}
	return "readings"
}

func (p Parameter) uses(rule string) bool {
	switch rule {
	case spc.RuleRun:
		return p.Run
	case spc.RuleTrend:
		return p.Trend
	case spc.RuleTwo:
		return p.Two
	case spc.RuleFour:
		return p.Four
	case RuleDrift:
		return p.Drift
	}
	return true // outside the specification or 3 sigma is always shown
}

// Reading is one measured value.
type Reading struct {
	store.Meta
	ParameterID int64     `json:"parameter_id"`
	Lot         string    `json:"lot"`
	At          time.Time `json:"at"`
	Value       float64   `json:"value"`
	Source      string    `json:"source"` // form, import or api
	By          string    `json:"by"`
	Excluded    bool      `json:"excluded"`
	Reason      string    `json:"reason"`
	ExcludedBy  string    `json:"excluded_by"`
}

// Limits are the control limits from a day on. They come from the process
// itself and are not the specification.
type Limits struct {
	store.Meta
	ParameterID int64     `json:"parameter_id"`
	From        time.Time `json:"from"` // valid from
	Center      float64   `json:"center"`
	Sigma       float64   `json:"sigma"`
	Points      int       `json:"points"` // 0 = entered by hand
	BaseFrom    time.Time `json:"base_from"`
	BaseTo      time.Time `json:"base_to"`
	Reason      string    `json:"reason"`
	By          string    `json:"by"`
	Withdrawn   string    `json:"withdrawn"` // reason
}

// Upper and Lower are the limits at 3 sigma.
func (l Limits) Upper() float64 { return l.Center + 3*l.Sigma }

// Lower is the lower control limit.
func (l Limits) Lower() float64 { return l.Center - 3*l.Sigma }

// Event is a change at the process that explains what the chart shows.
type Event struct {
	store.Meta
	Process string    `json:"process"` // of all parameters with this process
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
	By      string    `json:"by"`
}

// Rules in addition to those of the package spc.
const (
	RuleSpec  = "spec"
	RuleDrift = "drift"
)

// Rules in the order of their weight.
var Rules = []string{RuleSpec, spc.RuleBeyond, RuleDrift, spc.RuleTrend, spc.RuleRun, spc.RuleTwo, spc.RuleFour}

// RuleLabel is the wording shown to people.
func RuleLabel(r string) string {
	switch r {
	case RuleSpec:
		return "Outside the specification"
	case spc.RuleBeyond:
		return "Outside the control limits"
	case RuleDrift:
		return "Drift towards a limit"
	case spc.RuleTrend:
		return "Six in a row rising or falling"
	case spc.RuleRun:
		return "Nine in a row on one side of the center"
	case spc.RuleTwo:
		return "Two of three beyond 2 sigma"
	case spc.RuleFour:
		return "Four of five beyond 1 sigma"
	}
	return r
}

// Signal states.
const (
	SignalOpen   = "open"
	SignalTaken  = "taken"
	SignalClosed = "closed"
)

// Results of a signal.
var Results = []string{"Real change, corrected", "Real change, accepted", "Wrong measurement or entry", "False alarm"}

// Note is a remark on a signal.
type Note struct {
	At   time.Time `json:"at"`
	By   string    `json:"by"`
	Text string    `json:"text"`
}

// Signal asks somebody to look at a parameter. Further points that break the
// same rule are added to it while it is open.
type Signal struct {
	store.Meta
	ParameterID int64     `json:"parameter_id"`
	Rule        string    `json:"rule"`
	State       string    `json:"state"`
	Detail      string    `json:"detail"`
	Lot         string    `json:"lot"` // of the first point
	At          time.Time `json:"at"`
	Value       float64   `json:"value"`
	Keys        []string  `json:"keys"` // points that belong to it
	LastAt      time.Time `json:"last_at"`
	TakenBy     string    `json:"taken_by"`
	Notes       []Note    `json:"notes"`
	Result      string    `json:"result"`
	Cause       string    `json:"cause"`
	Action      string    `json:"action"`
	ClosedBy    string    `json:"closed_by"`
	ClosedAt    time.Time `json:"closed_at"`
}

// Number is the number of the record.
func (s Signal) Number() string { return fmt.Sprintf("S%05d", s.ID) }

// RuleText is the readable rule.
func (s Signal) RuleText() string { return RuleLabel(s.Rule) }

// Alarm separates a value that is outside from a warning before that.
func (s Signal) Alarm() bool { return s.Rule == RuleSpec || s.Rule == spc.RuleBeyond }

// Open reports whether somebody must still act.
func (s Signal) Open() bool { return s.State != SignalClosed }

// Number prints a value without needless zeros.
func Number(v float64) string {
	if v == 0 {
		return "0"
	}
	digits := 6 - int(math.Floor(math.Log10(math.Abs(v)))) - 1
	if digits < 0 {
		digits = 0
	}
	if digits > 12 {
		digits = 12
	}
	s := strconv.FormatFloat(v, 'f', digits, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
