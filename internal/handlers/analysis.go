package handlers

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/chart"
	"zenvosoft.com/process-parameter-trending-app/internal/domain"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/auth"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/fault"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/store"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/web"
)

func (h *handler) compare(c *web.Ctx) error {
	options, err := h.parameterOptions(false)
	if err != nil {
		return err
	}
	d := struct {
		X, Y       string
		Parameters []web.Option
		C          domain.Comparison
		Chosen     bool
		R          string
		Chart      template.HTML
	}{X: c.Query("x"), Y: c.Query("y"), Parameters: options}
	if x, y := queryID(c, "x"), queryID(c, "y"); x != 0 && y != 0 && x != y {
		if d.C, err = h.svc.Compare(x, y); err != nil {
			return err
		}
		d.Chosen, d.R = true, fmt.Sprintf("%.2f", d.C.R)
		var dots []chart.Dot
		for _, p := range d.C.Pairs {
			dots = append(dots, chart.Dot{X: p.X, Y: p.Y, Title: fmt.Sprintf("%s: %s and %s", p.Lot, domain.Number(p.X), domain.Number(p.Y))})
		}
		d.Chart = chart.Scatter(dots, strings.TrimSpace(d.C.X.Name+" "+d.C.X.Unit), strings.TrimSpace(d.C.Y.Name+" "+d.C.Y.Unit), domain.Number)
	}
	return c.Render("compare", "Compare", d)
}

type reportRow struct {
	domain.ReportRow
	MeanText, SpreadText, CpkText, PpkText string
	Weak                                   bool // Cpk below the goal
}

// report reads the period; the last 90 days when none is given.
func (h *handler) report(c *web.Ctx) (*web.Form, []reportRow, domain.Settings, error) {
	set, err := h.svc.Settings()
	if err != nil {
		return nil, nil, set, err
	}
	f := web.NewForm(map[string]string{"from": c.Query("from"), "to": c.Query("to")})
	if f.Get("from") == "" && f.Get("to") == "" {
		now := time.Now()
		f = web.NewForm(map[string]string{"from": web.FormatDate(now.AddDate(0, 0, -89)), "to": web.FormatDate(now)})
	}
	from, to := f.Date("from", "From", true), f.Date("to", "To", true)
	if f.OK() && to.Before(from) {
		f.Fail("to", "The end is before the start.")
	}
	if !f.OK() {
		return f, nil, set, nil
	}
	list, err := h.svc.Report(from, to)
	out := make([]reportRow, 0, len(list))
	for _, r := range list {
		x := reportRow{ReportRow: r}
		if r.Points > 0 {
			x.MeanText = domain.Number(significant(r.Mean))
		}
		if r.Points > 1 {
			x.SpreadText = domain.Number(significant(r.Spread))
		}
		if r.Ability.Known {
			x.CpkText, x.PpkText, x.Weak = fmt.Sprintf("%.2f", r.Ability.Cpk), fmt.Sprintf("%.2f", r.Ability.Ppk), r.Ability.Cpk < set.Goal
		}
		out = append(out, x)
	}
	return f, out, set, err
}

// significant keeps five digits.
func significant(v float64) float64 {
	x, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 5, 64), 64)
	return x
}

func (h *handler) reports(c *web.Ctx) error {
	f, rows, set, err := h.report(c)
	if err != nil {
		return err
	}
	d := struct {
		F        *web.Form
		Rows     []reportRow
		Settings domain.Settings
		Export   string
	}{f, rows, set, "/reports.csv?" + url.Values{"from": {f.Get("from")}, "to": {f.Get("to")}}.Encode()}
	if !f.OK() {
		return c.RenderInvalid("reports", "Reports", d)
	}
	return c.Render("reports", "Reports", d)
}

func (h *handler) reportCSV(c *web.Ctx) error {
	f, list, _, err := h.report(c)
	if err != nil {
		return err
	}
	if !f.OK() {
		return formFault(f)
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		p, least, most := r.Parameter, "", ""
		if r.Points > 0 {
			least, most = domain.Number(r.Min), domain.Number(r.Max)
		}
		rows = append(rows, []string{p.Process, p.Code, p.Name, p.Unit, p.Range(), fmt.Sprint(r.Points), r.MeanText, r.SpreadText, least, most, fmt.Sprint(r.Outside), r.CpkText, r.PpkText, fmt.Sprint(r.Signals), fmt.Sprint(r.Alarms), fmt.Sprint(r.OpenNow), fmt.Sprint(r.Excluded)})
	}
	return c.CSV("report.csv", []string{"Process", "Code", "Parameter", "Unit", "Specification", "Points", "Mean", "Standard deviation", "Lowest", "Highest", "Outside", "Cpk", "Ppk", "Signals", "Alarms", "Open now", "Excluded readings"}, rows)
}

// API

func (h *handler) registerAPI(app *web.App) {
	app.API("POST /api/v1/readings", auth.Operator, h.apiAdd)
	app.API("GET /api/v1/parameters", auth.Viewer, h.apiParameters)
	app.API("GET /api/v1/parameters/{code}", auth.Viewer, h.apiParameter)
	app.API("GET /api/v1/parameters/{code}/points", auth.Viewer, h.apiPoints)
	app.API("GET /api/v1/signals", auth.Viewer, h.apiSignals)
	app.API("GET /api/v1/lots/{lot}", auth.Viewer, h.apiLot)
}

type apiSignal struct {
	Number    string `json:"number"`
	Parameter string `json:"parameter"`
	Rule      string `json:"rule"`
	Alarm     bool   `json:"alarm"`
	State     string `json:"state"`
	Lot       string `json:"lot"`
	At        string `json:"at"`
	Detail    string `json:"detail"`
}

func toSignal(g domain.Signal, code string) apiSignal {
	return apiSignal{g.Number(), code, g.Rule, g.Alarm(), g.State, g.Lot, g.At.Format(time.RFC3339), g.Detail}
}

// apiAdd takes readings from a controller, a historian export or a laboratory
// system, all or none. Sending the same readings again changes nothing.
func (h *handler) apiAdd(c *web.Ctx) error {
	var in struct {
		Quiet    bool `json:"quiet"`
		Readings []struct {
			Parameter string   `json:"parameter"`
			Lot       string   `json:"lot"`
			At        string   `json:"at"`
			Value     *float64 `json:"value"`
		} `json:"readings"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len(in.Readings) == 0 || len(in.Readings) > 10000 {
		return fault.Invalid("readings", "Send 1 to 10000 readings.")
	}
	codes, names := map[string]int64{}, map[int64]string{}
	list, err := h.svc.Parameters(false)
	if err != nil {
		return err
	}
	for _, p := range list {
		codes[strings.ToLower(p.Code)], names[p.ID] = p.ID, p.Code
	}
	var values []domain.Value
	for i, r := range in.Readings {
		id, known := codes[strings.ToLower(r.Parameter)]
		at, dated := time.Now(), true
		if r.At != "" {
			at, dated = domain.ParseTime(r.At)
		}
		lot := strings.TrimSpace(r.Lot)
		switch {
		case !known:
			return fault.Invalid("parameter", "Reading %d: parameter %q does not exist.", i+1, r.Parameter)
		case lot == "" || len([]rune(lot)) > 60:
			return fault.Invalid("lot", "Reading %d: the batch is missing or too long.", i+1)
		case !dated:
			return fault.Invalid("at", "Reading %d: write the time like 2026-12-31T14:05:00Z.", i+1)
		case r.Value == nil || math.Abs(*r.Value) > 1e12:
			return fault.Invalid("value", "Reading %d: the value is missing or too large.", i+1)
		}
		values = append(values, domain.Value{ParameterID: id, Lot: lot, At: at, Value: *r.Value})
	}
	res, err := h.svc.Add(c.Actor(), "api", in.Quiet, values)
	if err != nil {
		return err
	}
	out := struct {
		Added   int         `json:"added"`
		Skipped int         `json:"skipped"`
		Signals []apiSignal `json:"signals"`
	}{res.Added, res.Skipped, []apiSignal{}}
	for _, g := range res.Signals {
		out.Signals = append(out.Signals, toSignal(g, names[g.ParameterID]))
	}
	status := http.StatusOK
	if res.Added > 0 {
		status = http.StatusCreated
	}
	return c.JSON(status, out)
}

type apiParameter struct {
	Code     string   `json:"code"`
	Name     string   `json:"name"`
	Process  string   `json:"process"`
	Unit     string   `json:"unit"`
	Status   string   `json:"status"`
	Low      *float64 `json:"low"`
	High     *float64 `json:"high"`
	Points   int      `json:"points"`
	Last     *float64 `json:"last"`
	LastLot  string   `json:"last_lot"`
	Center   *float64 `json:"center"`
	LCL      *float64 `json:"lcl"`
	UCL      *float64 `json:"ucl"`
	Cpk      *float64 `json:"cpk"`
	Ppk      *float64 `json:"ppk"`
	Trend    string   `json:"trend"`
	Distance *int     `json:"points_to_limit"`
	Open     int      `json:"open_signals"`
}

func toParameter(v domain.View) apiParameter {
	p := v.Parameter
	out := apiParameter{Code: p.Code, Name: p.Name, Process: p.Process, Unit: p.Unit, Status: v.Status, Points: len(v.Points), Trend: v.ForecastText(), Open: len(v.Open)}
	out.Low, out.High = specOf(p)
	number := func(x float64) *float64 {
		x = significant(x)
		return &x
	}
	if len(v.Points) > 0 {
		last := v.Last()
		out.Last, out.LastLot = &last.Value, last.Lot
	}
	if v.Limits.ID != 0 {
		out.Center, out.LCL, out.UCL = number(v.Limits.Center), number(v.Limits.Lower()), number(v.Limits.Upper())
	}
	if v.Ability.Known {
		out.Cpk, out.Ppk = number(v.Ability.Cpk), number(v.Ability.Ppk)
	}
	if f := v.Forecast; f.Line.Real && f.Toward {
		out.Distance = &f.Steps
	}
	return out
}

func (h *handler) apiParameters(c *web.Ctx) error {
	list, err := h.svc.Views(c.Query("q"), c.Query("process"), c.Query("status"), true)
	if err != nil {
		return err
	}
	out := make([]apiParameter, 0, len(list))
	for _, v := range list {
		out = append(out, toParameter(v))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) byCode(c *web.Ctx) (domain.View, error) {
	list, err := h.svc.Parameters(false)
	if err != nil {
		return domain.View{}, err
	}
	for _, p := range list {
		if strings.EqualFold(p.Code, c.R.PathValue("code")) {
			d, err := h.svc.Show(p.ID)
			return d.View, err
		}
	}
	return domain.View{}, store.ErrNotFound
}

func (h *handler) apiParameter(c *web.Ctx) error {
	v, err := h.byCode(c)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, toParameter(v))
}

func (h *handler) apiPoints(c *web.Ctx) error {
	v, err := h.byCode(c)
	if err != nil {
		return err
	}
	type point struct {
		Lot     string   `json:"lot"`
		At      string   `json:"at"`
		Value   float64  `json:"value"`
		Count   int      `json:"readings"`
		Outside bool     `json:"outside"`
		Rules   []string `json:"rules"`
	}
	out := []point{}
	for _, p := range v.Points {
		out = append(out, point{p.Lot, p.At.Format(time.RFC3339), p.Value, p.N, p.Outside, append([]string{}, p.Rules...)})
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiSignals(c *web.Ctx) error {
	list, err := h.svc.Signals(c.Query("state"), 0)
	if err != nil {
		return err
	}
	out := []apiSignal{}
	for _, r := range list {
		out = append(out, toSignal(r.Signal, r.Parameter.Code))
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiLot(c *web.Ctx) error {
	lines, missing, signals, err := h.svc.Lot(c.R.PathValue("lot"))
	if err != nil {
		return err
	}
	type value struct {
		Parameter string   `json:"parameter"`
		Mean      float64  `json:"mean"`
		Min       float64  `json:"min"`
		Max       float64  `json:"max"`
		Outside   bool     `json:"outside"`
		Rules     []string `json:"rules"`
	}
	out := struct {
		Lot     string   `json:"lot"`
		Inside  bool     `json:"all_inside"`
		Values  []value  `json:"values"`
		Missing []string `json:"missing"`
		Open    int      `json:"open_signals"`
	}{Lot: c.R.PathValue("lot"), Inside: true, Values: []value{}, Missing: []string{}}
	for _, l := range lines {
		if l.Point.N == 0 { // all readings are excluded
			out.Missing = append(out.Missing, l.Parameter.Code)
			continue
		}
		out.Inside = out.Inside && !l.Point.Outside
		out.Values = append(out.Values, value{l.Parameter.Code, l.Point.Value, l.Point.Min, l.Point.Max, l.Point.Outside, append([]string{}, l.Point.Rules...)})
	}
	for _, p := range missing {
		out.Missing = append(out.Missing, p.Code)
	}
	for _, g := range signals {
		if g.Open() {
			out.Open++
		}
	}
	return c.JSON(http.StatusOK, out)
}
