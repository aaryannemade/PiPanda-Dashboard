package server

import (
	"net/http"
	"net/http/httputil"
	"net/url"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
)

// cameraPaths is all the player needs. The rest of go2rtc's API can change its
// configuration and start programs, so it stays unreachable.
var cameraPaths = map[string]bool{
	"stream.html": true, "video-stream.js": true, "video-rtc.js": true, "api/ws": true,
}

func (s *Server) camera(upstream *url.URL) func(*core.RequestEvent) error {
	unavailable := func() error {
		return fail(http.StatusBadGateway, "camera_unavailable", "The camera service is not running.")
	}
	if upstream == nil {
		return func(*core.RequestEvent) error { return unavailable() }
	}
	return func(e *core.RequestEvent) error {
		path := e.Request.PathValue("path")
		if !cameraPaths[path] {
			return router.NewNotFoundError("", nil)
		}
		query := url.Values{}
		if path == "api/ws" {
			// go2rtc also accepts URLs here and would open them.
			stream := e.Request.URL.Query().Get("src")
			if !s.manager.HasCamera(stream) {
				return fail(http.StatusNotFound, "unknown_camera", "There is no such camera.")
			}
			query.Set("src", stream)
		}
		var failed bool
		proxy := &httputil.ReverseProxy{
			Rewrite: func(r *httputil.ProxyRequest) {
				r.Out.URL.Scheme, r.Out.URL.Host = upstream.Scheme, upstream.Host
				r.Out.URL.Path, r.Out.URL.RawPath = "/"+path, ""
				r.Out.URL.RawQuery = query.Encode()
				// go2rtc compares Origin with Host. Keep the browser's.
				r.Out.Host = r.In.Host
				r.Out.Header.Del("Cookie")
				r.Out.Header.Del("Authorization")
			},
			ModifyResponse: func(r *http.Response) error {
				r.Header.Del("Access-Control-Allow-Origin")
				r.Header.Del("X-Frame-Options")
				return nil
			},
			ErrorHandler: func(http.ResponseWriter, *http.Request, error) { failed = true },
		}
		proxy.ServeHTTP(e.Response, e.Request)
		if failed && !e.Written() {
			return unavailable()
		}
		return nil
	}
}
