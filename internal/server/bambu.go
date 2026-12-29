package server

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

const loginLifetime = 15 * time.Minute

// pendingLogin is a login that waits for an emailed or authenticator code.
type pendingLogin struct {
	user, account string
	region        cloud.Region
	tfaKey        string
	expires       time.Time
}

type logins struct {
	mu      sync.Mutex
	pending map[string]pendingLogin
}

func (l *logins) add(p pendingLogin) string {
	id := rand.Text()
	p.expires = time.Now().Add(loginLifetime)
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, old := range l.pending {
		if old.user == p.user || time.Now().After(old.expires) {
			delete(l.pending, key)
		}
	}
	l.pending[id] = p
	return id
}

func (l *logins) get(id, user string) (pendingLogin, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p, ok := l.pending[id]
	return p, ok && p.user == user && time.Now().Before(p.expires)
}

func (l *logins) remove(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.pending, id)
}

func cloudError(err error) error {
	switch {
	case errors.Is(err, cloud.ErrInvalidCredentials):
		return fail(http.StatusUnprocessableEntity, "invalid_credentials", "Bambu Lab rejected the sign-in.")
	case errors.Is(err, cloud.ErrCodeExpired):
		return fail(http.StatusUnprocessableEntity, "code_expired", "That code had expired. A new one has been sent.")
	case errors.Is(err, cloud.ErrCodeIncorrect):
		return fail(http.StatusUnprocessableEntity, "code_incorrect", "That code is not correct.")
	case errors.Is(err, cloud.ErrCloudflare):
		return fail(http.StatusServiceUnavailable, "cloudflare_blocked", "Cloudflare blocked the request. Try again later.")
	case errors.Is(err, cloud.ErrUnexpected):
		return fail(http.StatusBadGateway, "unexpected_response", "Bambu Lab sent an unexpected reply.")
	case errors.Is(err, cloud.ErrUnreachable):
		return fail(http.StatusBadGateway, "cloud_unreachable", "Bambu Lab could not be reached.")
	}
	return internal(err)
}

func (s *Server) cloud(region cloud.Region) *cloud.Client {
	return cloud.New(s.manager.Endpoints(region))
}

func (s *Server) bambuLogin(e *core.RequestEvent) error {
	const expected = "an account, a password and a region (global or china)"
	var body struct {
		Account  string       `json:"account"`
		Password string       `json:"password"`
		Region   cloud.Region `json:"region"`
		// CodeLogin is for accounts without a password.
		CodeLogin bool `json:"code_login"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	body.Account = strings.TrimSpace(body.Account)
	if body.Region == "" {
		body.Region = cloud.Global
	}
	if body.Account == "" || (body.Password == "") != body.CodeLogin || (body.Region != cloud.Global && body.Region != cloud.China) {
		return invalid(expected)
	}

	client, ctx := s.cloud(body.Region), e.Request.Context()
	outcome := cloud.Outcome{CodeRequired: true}
	var err error
	if body.CodeLogin {
		err = client.RequestCode(ctx, body.Account)
	} else {
		outcome, err = client.Login(ctx, body.Account, body.Password)
	}
	if err != nil {
		return cloudError(err)
	}
	if outcome.Token != "" {
		return s.finishLogin(e, client, body.Account, body.Region, outcome.Token)
	}
	flow := s.logins.add(pendingLogin{user: e.Auth.Id, account: body.Account, region: body.Region, tfaKey: outcome.TFAKey})
	step := "code_required"
	if outcome.TFAKey != "" {
		step = "tfa_required"
	}
	return e.JSON(http.StatusOK, result{"result": step, "flow": flow})
}

func (s *Server) bambuVerify(e *core.RequestEvent) error {
	const expected = "a flow and a code"
	var body struct {
		Flow string `json:"flow"`
		Code string `json:"code"`
	}
	if err := decode(e, &body, expected); err != nil {
		return err
	}
	code := strings.TrimSpace(body.Code)
	if code == "" {
		return invalid(expected)
	}
	login, ok := s.logins.get(body.Flow, e.Auth.Id)
	if !ok {
		return fail(http.StatusConflict, "no_pending_login", "This sign-in has expired. Start again.")
	}
	client, ctx := s.cloud(login.region), e.Request.Context()
	var token string
	var err error
	if login.tfaKey != "" {
		token, err = client.LoginWithTFA(ctx, login.tfaKey, code)
	} else {
		token, err = client.LoginWithCode(ctx, login.account, code)
	}
	if err != nil {
		return cloudError(err)
	}
	if err := s.finishLogin(e, client, login.account, login.region, token); err != nil {
		return err
	}
	s.logins.remove(body.Flow)
	return nil
}

func (s *Server) finishLogin(e *core.RequestEvent, client *cloud.Client, account string, region cloud.Region, token string) error {
	ctx := e.Request.Context()
	username, err := client.MQTTUsername(ctx, token)
	if err != nil {
		return cloudError(err)
	}
	id, err := s.store.SaveAccount(store.Account{
		Account: account, Region: region, MQTTUsername: username, Token: token, Expires: cloud.TokenExpiry(token, time.Now()),
	})
	if err != nil {
		return internal(err)
	}
	// The login itself worked. Printers can still be added by hand if this
	// list fails.
	if devices, err := client.Devices(ctx, token); err == nil {
		for _, device := range devices {
			known, err := s.app.CountRecords(store.Printers, dbx.HashExp{"serial": device.Serial})
			if err != nil {
				return internal(err)
			}
			if known > 0 || len(devices) == 1 {
				if _, err := s.store.SavePrinter(id, device); err != nil {
					return internal(err)
				}
			}
		}
	}
	return e.JSON(http.StatusOK, result{"result": "authenticated", "account_id": id})
}

func (s *Server) bambuAccounts(e *core.RequestEvent) error {
	accounts, err := s.store.Accounts()
	if err != nil {
		return internal(err)
	}
	out := []result{}
	for _, a := range accounts {
		item := result{"id": a.ID, "account": a.Account, "region": a.Region, "expires_at": a.Expires, "signing_expires_at": nil}
		if c, _, err := s.store.Credentials(a.ID); err == nil && c != nil {
			item["signing_expires_at"] = c.NotAfter
		}
		out = append(out, item)
	}
	return e.JSON(http.StatusOK, result{"accounts": out})
}

func (s *Server) devices(e *core.RequestEvent) (store.Account, []cloud.Device, error) {
	account, err := s.store.Account(e.Request.PathValue("id"))
	if err != nil {
		return account, nil, fail(http.StatusNotFound, "unknown_account", "This Bambu account does not exist.")
	}
	devices, err := s.cloud(account.Region).Devices(e.Request.Context(), account.Token)
	if errors.Is(err, cloud.ErrInvalidCredentials) {
		return account, nil, fail(http.StatusConflict, "account_expired", "The Bambu Lab sign-in has expired. Sign in again.")
	} else if err != nil {
		return account, nil, cloudError(err)
	}
	return account, devices, nil
}

func (s *Server) bambuDevices(e *core.RequestEvent) error {
	_, devices, err := s.devices(e)
	if err != nil {
		return err
	}
	out := []result{}
	for _, d := range devices {
		known, err := s.app.CountRecords(store.Printers, dbx.HashExp{"serial": d.Serial})
		if err != nil {
			return internal(err)
		}
		out = append(out, result{"serial": d.Serial, "name": d.Name, "model": d.Model, "online": d.Online, "added": known > 0})
	}
	return e.JSON(http.StatusOK, result{"devices": out})
}

func (s *Server) bambuAddPrinter(e *core.RequestEvent) error {
	var body struct {
		Serial string `json:"serial"`
	}
	if err := decode(e, &body, "a serial"); err != nil {
		return err
	}
	account, devices, err := s.devices(e)
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.Serial != body.Serial {
			continue
		}
		record, err := s.store.SavePrinter(account.ID, d)
		if err != nil {
			return internal(err)
		}
		return e.JSON(http.StatusOK, result{"id": record.Id})
	}
	return fail(http.StatusNotFound, "unknown_device", "This account has no such printer.")
}

func (s *Server) bambuRenewSigning(e *core.RequestEvent) error {
	id := e.Request.PathValue("id")
	if _, err := s.store.Account(id); err != nil {
		return fail(http.StatusNotFound, "unknown_account", "This Bambu account does not exist.")
	}
	expires, err := s.manager.RenewSigning(e.Request.Context(), id)
	if err != nil {
		// These messages are written to be shown and hold no secrets.
		return fail(http.StatusBadGateway, "signing_failed", "Could not renew the signing keys: "+err.Error()+".")
	}
	return e.JSON(http.StatusOK, result{"expires_at": expires})
}
