package handlers

import (
	"fmt"
	"html/template"
	"strconv"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/chart"
	"zenvosoft.com/process-parameter-trending-app/internal/domain"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/audit"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/web"
)

// row is a parameter in a list, with a small line of its latest points.
type row struct {
	domain.View
	Spark template.HTML
}

func specOf(p domain.Parameter) (low, high *float64) {
	if p.HasLow {
		low = &p.Low
	}
	if p.HasHigh {
		high = &p.High
	}
	return low, high
}

func newRow(v domain.View) row {
	points := v.Points
	if len(points) > 30 {
		points = points[len(points)-30:]
	}
	values := make([]float64, 0, len(points))
	for _, p := range points {
		values = append(values, p.Value)
	}
	low, high := specOf(v.Parameter)
	return row{v, chart.Spark(values, low, high, v.Last().Outside)}
}

// draw makes the control chart of the latest points with the trend line.
func draw(v domain.View, events []domain.Event, show int) template.HTML {
	start := max(0, len(v.Points)-show)
	c := chart.Control{Unit: v.Parameter.Unit, Format: v.Parameter.Num}
	c.Low, c.High = specOf(v.Parameter)
	for _, p := range v.Points[start:] {
		c.Points = append(c.Points, chart.Point{Value: p.Value, Label: p.Lot, Title: p.Text(v.Parameter.Unit), Link: lotPath(p.Lot), At: p.At, Bad: p.Outside, Marked: len(p.Rules) > 0,
			HasLimits: p.Limits.ID != 0, Center: p.Limits.Center, Lower: p.Limits.Lower(), Upper: p.Limits.Upper()})
	}
	for _, e := range events {
		c.Marks = append(c.Marks, chart.Mark{At: e.At, Text: e.Text})
	}
	if f := v.Forecast; f.Line.Real {
		if f.Toward && !f.Reached {
			c.Ahead = min(f.Steps, int(v.Settings.Horizon))
		}
		for i := max(0, start-f.Start); i < f.Line.N+c.Ahead; i++ {
			c.Trend = append(c.Trend, f.Line.At(i))
		}
	}
	return c.Draw()
}

func (h *handler) parameterList(c *web.Ctx) error {
	q, process, status := c.Query("q"), c.Query("process"), c.Query("status")
	list, err := h.svc.Views(q, process, status, c.Query("all") != "yes")
	if err != nil {
		return err
	}
	processes, err := h.svc.Processes()
	if err != nil {
		return err
	}
	var states []web.Option
	for _, s := range []string{domain.StatusOutside, domain.StatusAlarm, domain.StatusDrift, domain.StatusWarning, domain.StatusSilent, domain.StatusNew, domain.StatusGood} {
		states = append(states, web.Option{Value: s, Label: domain.StatusLabel(s)})
	}
	items, pager := web.Paginate(c, list, 30)
	rows := make([]row, 0, len(items))
	for _, v := range items {
		rows = append(rows, newRow(v))
	}
	return c.Render("parameters", "Parameters", struct {
		Q, Process, Status string
		All                bool
		Processes          []string
		States             []web.Option
		Rows               []row
		Pager              web.Pager
	}{q, process, status, c.Query("all") == "yes", processes, states, rows, pager})
}

type parameterForm struct {
	F         *web.Form
	ID        int64
	Modes     []web.Option
	Processes []string
}

var modes = []web.Option{{Value: domain.ModeBatch, Label: "Mean of each batch"}, {Value: domain.ModeEach, Label: "Every reading is a point"}}

func (h *handler) parameterForm(c *web.Ctx, f *web.Form, id int64) error {
	processes, err := h.svc.Processes()
	if err != nil {
		return err
	}
	d := parameterForm{f, id, modes, processes}
	title := "Add parameter"
	if id != 0 {
		title = "Edit parameter"
	}
	if !f.OK() {
		return c.RenderInvalid("parameter_form", title, d)
	}
	return c.Render("parameter_form", title, d)
}

func (h *handler) parameterNew(c *web.Ctx) error {
	return h.parameterForm(c, web.NewForm(map[string]string{"mode": domain.ModeBatch, "run": "on", "trend": "on", "two": "on", "drift": "on"}), 0)
}

func (h *handler) parameterEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := h.svc.Parameter(id)
	if err != nil {
		return err
	}
	values := map[string]string{"code": p.Code, "name": p.Name, "process": p.Process, "unit": p.Unit, "mode": p.Mode, "every": web.IDString(p.Every), "advice": p.Advice, "run": web.Checked(p.Run), "trend": web.Checked(p.Trend),
		"two": web.Checked(p.Two), "four": web.Checked(p.Four), "drift": web.Checked(p.Drift), "active": web.Checked(p.Active)}
	if p.HasLow {
		values["low"] = web.FormatFloat(p.Low)
	}
	if p.HasHigh {
		values["high"] = web.FormatFloat(p.High)
	}
	return h.parameterForm(c, web.NewForm(values), id)
}

func (h *handler) parameterSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	p := domain.Parameter{Code: f.Text("code", "Code", 30, true), Name: f.Text("name", "Name", 100, true), Process: f.Text("process", "Process", 60, true), Unit: f.Text("unit", "Unit", 20, false),
		HasLow: f.Get("low") != "", Low: f.Float("low", "Lower limit", -1e12, 1e12, false), HasHigh: f.Get("high") != "", High: f.Float("high", "Upper limit", -1e12, 1e12, false),
		Mode: f.Choice("mode", "Points", modes, true), Every: f.Int("every", "Hours", 0, 8760, false), Advice: f.Text("advice", "Check first", 1000, false),
		Run: f.Bool("run"), Trend: f.Bool("trend"), Two: f.Bool("two"), Four: f.Bool("four"), Drift: f.Bool("drift"), Active: f.Bool("active")}
	p.ID = id
	if f.OK() {
		saved, err := h.svc.SaveParameter(c.Actor(), p)
		if err == nil {
			return c.Redirect(parameterPath(saved), "ok", "Parameter saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.parameterForm(c, f, id)
}

func (h *handler) parameterShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d, err := h.svc.Show(id)
	if err != nil {
		return err
	}
	show, err := strconv.Atoi(c.Query("points"))
	if err != nil || show < 10 || show > 500 {
		show = 50
	}
	return c.Render("parameter", d.Parameter.Label(), struct {
		domain.Detail
		F     *web.Form
		Chart template.HTML
		Show  int
		Shows []int
	}{d, web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now()), "event_at": web.FormatDateTime(time.Now())}), draw(d.View, d.Events, show), show, []int{25, 50, 100, 250, 500}})
}

func (h *handler) readingAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Value{ParameterID: id, Lot: f.Text("lot", "Batch", 60, true), At: f.DateTime("at", "Time", true), Value: f.Float("value", "Value", -1e12, 1e12, true)}
	if !f.OK() {
		return formFault(f)
	}
	res, err := h.svc.Add(c.Actor(), "form", false, []domain.Value{v})
	if err != nil {
		return err
	}
	return c.Redirect(parameterPath(id), "ok", res.Text())
}

func (h *handler) eventAdd(c *web.Ctx) error {
	return act(c, parameterPath, "Change recorded. It is shown on the charts of this process.", func(id int64, f *web.Form) (int64, error) {
		at, text := f.DateTime("event_at", "Time", true), f.Text("event_text", "What changed", 200, true)
		if !f.OK() {
			return id, formFault(f)
		}
		return id, h.svc.AddEvent(c.Actor(), id, at, text)
	})
}

func (h *handler) eventDelete(c *web.Ctx) error {
	return act(c, parameterPath, "Change removed.", func(id int64, _ *web.Form) (int64, error) {
		event, err := strconv.ParseInt(c.R.PathValue("line"), 10, 64)
		if err != nil {
			return id, err
		}
		return id, h.svc.RemoveEvent(c.Actor(), event)
	})
}

// limitsPage shows what the limits would be before they are saved.
func (h *handler) limitsPage(c *web.Ctx, id int64, f *web.Form) error {
	d, err := h.svc.Show(id)
	if err != nil {
		return err
	}
	if f.Get("base_from") == "" && len(d.Points) > 0 {
		first := d.Points[0]
		if d.Limits.ID != 0 { // propose the latest points when limits exist
			first = d.Points[max(0, len(d.Points)-int(d.Settings.Minimum)-5)]
		}
		f.Values.Set("base_from", web.FormatDate(first.At))
		f.Values.Set("base_to", web.FormatDate(d.Last().At))
	}
	page := struct {
		domain.Detail
		F        *web.Form
		Preview  domain.Preview
		Previews bool
	}{Detail: d, F: f}
	check := web.NewForm(map[string]string{"base_from": f.Get("base_from"), "base_to": f.Get("base_to")})
	from, to := check.Date("base_from", "From", true), check.Date("base_to", "To", true)
	if check.OK() && !to.Before(from) {
		page.Previews = true
		if page.Preview, err = h.svc.Preview(id, from, to); err != nil {
			return err
		}
	}
	if f.Get("from") == "" {
		f.Values.Set("from", f.Get("base_from"))
	}
	if !f.OK() {
		return c.RenderInvalid("limits", "Control limits", page)
	}
	return c.Render("limits", "Control limits", page)
}

func (h *handler) limitsForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	return h.limitsPage(c, id, web.NewForm(map[string]string{"base_from": c.Query("base_from"), "base_to": c.Query("base_to")}))
}

func (h *handler) limitsSave(c *web.Ctx) error {
	return h.saveLimits(c, func(f *web.Form, l *domain.Limits) {
		l.BaseFrom, l.BaseTo = f.Date("base_from", "From", true), f.Date("base_to", "To", true)
	})
}

func (h *handler) limitsEnter(c *web.Ctx) error {
	return h.saveLimits(c, func(f *web.Form, l *domain.Limits) {
		l.Center, l.Sigma = f.Float("center", "Center", -1e12, 1e12, true), f.Float("sigma", "Sigma", 0, 1e12, true)
	})
}

func (h *handler) saveLimits(c *web.Ctx, read func(*web.Form, *domain.Limits)) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	l := domain.Limits{ParameterID: id, From: f.Date("from", "Valid from", true), Reason: f.Text("reason", "Reason", 300, true)}
	read(f, &l)
	if f.OK() {
		err := h.svc.SetLimits(c.Actor(), l)
		if err == nil {
			return c.Redirect(parameterPath(id), "ok", "Control limits set.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.limitsPage(c, id, f)
}

func (h *handler) limitsWithdraw(c *web.Ctx) error {
	return act(c, parameterPath, "Control limits withdrawn.", func(id int64, f *web.Form) (int64, error) {
		reason := f.Text("reason", "Reason", 300, true)
		if !f.OK() {
			return id, formFault(f)
		}
		return h.svc.WithdrawLimits(c.Actor(), id, reason)
	})
}

func (h *handler) signalList(c *web.Ctx) error {
	state := c.Query("state")
	if state == "" {
		state = "todo"
	}
	if state == "all" {
		state = ""
	}
	list, err := h.svc.Signals(state, queryID(c, "parameter"))
	if err != nil {
		return err
	}
	options, err := h.parameterOptions(false)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 30)
	return c.Render("signals", "Signals", struct {
		State, Parameter string
		Parameters       []web.Option
		Rows             []domain.SignalRow
		Pager            web.Pager
	}{c.Query("state"), c.Query("parameter"), options, items, pager})
}

func (h *handler) signalCSV(c *web.Ctx) error {
	list, err := h.svc.Signals("", 0)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		g := r.Signal
		rows = append(rows, []string{g.Number(), r.Parameter.Code, r.Parameter.Name, g.RuleText(), map[bool]string{true: "alarm", false: "warning"}[g.Alarm()], g.State, g.Lot, web.FormatDateTime(g.At), g.Detail, fmt.Sprint(len(g.Keys)), g.TakenBy, g.Result, g.Cause, g.Action, g.ClosedBy, web.FormatDateTime(g.ClosedAt)})
	}
	return c.CSV("signals.csv", []string{"Number", "Code", "Parameter", "Rule", "Kind", "State", "First batch", "First point", "Detail", "Points", "Taken by", "Result", "Cause", "Action", "Closed by", "Closed at"}, rows)
}

func (h *handler) signalShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	g, v, events, history, err := h.svc.Signal(id)
	if err != nil {
		return err
	}
	return c.Render("signal", g.Number()+" "+g.RuleText(), struct {
		Signal  domain.Signal
		View    domain.View
		Chart   template.HTML
		Results []string
		Me      string
		History []audit.Entry
	}{g, v, draw(v, events, 50), domain.Results, c.Actor(), history})
}

func (h *handler) signalTake(c *web.Ctx) error {
	return act(c, signalPath, "It is yours now.", func(id int64, _ *web.Form) (int64, error) {
		return id, h.svc.Take(c.Actor(), id)
	})
}

func (h *handler) signalNote(c *web.Ctx) error {
	return act(c, signalPath, "Note saved.", func(id int64, f *web.Form) (int64, error) {
		text := f.Text("text", "Note", 1000, true)
		if !f.OK() {
			return id, formFault(f)
		}
		return id, h.svc.AddNote(c.Actor(), id, text)
	})
}

func (h *handler) signalClose(c *web.Ctx) error {
	return act(c, signalPath, "Closed. The rule starts to count again.", func(id int64, f *web.Form) (int64, error) {
		result, cause, action := f.Choice("result", "Result", plain(domain.Results), true), f.Text("cause", "Cause", 1000, true), f.Text("action", "Action", 1000, false)
		if !f.OK() {
			return id, formFault(f)
		}
		return id, h.svc.CloseSignal(c.Actor(), c.User.Can("supervisor"), id, result, cause, action)
	})
}

func (h *handler) signalReopen(c *web.Ctx) error {
	return act(c, signalPath, "Reopened.", func(id int64, f *web.Form) (int64, error) {
		reason := f.Text("reason", "Reason", 500, true)
		if !f.OK() {
			return id, formFault(f)
		}
		return id, h.svc.ReopenSignal(c.Actor(), id, reason)
	})
}
