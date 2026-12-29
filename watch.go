package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"git.hellish.dev/adg/pipanda-dashboard/internal/app"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/printer"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/status"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

// watchCommand prints live reports for debugging. It only listens, so it is
// safe to run next to the service and during a print.
func watchCommand(a *app.App) *cobra.Command {
	var raw bool
	command := &cobra.Command{
		Use:          "watch [name or serial]",
		Short:        "Print live reports from a printer",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			if err := a.RunAllMigrations(); err != nil {
				return err
			}
			p, err := pickPrinter(a.Data, args)
			if err != nil {
				return err
			}
			account, err := a.Data.Account(p.AccountID)
			if err != nil {
				return err
			}
			session := printer.New(p.Config(account, cloud.ForRegion(account.Region).MQTT), nil)
			session.Passive = true
			if raw {
				session.OnReport = func(report []byte) { fmt.Printf("%s\n", report) }
			} else {
				var last string
				session.OnChange = func() {
					if line := summary(session); line != "" && line != last {
						last = line
						fmt.Println(line)
					}
				}
			}
			ctx, stop := signal.NotifyContext(command.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Fprintf(os.Stderr, "Watching %s. Only changes are shown.\n", p.Name)
			if err := session.Run(ctx); ctx.Err() == nil {
				return err
			}
			return nil
		},
	}
	command.Flags().BoolVar(&raw, "raw", false, "print every report as received")
	return command
}

func pickPrinter(s *store.Store, args []string) (*store.Printer, error) {
	printers, err := s.EnabledPrinters()
	if err != nil {
		return nil, err
	}
	for i := range printers {
		p := &printers[i]
		if len(args) == 0 && len(printers) == 1 || len(args) == 1 && (strings.EqualFold(p.Name, args[0]) || p.Serial == args[0]) {
			return p, nil
		}
	}
	if len(printers) == 0 {
		return nil, errors.New("there are no enabled printers; add one in Settings")
	}
	names := make([]string, len(printers))
	for i, p := range printers {
		names[i] = p.Name
	}
	return nil, fmt.Errorf("name one of these printers: %s", strings.Join(names, ", "))
}

func summary(session *printer.Session) string {
	payload, err := session.Dashboard(status.Meta{})
	if err != nil {
		return ""
	}
	var d status.Dashboard
	if json.Unmarshal(payload, &d) != nil {
		return ""
	}
	var parts []string
	add := func(name string, ok bool, format string, args ...any) {
		if ok {
			parts = append(parts, name+" "+fmt.Sprintf(format, args...))
		}
	}
	temperature := func(name string, t status.Temperature) {
		if t.Current != nil {
			parts = append(parts, fmt.Sprintf("%s %.0f°C", name, *t.Current))
		}
	}
	add("state", d.Printer.State != nil, "%s", deref(d.Printer.State))
	add("progress", d.Job.ProgressPercent != nil, "%d%%", deref(d.Job.ProgressPercent))
	add("layer", d.Job.Layer != nil, "%d/%d", deref(d.Job.Layer), deref(d.Job.TotalLayers))
	temperature("nozzle", d.Controls.Temperatures.Nozzle)
	temperature("bed", d.Controls.Temperatures.Bed)
	return strings.Join(parts, "  ")
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
