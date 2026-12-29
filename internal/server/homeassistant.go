package server

import (
	"errors"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/homeassistant"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

func haError(err error) error {
	code, message, status := "", "", http.StatusUnprocessableEntity
	switch {
	case errors.Is(err, store.ErrNotConfigured):
		status, code, message = http.StatusConflict, "not_configured", "Home Assistant is not set up."
	case errors.Is(err, homeassistant.ErrUnauthorized):
		status, code, message = http.StatusBadGateway, "ha_unauthorized", "Home Assistant rejected the access token."
	case errors.Is(err, homeassistant.ErrUnreachable):
		status, code, message = http.StatusBadGateway, "ha_unreachable", "Home Assistant could not be reached. An https address with a self-signed certificate does not work; use http on a local network."
	case errors.Is(err, homeassistant.ErrUnexpected):
		status, code, message = http.StatusBadGateway, "ha_unexpected_response", "That address did not answer like Home Assistant."
	case errors.Is(err, homeassistant.ErrInvalidURL):
		code, message = "invalid_url", "Enter an address such as http://homeassistant.local:8123."
	case errors.Is(err, homeassistant.ErrInvalidEntity):
		code, message = "invalid_entity_id", "Entity ids must look like light.kitchen_ceiling."
	case errors.Is(err, homeassistant.ErrTooManyEntities):
		code, message = "too_many_entities", "There are too many entities in one group."
	case errors.Is(err, homeassistant.ErrDuplicateEntity):
		code, message = "duplicate_entity", "An entity can only be listed once."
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

func haView(ha *store.HomeAssistant) result {
	entities := homeassistant.Entities{Light: []string{}, Temperature: []string{}, Fan: []string{}}
	if ha == nil {
		return result{"configured": false, "base_url": nil, "entities": entities}
	}
	ha.Entities.Each(func(group homeassistant.Group, _ int, id string) { entities.Add(group, id) })
	return result{"configured": true, "base_url": ha.BaseURL, "entities": entities}
}

// haConfig never includes the token, and there is no other way to read it.
func (s *Server) haConfig(e *core.RequestEvent) error {
	ha, err := s.store.HomeAssistant()
	if err != nil && !errors.Is(err, store.ErrNotConfigured) {
		return internal(err)
	}
	return e.JSON(http.StatusOK, haView(ha))
}

// haSave checks the connection before storing anything.
func (s *Server) haSave(e *core.RequestEvent) error {
	var body struct {
		BaseURL string `json:"base_url"`
		// Token may be left out to keep the stored one.
		Token    string                 `json:"token"`
		Entities homeassistant.Entities `json:"entities"`
	}
	if err := decode(e, &body, "a base_url, a token and entities"); err != nil {
		return err
	}
	address, err := homeassistant.NormalizeURL(body.BaseURL)
	if err != nil {
		return haError(err)
	}
	if err := body.Entities.Validate(); err != nil {
		return haError(err)
	}
	token := strings.TrimSpace(body.Token)
	if token == "" {
		stored, err := s.store.HomeAssistant()
		if err != nil && !errors.Is(err, store.ErrNotConfigured) {
			return internal(err)
		}
		if stored == nil {
			return fail(http.StatusUnprocessableEntity, "missing_token", "A long-lived access token is required.")
		}
		// Otherwise the stored token could be sent to any address.
		if stored.BaseURL != address {
			return fail(http.StatusUnprocessableEntity, "missing_token", "Enter the access token again when changing the address.")
		}
		token = stored.Token
	}
	return s.withHA(e, func() error {
		if err := homeassistant.New(address, token).Probe(e.Request.Context()); err != nil {
			return haError(err)
		}
		saved := store.HomeAssistant{BaseURL: address, Token: token, Entities: body.Entities}
		if err := s.store.SaveHomeAssistant(saved); err != nil {
			return internal(err)
		}
		return e.JSON(http.StatusOK, haView(&saved))
	})
}

func (s *Server) haTest(e *core.RequestEvent) error {
	return s.withHA(e, func() error {
		ha, err := s.store.HomeAssistant()
		if err == nil {
			err = homeassistant.New(ha.BaseURL, ha.Token).Probe(e.Request.Context())
		}
		if err != nil {
			return haError(err)
		}
		return e.JSON(http.StatusOK, result{"ok": true})
	})
}

func (s *Server) haDelete(e *core.RequestEvent) error {
	if err := s.store.DeleteHomeAssistant(); err != nil {
		return internal(err)
	}
	return e.NoContent(http.StatusNoContent)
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

func (s *Server) haControl(e *core.RequestEvent) error {
	var command homeassistant.Command
	if err := decode(e, &command, "a group, an entity_id, and an on or percentage value"); err != nil {
		return err
	}
	return s.withHA(e, func() error {
		ha, err := s.store.HomeAssistant()
		if err != nil {
			return haError(err)
		}
		if err := command.Validate(ha.Entities); errors.Is(err, homeassistant.ErrInvalidEntity) {
			return fail(http.StatusForbidden, "entity_not_configured", "That entity is not set up in this group.")
		} else if err != nil {
			return haError(err)
		}
		if err := homeassistant.New(ha.BaseURL, ha.Token).Control(e.Request.Context(), command); err != nil {
			return haError(err)
		}
		return e.JSON(http.StatusAccepted, result{"accepted": true})
	})
}
