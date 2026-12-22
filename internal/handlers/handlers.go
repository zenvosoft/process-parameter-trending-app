// Package handlers connects HTTP routes to the trending rules.
package handlers

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/process-parameter-trending-app/internal/domain"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/auth"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/fault"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.board)
	app.Page("GET /enter", auth.Operator, h.enterForm)
	app.Page("POST /enter", auth.Operator, h.enter)
	app.Page("GET /parameters", auth.Viewer, h.parameterList)
	app.Page("GET /parameters/new", auth.Supervisor, h.parameterNew)
	app.Page("POST /parameters/new", auth.Supervisor, h.parameterSave)
	app.Page("GET /parameters/{id}", auth.Viewer, h.parameterShow)
	app.Page("GET /parameters/{id}/edit", auth.Supervisor, h.parameterEdit)
	app.Page("POST /parameters/{id}/edit", auth.Supervisor, h.parameterSave)
	app.Page("POST /parameters/{id}/reading", auth.Operator, h.readingAdd)
	app.Page("POST /parameters/{id}/event", auth.Operator, h.eventAdd)
	app.Page("POST /parameters/{id}/event/{line}/delete", auth.Supervisor, h.eventDelete)
	app.Page("GET /parameters/{id}/limits", auth.Supervisor, h.limitsForm)
	app.Page("POST /parameters/{id}/limits", auth.Supervisor, h.limitsSave)
	app.Page("POST /parameters/{id}/limits/enter", auth.Supervisor, h.limitsEnter)
	app.Page("POST /limits/{id}/withdraw", auth.Supervisor, h.limitsWithdraw)

	app.Page("GET /signals", auth.Viewer, h.signalList)
	app.Page("GET /signals.csv", auth.Viewer, h.signalCSV)
	app.Page("GET /signals/{id}", auth.Viewer, h.signalShow)
	app.Page("POST /signals/{id}/take", auth.Operator, h.signalTake)
	app.Page("POST /signals/{id}/note", auth.Operator, h.signalNote)
	app.Page("POST /signals/{id}/close", auth.Operator, h.signalClose)
	app.Page("POST /signals/{id}/reopen", auth.Supervisor, h.signalReopen)

	app.Page("GET /readings", auth.Viewer, h.readingList)
	app.Page("GET /readings.csv", auth.Viewer, h.readingCSV)
	app.Page("POST /readings/{id}/exclude", auth.Supervisor, h.exclude(true))
	app.Page("POST /readings/{id}/restore", auth.Supervisor, h.exclude(false))
	app.Page("GET /lots", auth.Viewer, h.lotList)
	app.Page("GET /lots/view", auth.Viewer, h.lotShow)
	app.Page("GET /compare", auth.Viewer, h.compare)
	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /reports.csv", auth.Viewer, h.reportCSV)
	app.Page("GET /import", auth.Supervisor, h.importForm)
	app.Page("POST /import", auth.Supervisor, h.importRun)
	app.Page("GET /settings", auth.Supervisor, h.settingsForm)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func parameterPath(id int64) string { return fmt.Sprintf("/parameters/%d", id) }
func signalPath(id int64) string    { return fmt.Sprintf("/signals/%d", id) }
func lotPath(lot string) string     { return "/lots/view?" + url.Values{"lot": {lot}}.Encode() }

// pathID reads the ID of an edit page and gives 0 on a page for a new record.
func pathID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

func plain(values []string) []web.Option {
	out := make([]web.Option, 0, len(values))
	for _, v := range values {
		out = append(out, web.Option{Value: v, Label: v})
	}
	return out
}

// act is the frame of a small form: read the ID, run do, show a page.
func act(c *web.Ctx, back func(int64) string, message string, do func(id int64, f *web.Form) (int64, error)) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	target, err := do(id, c.Form())
	if err != nil {
		return err
	}
	return c.Redirect(back(target), "ok", message)
}

func queryID(c *web.Ctx, name string) int64 {
	id, _ := strconv.ParseInt(c.Query(name), 10, 64)
	return id
}

func (h *handler) parameterOptions(activeOnly bool) ([]web.Option, error) {
	list, err := h.svc.Parameters(activeOnly)
	var out []web.Option
	for _, p := range list {
		out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Process + ": " + p.Label()})
	}
	return out, err
}

func (h *handler) board(c *web.Ctx) error {
	list, err := h.svc.Views("", "", "", true)
	if err != nil {
		return err
	}
	signals, err := h.svc.Signals("todo", 0)
	if err != nil {
		return err
	}
	d := struct {
		Views                                      []row
		Signals                                    []domain.SignalRow
		Total, Outside, Drift, Late, Alarms, Fresh int
	}{Total: len(list), Signals: signals}
	for _, v := range list {
		switch v.Status {
		case domain.StatusOutside:
			d.Outside++
		case domain.StatusNew:
			d.Fresh++
		}
		if v.Drifting() && v.Parameter.Drift {
			d.Drift++
		}
		if !v.LateSince.IsZero() {
			d.Late++
		}
		if v.Status != domain.StatusGood && len(d.Views) < 30 {
			d.Views = append(d.Views, newRow(v))
		}
	}
	for _, s := range signals {
		if s.Signal.Alarm() {
			d.Alarms++
		}
	}
	if len(d.Signals) > 10 {
		d.Signals = d.Signals[:10]
	}
	return c.Render("board", "Overview", d)
}

// enterData is the sheet on which all values of a batch are entered at once.
type enterData struct {
	F          *web.Form
	Process    string
	Processes  []string
	Parameters []domain.Parameter
}

func (h *handler) sheet(c *web.Ctx, f *web.Form, process string) (enterData, error) {
	d := enterData{F: f, Process: process}
	list, err := h.svc.Parameters(true)
	for _, p := range list {
		if len(d.Processes) == 0 || d.Processes[len(d.Processes)-1] != p.Process {
			d.Processes = append(d.Processes, p.Process)
		}
	}
	if d.Process == "" && len(d.Processes) > 0 {
		d.Process = d.Processes[0]
	}
	for _, p := range list {
		if p.Process == d.Process {
			d.Parameters = append(d.Parameters, p)
		}
	}
	return d, err
}

func (h *handler) enterForm(c *web.Ctx) error {
	d, err := h.sheet(c, web.NewForm(map[string]string{"at": web.FormatDateTime(time.Now()), "lot": c.Query("lot")}), c.Query("process"))
	if err != nil {
		return err
	}
	return c.Render("enter", "Enter values", d)
}

func (h *handler) enter(c *web.Ctx) error {
	f := c.Form()
	d, err := h.sheet(c, f, f.Get("process"))
	if err != nil {
		return err
	}
	lot, at := f.Text("lot", "Batch", 60, true), f.DateTime("at", "Time", true)
	var values []domain.Value
	for _, p := range d.Parameters {
		name := fmt.Sprintf("v%d", p.ID)
		if f.Get(name) == "" {
			continue
		}
		values = append(values, domain.Value{ParameterID: p.ID, Lot: lot, At: at, Value: f.Float(name, p.Name, -1e12, 1e12, true)})
	}
	if len(values) == 0 && f.OK() {
		f.Fail("", "Enter at least one value.")
	}
	if f.OK() {
		res, err := h.svc.Add(c.Actor(), "form", false, values)
		if err == nil {
			return c.Redirect(lotPath(lot), "ok", res.Text())
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("enter", "Enter values", d)
}

func (h *handler) lotList(c *web.Ctx) error {
	list, err := h.svc.Lots(c.Query("q"))
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 40)
	return c.Render("lots", "Batches", struct {
		Q     string
		Rows  []domain.LotRow
		Pager web.Pager
	}{c.Query("q"), items, pager})
}

func (h *handler) lotShow(c *web.Ctx) error {
	lines, missing, signals, err := h.svc.Lot(c.Query("lot"))
	if err != nil {
		return err
	}
	return c.Render("lot", "Batch "+lines[0].Point.Lot, struct {
		Lot     string
		Lines   []domain.LotLine
		Missing []domain.Parameter
		Signals []domain.Signal
	}{c.Query("lot"), lines, missing, signals})
}

func (h *handler) readingList(c *web.Ctx) error {
	list, err := h.svc.Readings(c.Query("q"), queryID(c, "parameter"), c.Query("only"))
	if err != nil {
		return err
	}
	options, err := h.parameterOptions(false)
	if err != nil {
		return err
	}
	items, pager := web.Paginate(c, list, 50)
	return c.Render("readings", "Readings", struct {
		Q, Parameter, Only string
		Parameters         []web.Option
		Rows               []domain.ReadingRow
		Pager              web.Pager
		Export             string
	}{c.Query("q"), c.Query("parameter"), c.Query("only"), options, items, pager,
		"/readings.csv?" + url.Values{"q": {c.Query("q")}, "parameter": {c.Query("parameter")}, "only": {c.Query("only")}}.Encode()})
}

// readingCSV uses the column names of the import, so that a file can move to
// another installation.
func (h *handler) readingCSV(c *web.Ctx) error {
	list, err := h.svc.Readings(c.Query("q"), queryID(c, "parameter"), c.Query("only"))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(list))
	for _, r := range list {
		x := r.Reading
		rows = append(rows, []string{r.Parameter.Code, x.Lot, x.At.Format(time.RFC3339), web.FormatFloat(x.Value), r.Parameter.Unit, r.Parameter.Name, map[bool]string{true: "outside", false: ""}[r.Outside()], map[bool]string{true: x.Reason, false: ""}[x.Excluded], x.Source, x.By})
	}
	return c.CSV("readings.csv", []string{"parameter", "lot", "time", "value", "unit", "name", "specification", "excluded", "source", "by"}, rows)
}

func (h *handler) exclude(out bool) web.Handler {
	message := "Excluded from charts and calculations. Signals stay until somebody closes them."
	if !out {
		message = "Restored."
	}
	return func(c *web.Ctx) error {
		return act(c, func(p int64) string { return fmt.Sprintf("/readings?parameter=%d", p) }, message, func(id int64, f *web.Form) (int64, error) {
			reason := f.Text("reason", "Reason", 300, true)
			if !f.OK() {
				return id, formFault(f)
			}
			r, err := h.svc.Exclude(c.Actor(), id, out, reason)
			return r.ParameterID, err
		})
	}
}

func (h *handler) importForm(c *web.Ctx) error {
	return c.Render("import", "Import readings", web.NewForm(nil))
}

func (h *handler) importRun(c *web.Ctx) error {
	f := c.Form()
	text := f.Get("text")
	if raw, err := c.Upload("file"); err == nil && len(raw) > 0 {
		text = string(raw)
	}
	values, err := h.svc.ParseValues(text)
	var res domain.Result
	if err == nil {
		res, err = h.svc.Add(c.Actor(), "import", f.Bool("quiet"), values)
	}
	if err != nil {
		if !f.Absorb(err) {
			return err
		}
		return c.RenderInvalid("import", "Import readings", f)
	}
	return c.Redirect("/parameters", "ok", res.Text())
}

func (h *handler) settingsForm(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("settings", "Settings", web.NewForm(map[string]string{"company": v.Company, "window": fmt.Sprint(v.Window), "horizon": fmt.Sprint(v.Horizon), "minimum": fmt.Sprint(v.Minimum), "goal": web.FormatFloat(v.Goal)}))
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{Company: f.Text("company", "Company", 100, false), Window: f.Int("window", "Points for the trend line", 8, 200, true), Horizon: f.Int("horizon", "Warning distance", 1, 100, true),
		Minimum: f.Int("minimum", "Points for control limits", 10, 200, true), Goal: f.Float("goal", "Goal for Cpk", .1, 10, true)}
	if f.OK() {
		if err := h.svc.SaveSettings(c.Actor(), v); err != nil {
			return err
		}
		return c.Redirect("/settings", "ok", "Settings saved.")
	}
	return c.RenderInvalid("settings", "Settings", f)
}
