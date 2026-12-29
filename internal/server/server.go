// Package server adds the PiPanda API, live updates, the camera proxy and the
// web app to PocketBase's router.
//
// Stored data (users, printers) goes through PocketBase's own record API. The
// routes here are for commands, live state and anything that needs a secret.
package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"git.hellish.dev/adg/pipanda-dashboard/internal/makerworld"
	"git.hellish.dev/adg/pipanda-dashboard/internal/manager"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

type Server struct {
	app        core.App
	store      *store.Store
	manager    *manager.Manager
	makerworld *makerworld.Client
	logins     logins
	haSlot     chan struct{}
}

func New(s *store.Store, m *manager.Manager) *Server {
	server := &Server{
		app: s.App, store: s, manager: m, makerworld: makerworld.New(),
		logins: logins{pending: map[string]pendingLogin{}}, haSlot: make(chan struct{}, 1),
	}
	m.Publish = server.publish
	s.App.OnRealtimeSubscribeRequest().BindFunc(server.subscribe)
	s.App.OnRecordAuthWithOAuth2Request("users").BindFunc(server.oauthSignIn)
	s.App.OnRecordCreateRequest(store.HA).BindFunc(server.checkHomeAssistant)
	s.App.OnRecordUpdateRequest(store.HA).BindFunc(server.checkHomeAssistant)
	return server
}

// Bind registers every route. site is the built web app and camera the go2rtc
// address, or nil without a camera.
func (s *Server) Bind(r *router.Router[*core.RequestEvent], site fs.FS, camera *url.URL) {
	r.GET("/api/v1/health", s.health)

	api := r.Group("/api/v1")
	api.Bind(apis.RequireAuth("users", core.CollectionNameSuperusers))
	api.POST("/media-session", s.openMediaSession)
	api.GET("/printers/{id}/dashboard", s.dashboard)
	api.GET("/printers/{id}/state", s.state)
	api.POST("/printers/{id}/light", s.light)
	api.POST("/printers/{id}/print", s.print)
	api.POST("/printers/{id}/speed", s.speed)
	api.POST("/printers/{id}/temperature", s.temperature)
	api.POST("/printers/{id}/fan", s.fan)
	api.GET("/homeassistant/entities", s.haStates)
	api.POST("/homeassistant/control", s.haControl)
	api.GET("/makerworld/models", s.models)
	api.GET("/makerworld/models/{id}", s.model)

	admin := api.Group("")
	admin.BindFunc(requireAdmin)
	admin.POST("/bambu/login", s.bambuLogin)
	admin.POST("/bambu/verify", s.bambuVerify)
	admin.GET("/bambu/accounts", s.bambuAccounts)
	admin.GET("/bambu/accounts/{id}/devices", s.bambuDevices)
	admin.POST("/bambu/accounts/{id}/printers", s.bambuAddPrinter)
	admin.POST("/bambu/accounts/{id}/signing", s.bambuRenewSigning)

	// Image and iframe requests cannot carry an Authorization header, so these
	// use the media cookie. Signing out must work with an expired session.
	r.DELETE("/api/v1/media-session", s.closeMediaSession)
	r.GET("/api/v1/printers/{id}/thumbnail", s.thumbnail).BindFunc(s.requireMediaSession)
	r.GET("/camera/{path...}", s.camera(camera)).BindFunc(s.requireMediaSession).Bind(apis.SkipSuccessActivityLog())

	r.GET("/{path...}", serveSite(site)).Bind(apis.Gzip())
}

func requireAdmin(e *core.RequestEvent) error {
	if e.Auth.IsSuperuser() || e.Auth.GetString("role") == "admin" {
		return e.Next()
	}
	return fail(http.StatusForbidden, "admin_required", "Only an admin can do this.")
}

// fail builds an error in PocketBase's shape with a stable code in its data.
func fail(status int, code, message string) error {
	return &router.ApiError{Status: status, Message: message, Data: map[string]any{"code": code}}
}

func internal(err error) error {
	return router.NewInternalServerError("Something went wrong on the server.", err)
}

const bodyLimit = 32 << 10

// decode reads a strict JSON body: unknown fields are an error, so a mistyped
// option is never silently ignored.
func decode(e *core.RequestEvent, dst any, expected string) error {
	kind, _, _ := mime.ParseMediaType(e.Request.Header.Get("Content-Type"))
	if kind != "application/json" {
		return fail(http.StatusUnsupportedMediaType, "unsupported_media_type", "The request must be JSON.")
	}
	dec := json.NewDecoder(http.MaxBytesReader(e.Response, e.Request.Body, bodyLimit))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return fail(http.StatusRequestEntityTooLarge, "body_too_large", "The request is too large.")
	}
	if err != nil || !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		return invalid(expected)
	}
	return nil
}

func invalid(expected string) error {
	return fail(http.StatusUnprocessableEntity, "invalid_body", "Expected "+expected+".")
}

type result map[string]any

// health is public, so it says only what the sign-in page needs.
func (s *Server) health(e *core.RequestEvent) error {
	users, err := s.app.CountRecords("users")
	if err != nil {
		return internal(err)
	}
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, result{"status": "ok", "setup_required": users == 0})
}

const (
	mediaCookie = "pipanda_media"
	mediaMaxAge = time.Hour
)

// openMediaSession trades the Authorization header for a cookie holding a
// PocketBase file token. That token opens the camera and thumbnails only.
func (s *Server) openMediaSession(e *core.RequestEvent) error {
	token, err := e.Auth.NewFileToken()
	if err != nil {
		return internal(err)
	}
	s.setMediaCookie(e, token, int(mediaMaxAge.Seconds()))
	return e.JSON(http.StatusOK, result{"expires_in": int(mediaMaxAge.Seconds())})
}

func (s *Server) closeMediaSession(e *core.RequestEvent) error {
	s.setMediaCookie(e, "", -1)
	return e.NoContent(http.StatusNoContent)
}

func (s *Server) setMediaCookie(e *core.RequestEvent, value string, maxAge int) {
	e.SetCookie(&http.Cookie{
		Name: mediaCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: e.IsTLS(), SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) requireMediaSession(e *core.RequestEvent) error {
	cookie, err := e.Request.Cookie(mediaCookie)
	if err == nil {
		if user, err := s.app.FindAuthRecordByToken(cookie.Value, core.TokenTypeFile); err == nil {
			if name := user.Collection().Name; name == "users" || name == core.CollectionNameSuperusers {
				return e.Next()
			}
		}
	}
	return fail(http.StatusUnauthorized, "media_session_required", "Sign in to see this.")
}

const contentPolicy = "default-src 'self'; img-src 'self' data: blob: https:; style-src 'self' 'unsafe-inline'; " +
	"font-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'"

func serveSite(site fs.FS) func(*core.RequestEvent) error {
	static := apis.Static(site, true)
	return func(e *core.RequestEvent) error {
		path := e.Request.PathValue("path")
		if path == "api" || strings.HasPrefix(path, "api/") {
			return router.NewNotFoundError("", nil)
		}
		if _, err := fs.Stat(site, "index.html"); err != nil {
			return e.String(http.StatusNotFound, "The web app is not part of this build. Run `just web-build` first.\n")
		}
		header := e.Response.Header()
		if strings.HasPrefix(path, "assets/") {
			// A missing asset must not turn into a cached index page.
			if _, err := fs.Stat(site, path); err != nil {
				return router.NewNotFoundError("", nil)
			}
			header.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			header.Set("Cache-Control", "no-cache")
			header.Set("Content-Security-Policy", contentPolicy)
		}
		return static(e)
	}
}
