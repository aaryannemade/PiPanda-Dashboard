package fake

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
)

const (
	OIDCClient = "pipanda"
	OIDCSecret = "oidc-secret"
	oidcCode   = "oidc-code"
	oidcToken  = "oidc-token"
)

// OIDC simulates a sign-in provider whose user is already signed in to it.
type OIDC struct {
	*httptest.Server
	mu     sync.Mutex
	claims map[string]any
}

func NewOIDC(claims map[string]any) *OIDC {
	o := &OIDC{claims: claims}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize/", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		back := url.Values{"code": {oidcCode}, "state": {q.Get("state")}}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
	})
	mux.HandleFunc("POST /token/", func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok {
			id, secret = r.FormValue("client_id"), r.FormValue("client_secret")
		}
		if id != OIDCClient || secret != OIDCSecret || r.FormValue("code") != oidcCode {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, map[string]any{"access_token": oidcToken, "token_type": "Bearer", "expires_in": 300})
	})
	mux.HandleFunc("GET /userinfo/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+oidcToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		o.mu.Lock()
		defer o.mu.Unlock()
		reply(w, o.claims)
	})
	o.Server = httptest.NewServer(mux)
	return o
}

// SignInAs changes the user that the provider reports.
func (o *OIDC) SignInAs(claims map[string]any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.claims = claims
}

// Settings are the OAuth2 options of a PocketBase collection.
func (o *OIDC) Settings() map[string]any {
	return map[string]any{"enabled": true, "providers": []any{map[string]any{
		"name": "oidc", "displayName": "Authentik", "clientId": OIDCClient, "clientSecret": OIDCSecret, "pkce": true,
		"authURL": o.URL + "/authorize/", "tokenURL": o.URL + "/token/", "userInfoURL": o.URL + "/userinfo/",
	}}}
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
