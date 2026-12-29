package server

import (
	"net/http"
	"slices"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/spf13/cast"
)

// adminGroup is the group of the sign-in provider whose members are admins.
const adminGroup = "pipanda-admins"

// oauthSignIn lets the provider decide who has an account and who is an admin.
func (s *Server) oauthSignIn(e *core.RecordAuthWithOAuth2RequestEvent) error {
	role := "member"
	// Without the claim an existing user keeps their role.
	groups, known := e.OAuth2User.RawUser["groups"]
	if known && slices.Contains(cast.ToStringSlice(groups), adminGroup) {
		role = "admin"
	}

	if e.Record == nil {
		// PocketBase leaves out an email that the provider did not verify.
		if e.OAuth2User.Email == "" {
			return fail(http.StatusForbidden, "email_not_verified", "The sign-in provider did not send a verified email address.")
		}
		// The browser sends CreateData, so none of it can be trusted.
		e.CreateData = map[string]any{"role": role}
		return e.Next()
	}

	changed := false
	// PocketBase replaces the password of an unverified user here, in case a
	// stranger signed up with that email. Nobody can do that in PiPanda.
	if !e.Record.Verified() {
		e.Record.SetVerified(true)
		changed = true
	}
	if known && e.Record.GetString("role") != role {
		e.Record.Set("role", role)
		changed = true
	}
	if changed {
		if err := s.app.Save(e.Record); err != nil {
			return internal(err)
		}
	}
	return e.Next()
}
