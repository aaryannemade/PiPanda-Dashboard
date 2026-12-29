package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/homeassistant"
	"git.hellish.dev/adg/pipanda-dashboard/internal/secret"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

func haError(err error) error {
	code, message, status := "", "", http.StatusUnprocessableEntity
	switch {
	case errors.Is(err, store.ErrNotConfigured):
		status, code, message = http.StatusConflict, "not_configured", "Home Assistant is not set up yet. An admin can add it in PocketBase."
	case errors.Is(err, homeassistant.ErrUnauthorized):
		status, code, message = http.StatusBadGateway, "ha_unauthorized", "Home Assistant rejected the access token."
	case errors.Is(err, homeassistant.ErrUnreachable):
		status, code, message = http.StatusBadGateway, "ha_unreachable", "Home Assistant could not be reached. An https address with a self-signed certificate does not work; use http on a local network."
	case errors.Is(err, homeassistant.ErrUnexpected):
		status, code, message = http.StatusBadGateway, "ha_unexpected_response", "That address did not answer like Home Assistant."
	case errors.Is(err, homeassistant.ErrReadOnly):
		code, message = "read_only", "Temperature entities are read-only."
	case errors.Is(err, homeassistant.ErrBrightness):
		code, message = "brightness_unsupported", "Only light entities have a brightness."
	case errors.Is(err, homeassistant.ErrPercentage):
		code, message = "percentage_unsupported", "Only fan entities have a speed."
	case errors.Is(err, homeassistant.ErrMissingAction):
		code, message = "missing_action", "Expected an on or percentage value."
	case errors.Is(err, homeassistant.ErrInvalidSpeed):
		code, message = "invalid_percentage", "The percentage must be from 0 to 100."
	default:
		return internal(err)
	}
	return fail(status, code, message)
}

// withHA allows one Home Assistant request at a time. A state list can be 8 MB,
// and several open tabs would each load one.
func (s *Server) withHA(e *core.RequestEvent, fn func() error) error {
	select {
	case s.haSlot <- struct{}{}:
		defer func() { <-s.haSlot }()
		return fn()
	case <-e.Request.Context().Done():
		return nil
	}
}

// checkHomeAssistant runs before PocketBase saves the address and token. It
// tests the connection, because the PocketBase dashboard has no button for it.
func (s *Server) checkHomeAssistant(e *core.RecordRequestEvent) error {
	reject := func(field, message string) error {
		return e.BadRequestError(message, validation.Errors{field: validation.NewError("validation_home_assistant", message)})
	}
	if e.Record.IsNew() {
		if n, err := s.app.CountRecords(store.HA); err != nil {
			return internal(err)
		} else if n > 0 {
			return reject("base_url", "There is already a Home Assistant. Edit that record instead.")
		}
	}
	if e.Record.GetString("base_url") == "" || e.Record.GetString("token") == "" {
		return e.Next() // The fields are required, so this fails with its own message.
	}
	address, err := homeassistant.NormalizeURL(e.Record.GetString("base_url"))
	if err != nil {
		return reject("base_url", "Enter an address such as http://homeassistant.local:8123.")
	}
	e.Record.Set("base_url", address)
	old := e.Record.Original()
	if !e.Record.IsNew() && old.GetString("base_url") != address && old.GetString("token") == e.Record.GetString("token") {
		// Otherwise the stored token could be sent to any address.
		return reject("token", "Enter the access token again when changing the address.")
	}
	token, err := s.store.HomeAssistantToken(e.Record)
	if err != nil {
		return reject("token", "Enter the access token again.")
	}
	if !secret.Sealed(e.Record.GetString("token")) {
		e.Record.Set("token", token)
	}
	switch err := homeassistant.New(address, token).Probe(e.Request.Context()); {
	case errors.Is(err, homeassistant.ErrUnauthorized):
		return reject("token", "Home Assistant rejected this access token.")
	case errors.Is(err, homeassistant.ErrUnreachable):
		return reject("base_url", "Home Assistant could not be reached. An https address with a self-signed certificate does not work; use http on a local network.")
	case err != nil:
		return reject("base_url", "This address did not answer like Home Assistant.")
	}
	return e.Next()
}

func (s *Server) haStates(e *core.RequestEvent) error {
	return s.withHA(e, func() error {
		ha, err := s.store.HomeAssistant()
		if err != nil {
			return haError(err)
		}
		states, err := homeassistant.New(ha.BaseURL, ha.Token).States(e.Request.Context(), ha.Entities)
		if err != nil {
			return haError(err)
		}
		return e.JSON(http.StatusOK, result{"entities": states})
	})
}

// haAwait is how long a device may take to report its new state.
const haAwait = 5 * time.Second

func (s *Server) haControl(e *core.RequestEvent) error {
	var command homeassistant.Command
	if err := decode(e, &command, "a group, an entity_id, and an on or percentage value"); err != nil {
		return err
	}
	var client *homeassistant.Client
	err := s.withHA(e, func() error {
		ha, err := s.store.HomeAssistant()
		if err != nil {
			return haError(err)
		}
		if err := command.Validate(ha.Entities); errors.Is(err, homeassistant.ErrInvalidEntity) {
			return fail(http.StatusForbidden, "entity_not_configured", "That entity is not set up in this group.")
		} else if err != nil {
			return haError(err)
		}
		client = homeassistant.New(ha.BaseURL, ha.Token)
		if err := client.Control(e.Request.Context(), command); err != nil {
			return haError(err)
		}
		return nil
	})
	if err != nil || client == nil {
		return err
	}
	// Outside the slot, so that a slow lamp does not hold up the other ones.
	ctx, cancel := context.WithTimeout(e.Request.Context(), haAwait)
	defer cancel()
	client.Await(ctx, command)
	return e.JSON(http.StatusAccepted, result{"accepted": true})
}
