// Command process-parameter-trending-app shows drift of process parameters
// before a batch leaves its limits.
package main

import (
	"log"

	"zenvosoft.com/process-parameter-trending-app/internal/domain"
	"zenvosoft.com/process-parameter-trending-app/internal/handlers"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/auth"
	"zenvosoft.com/process-parameter-trending-app/internal/platform/web"
	"zenvosoft.com/process-parameter-trending-app/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Process Parameter Trending",
		Tagline: "See the drift before a batch fails",
		Accent:  "#0369a1",
		Port:    8069,
		RoleNames: map[string]string{
			auth.Viewer:     "Viewer",
			auth.Operator:   "Production and laboratory",
			auth.Supervisor: "Process engineering",
		},
		Nav: []web.NavItem{
			{Label: "Overview", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Enter values", Path: "/enter", Role: auth.Operator},
			{Label: "Parameters", Path: "/parameters", Role: auth.Viewer},
			{Label: "Signals", Path: "/signals", Role: auth.Viewer},
			{Label: "Batches", Path: "/lots", Role: auth.Viewer},
			{Label: "Compare", Path: "/compare", Role: auth.Viewer},
			{Label: "Readings", Path: "/readings", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Import", Path: "/import", Role: auth.Supervisor},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
