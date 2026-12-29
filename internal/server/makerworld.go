package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/makerworld"
)

const maxKeyword = 120

func makerworldError(err error) error {
	switch {
	case errors.Is(err, makerworld.ErrNotFound):
		return fail(http.StatusNotFound, "model_not_found", "That model is not on MakerWorld.")
	case errors.Is(err, makerworld.ErrUnexpected):
		return fail(http.StatusBadGateway, "unexpected_response", "MakerWorld sent an unexpected reply.")
	case errors.Is(err, makerworld.ErrUnreachable):
		return fail(http.StatusBadGateway, "makerworld_unreachable", "MakerWorld could not be reached.")
	}
	return internal(err)
}

func (s *Server) models(e *core.RequestEvent) error {
	query := e.Request.URL.Query()
	keyword := strings.TrimSpace(query.Get("keyword"))
	if len(keyword) > maxKeyword {
		return fail(http.StatusUnprocessableEntity, "keyword_too_long", "The search is too long.")
	}
	// A value that is not a number falls back to the default.
	offset, _ := strconv.Atoi(query.Get("offset"))
	limit, _ := strconv.Atoi(query.Get("limit"))
	page, err := s.makerworld.Browse(e.Request.Context(), keyword, offset, limit)
	if err != nil {
		return makerworldError(err)
	}
	return e.JSON(http.StatusOK, page)
}

func (s *Server) model(e *core.RequestEvent) error {
	id, err := strconv.ParseInt(e.Request.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return fail(http.StatusNotFound, "model_not_found", "That model is not on MakerWorld.")
	}
	detail, err := s.makerworld.Detail(e.Request.Context(), id)
	if err != nil {
		return makerworldError(err)
	}
	return e.JSON(http.StatusOK, detail)
}
