package server

import (
	"errors"
	"fmt"
	"net/http"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/printer"
)

func unknownPrinter() error {
	return fail(http.StatusNotFound, "unknown_printer", "This printer does not exist or is disabled.")
}

func (s *Server) dashboard(e *core.RequestEvent) error {
	body, err := s.manager.Dashboard(e.Request.PathValue("id"))
	if err != nil {
		return internal(err)
	}
	if body == nil {
		return unknownPrinter()
	}
	return rawJSON(e, body)
}

// state is the printer's whole document, with fields the dashboard ignores.
func (s *Server) state(e *core.RequestEvent) error {
	session := s.manager.Session(e.Request.PathValue("id"))
	if session == nil {
		return unknownPrinter()
	}
	body, err := session.State()
	if err != nil {
		return internal(err)
	}
	return rawJSON(e, body)
}

func rawJSON(e *core.RequestEvent, body []byte) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.Blob(http.StatusOK, "application/json", body)
}

func (s *Server) thumbnail(e *core.RequestEvent) error {
	image := s.manager.Thumbnail(e.Request.PathValue("id"))
	if image == nil {
		return fail(http.StatusNotFound, "no_thumbnail", "There is no image for this print.")
	}
	etag := fmt.Sprintf(`"%d"`, image.TaskID)
	header := e.Response.Header()
	header.Set("ETag", etag)
	// The URL carries the print's id, so a cached copy never goes stale.
	header.Set("Cache-Control", "private, max-age=86400, immutable")
	if e.Request.Header.Get("If-None-Match") == etag {
		return e.NoContent(http.StatusNotModified)
	}
	return e.Blob(http.StatusOK, image.Type, image.Bytes)
}

// command runs fn on the printer and maps its failures.
func (s *Server) command(e *core.RequestEvent, expected string, fn func(*printer.Session) error) error {
	session := s.manager.Session(e.Request.PathValue("id"))
	if session == nil {
		return unknownPrinter()
	}
	err := printer.ErrOffline
	if session.Online() {
		err = fn(session)
	}
	switch {
	case err == nil:
		return e.JSON(http.StatusAccepted, result{"accepted": true})
	case errors.Is(err, printer.ErrInvalidValue):
		return invalid(expected)
	case errors.Is(err, printer.ErrOffline):
		return fail(http.StatusServiceUnavailable, "printer_offline", "The printer is offline.")
	case errors.Is(err, printer.ErrSigningRequired):
		return fail(http.StatusConflict, "signing_required", "The printer only takes signed commands. An admin can renew the signing keys in Settings.")
	case errors.Is(err, printer.ErrNotTrusted):
		return fail(http.StatusConflict, "certificate_not_trusted", "The printer does not trust the signing certificate. An admin can renew the signing keys in Settings.")
	case errors.Is(err, printer.ErrBadSignature):
		return fail(http.StatusConflict, "signature_rejected", "The printer rejected the command signature. An admin can renew the signing keys in Settings.")
	case errors.Is(err, printer.ErrRejected):
		return fail(http.StatusConflict, "command_rejected", "The printer rejected the command in its current state.")
	case errors.Is(err, printer.ErrTimeout):
		return fail(http.StatusGatewayTimeout, "command_timeout", "The printer did not confirm the command, but may have carried it out. Check the printer before trying again.")
	case e.Request.Context().Err() != nil:
		return nil
	}
	return internal(err)
}

func (s *Server) light(e *core.RequestEvent) error {
	const expected = `{"mode": "on|off|flashing"}`
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	return s.command(e, expected, func(p *printer.Session) error { return p.Light(body.Mode) })
}

func (s *Server) print(e *core.RequestEvent) error {
	const expected = `{"action": "pause|resume|stop"}`
	var body struct {
		Action string `json:"action"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	return s.command(e, expected, func(p *printer.Session) error { return p.Control(e.Request.Context(), body.Action) })
}

func (s *Server) speed(e *core.RequestEvent) error {
	const expected = `{"level": "silent|standard|sport|ludicrous"}`
	var body struct {
		Level string `json:"level"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	return s.command(e, expected, func(p *printer.Session) error { return p.Speed(e.Request.Context(), body.Level) })
}

func (s *Server) temperature(e *core.RequestEvent) error {
	const expected = "a heater (nozzle up to 300, bed up to 100) and a whole-number target"
	// A pointer, so that a missing target is not read as "off".
	var body struct {
		Heater string `json:"heater"`
		Target *int   `json:"target"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	if body.Target == nil {
		return invalid(expected)
	}
	return s.command(e, expected, func(p *printer.Session) error {
		return p.Temperature(e.Request.Context(), body.Heater, *body.Target)
	})
}

func (s *Server) fan(e *core.RequestEvent) error {
	const expected = "a fan (part, aux or chamber) and a whole-number percent from 0 to 100"
	var body struct {
		Fan     string `json:"fan"`
		Percent *int   `json:"percent"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	if body.Percent == nil {
		return invalid(expected)
	}
	return s.command(e, expected, func(p *printer.Session) error {
		return p.Fan(e.Request.Context(), body.Fan, *body.Percent)
	})
}
