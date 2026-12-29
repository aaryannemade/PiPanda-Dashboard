package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/fake"
	"git.hellish.dev/adg/pipanda-dashboard/internal/manager"
	"git.hellish.dev/adg/pipanda-dashboard/internal/secret"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
	_ "git.hellish.dev/adg/pipanda-dashboard/migrations"
)

type env struct {
	t        *testing.T
	app      core.App
	store    *store.Store
	manager  *manager.Manager
	url      string
	broker   *fake.Broker
	cloud    *fake.Cloud
	printers []*fake.Printer
	admin    *client
	member   *client
	guest    *client
}

type client struct {
	env   *env
	token string
	http  *http.Client
	user  *core.Record
}

// setup starts the whole backend on an empty database, with n printers in the
// simulated cloud.
func setup(t *testing.T, n int) *env {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e := &env{t: t}
	var err error
	e.broker, err = fake.NewBroker("127.0.0.1:0", false)
	must(err)
	t.Cleanup(e.broker.Close)
	var devices []fake.Device
	for i := range n {
		serial := fmt.Sprintf("S%d", i+1)
		p, err := e.broker.Add(serial, fake.Username, fake.Token)
		must(err)
		e.printers = append(e.printers, p)
		devices = append(devices, fake.Device{Serial: serial, Name: "Panda " + serial, Model: "P1S", AccessCode: "code-" + serial})
	}
	e.cloud, err = fake.NewCloud(e.broker, devices...)
	must(err)
	t.Cleanup(e.cloud.Close)
	for _, p := range e.printers {
		p.Key = &e.cloud.Key.PublicKey
	}

	dir := t.TempDir()
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: dir})
	must(app.Bootstrap())
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	must(app.RunAllMigrations())
	app.Settings().RateLimits.Enabled = false
	box, err := secret.Load(filepath.Join(dir, "secret.key"))
	must(err)
	e.app, e.store = app, store.New(app, box)
	e.manager = manager.New(e.store, e.cloud.Endpoints)
	server := New(e.store, e.manager)

	camera := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("the media cookie reached go2rtc")
		}
		_, _ = fmt.Fprintf(w, "camera %s host=%s", r.URL.RequestURI(), r.Host)
	}))
	t.Cleanup(camera.Close)
	cameraURL, _ := url.Parse(camera.URL)

	router, err := apis.NewRouter(app)
	must(err)
	server.Bind(router, fstest.MapFS{
		"index.html": {Data: []byte("<title>app</title>")}, "assets/a.js": {Data: []byte("js")},
	}, cameraURL)
	mux, err := router.BuildMux()
	must(err)
	listener := httptest.NewServer(mux)
	t.Cleanup(listener.Close)
	e.url = listener.URL

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.manager.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	e.guest = &client{env: e, http: &http.Client{}}
	e.admin, e.member = e.user("admin"), e.user("member")
	return e
}

func (e *env) user(role string) *client {
	e.t.Helper()
	collection, err := e.app.FindCollectionByNameOrId("users")
	if err != nil {
		e.t.Fatal(err)
	}
	r := core.NewRecord(collection)
	r.Load(map[string]any{"email": role + "@example.com", "password": "password123", "role": role})
	if err := e.app.Save(r); err != nil {
		e.t.Fatal(err)
	}
	token, err := r.NewAuthToken()
	if err != nil {
		e.t.Fatal(err)
	}
	return &client{env: e, token: token, http: &http.Client{}, user: r}
}

type object = map[string]any

type response struct {
	status int
	header http.Header
	raw    string
	json   object
}

func (r response) code() string {
	data, _ := r.json["data"].(object)
	code, _ := data["code"].(string)
	return code
}

func (c *client) do(method, path string, body any) response {
	c.env.t.Helper()
	var payload io.Reader
	if raw, ok := body.(string); ok {
		payload = strings.NewReader(raw)
	} else if body != nil {
		data, _ := json.Marshal(body)
		payload = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, c.env.url+path, payload)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.env.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := response{status: res.StatusCode, header: res.Header, raw: string(raw)}
	_ = json.Unmarshal(raw, &out.json)
	return out
}

func (c *client) want(status int, method, path string, body any) response {
	c.env.t.Helper()
	r := c.do(method, path, body)
	if r.status != status {
		c.env.t.Fatalf("%s %s = %d %s, want %d", method, path, r.status, r.raw, status)
	}
	return r
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func dig(v any, path ...string) any {
	for _, key := range path {
		m, _ := v.(object)
		v = m[key]
	}
	return v
}

// connect signs in to Bambu and waits until signed controls work.
func (e *env) connect() (account, printer string) {
	e.t.Helper()
	r := e.admin.want(200, "POST", "/api/v1/bambu/login", object{"account": "me@example.com", "password": fake.Password, "region": "global"})
	account = r.json["account_id"].(string)
	eventually(e.t, "a signed, online printer", func() bool {
		records, _ := e.app.FindAllRecords("printers")
		if len(records) == 0 {
			return false
		}
		printer = records[0].Id
		d := e.member.do("GET", "/api/v1/printers/"+printer+"/dashboard", nil)
		return dig(d.json, "printer", "online") == true && dig(d.json, "capabilities", "temperature_control") == true
	})
	return account, printer
}

func TestPermissions(t *testing.T) {
	e := setup(t, 1)
	account, printer := e.connect()

	if r := e.guest.want(200, "GET", "/api/v1/health", nil); r.json["setup_required"] != false {
		t.Errorf("health: %s", r.raw)
	}
	base := "/api/v1/printers/" + printer
	signedIn := [][2]string{
		{"POST", "/api/v1/media-session"}, {"GET", base + "/dashboard"}, {"GET", base + "/state"}, {"POST", base + "/light"},
		{"POST", base + "/print"}, {"POST", base + "/speed"}, {"POST", base + "/temperature"}, {"POST", base + "/fan"},
		{"GET", "/api/v1/homeassistant/entities"}, {"POST", "/api/v1/homeassistant/control"},
		{"GET", "/api/v1/makerworld/models"}, {"GET", "/api/v1/makerworld/models/1"},
	}
	adminOnly := [][2]string{
		{"POST", "/api/v1/bambu/login"}, {"POST", "/api/v1/bambu/verify"}, {"GET", "/api/v1/bambu/accounts"},
		{"GET", "/api/v1/bambu/accounts/" + account + "/devices"}, {"POST", "/api/v1/bambu/accounts/" + account + "/printers"},
		{"POST", "/api/v1/bambu/accounts/" + account + "/signing"},
	}
	for _, route := range append(slices.Clone(signedIn), adminOnly...) {
		if r := e.guest.do(route[0], route[1], nil); r.status != 401 {
			t.Errorf("guest %s %s = %d", route[0], route[1], r.status)
		}
	}
	for _, route := range adminOnly {
		if r := e.member.do(route[0], route[1], nil); r.status != 403 || r.code() != "admin_required" {
			t.Errorf("member %s %s = %d %s", route[0], route[1], r.status, r.raw)
		}
	}
	for _, path := range []string{base + "/thumbnail", "/camera/stream.html"} {
		// The Authorization header alone is not enough here.
		for _, c := range []*client{e.guest, e.member} {
			if r := c.do("GET", path, nil); r.status != 401 {
				t.Errorf("%s = %d without a cookie", path, r.status)
			}
		}
	}
}

func TestOAuthSignIn(t *testing.T) {
	e := setup(t, 0)
	provider := fake.NewOIDC(nil)
	t.Cleanup(provider.Close)
	const users = "/api/collections/users"
	signIn := func(status int, claims object) response {
		t.Helper()
		provider.SignInAs(claims)
		return e.guest.want(status, "POST", users+"/auth-with-oauth2", object{
			"provider": "oidc", "code": "oidc-code", "codeVerifier": "v", "redirectURL": e.url + "/api/oauth2-redirect",
			"createData": object{"role": "admin", "email": "forged@example.com", "password": "password789", "passwordConfirm": "password789"},
		})
	}
	claims := func(id, email string, groups ...string) object {
		return object{"sub": id, "email": email, "email_verified": true, "name": "New", "picture": "https://x.invalid/a.png", "groups": groups}
	}
	password := func(status int, email, password string) {
		t.Helper()
		e.guest.want(status, "POST", users+"/auth-with-password", object{"identity": email, "password": password})
	}

	signIn(403, claims("new", "new@example.com"))
	e.superuser().want(200, "PATCH", users, object{"oauth2": provider.Settings()})

	// The provider's user gets an account; what the browser asked for is ignored.
	r := signIn(200, claims("new", "new@example.com", "family"))
	id := dig(r.json, "record", "id")
	if dig(r.json, "record", "role") != "member" || dig(r.json, "record", "email") != "new@example.com" {
		t.Errorf("new user: %s", r.raw)
	}
	password(400, "new@example.com", "password789")

	// Each sign-in applies the groups. Without that claim the role stays.
	noGroups := claims("new", "new@example.com")
	delete(noGroups, "groups")
	for _, step := range []struct {
		claims object
		role   string
	}{
		{claims("new", "new@example.com", "family", "pipanda-admins"), "admin"},
		{noGroups, "admin"},
		{claims("new", "new@example.com", "family"), "member"},
	} {
		r := signIn(200, step.claims)
		if dig(r.json, "record", "role") != step.role || dig(r.json, "record", "id") != id {
			t.Errorf("%v: %s", step.claims["groups"], r.raw)
		}
	}

	// An existing account is linked by email and keeps its password.
	r = signIn(200, claims("boss", "admin@example.com", "pipanda-admins"))
	if dig(r.json, "record", "id") != e.admin.user.Id || dig(r.json, "record", "role") != "admin" {
		t.Errorf("existing user: %s", r.raw)
	}
	password(200, "admin@example.com", "password123")

	unverified := claims("other", "member@example.com", "pipanda-admins")
	unverified["email_verified"] = false
	if r := signIn(403, unverified); r.code() != "email_not_verified" {
		t.Errorf("unverified email: %s", r.raw)
	}
	if n, _ := e.app.CountRecords("users"); n != 3 {
		t.Errorf("%d users, want 3", n)
	}
}

func TestRecordRules(t *testing.T) {
	e := setup(t, 1)
	account, printer := e.connect()
	records := func(collection, id string) string {
		path := "/api/collections/" + collection + "/records"
		if id != "" {
			path += "/" + id
		}
		return path
	}

	// Accounts are managed by superusers only; everyone else reads their own.
	newUser := object{"email": "x@example.com", "password": "password123", "passwordConfirm": "password123", "role": "admin"}
	for _, c := range []*client{e.guest, e.member, e.admin} {
		c.want(400, "POST", records("users", ""), newUser)
	}
	if n, _ := e.app.CountRecords("users"); n != 2 {
		t.Fatalf("there are %d users after rejected sign-ups", n)
	}
	for _, c := range []*client{e.member, e.admin} {
		if r := c.want(200, "GET", records("users", ""), nil); r.json["totalItems"] != 1.0 {
			t.Errorf("%s lists %v users", c.user.Email(), r.json["totalItems"])
		}
		for _, id := range []string{e.member.user.Id, e.admin.user.Id} {
			c.want(403, "PATCH", records("users", id), object{"role": "admin"})
			c.want(403, "DELETE", records("users", id), nil)
		}
	}
	super := e.superuser()
	created := super.want(200, "POST", records("users", ""), newUser).json["id"].(string)
	super.want(200, "PATCH", records("users", created), object{"role": "member", "password": "password456", "passwordConfirm": "password456"})
	super.want(204, "DELETE", records("users", created), nil)

	// Everyone sees every printer; secrets stay hidden.
	for _, c := range []*client{e.member, e.admin} {
		r := c.want(200, "GET", records("printers", ""), nil)
		if r.json["totalItems"] != 1.0 || strings.Contains(r.raw, "access_code") || strings.Contains(r.raw, "enc1:") {
			t.Errorf("printers: %s", r.raw)
		}
	}
	if r := e.guest.want(200, "GET", records("printers", ""), nil); r.json["totalItems"] != 0.0 {
		t.Error("a guest sees printers")
	}
	e.member.want(404, "PATCH", records("printers", printer), object{"name": "x"})
	e.admin.want(200, "PATCH", records("printers", printer), object{"name": "Workshop"})
	e.admin.want(404, "PATCH", records("printers", printer), object{"serial": "S9"})
	e.admin.want(400, "PATCH", records("printers", printer), object{"transport": "lan"})
	e.admin.want(400, "PATCH", records("printers", printer), object{"host": "x/#"})
	eventually(t, "the new name", func() bool {
		return dig(e.member.do("GET", "/api/v1/printers/"+printer+"/dashboard", nil).json, "printer", "name") == "Workshop"
	})

	if r := e.admin.want(200, "GET", records("bambu_accounts", account), nil); strings.Contains(r.raw, "token") || strings.Contains(r.raw, fake.Username) {
		t.Errorf("account: %s", r.raw)
	}
	for _, collection := range []string{"signing_credentials", "home_assistant", "home_assistant_entities"} {
		for _, c := range []*client{e.member, e.admin} {
			if r := c.do("GET", records(collection, ""), nil); r.status != 403 {
				t.Errorf("%s = %d", collection, r.status)
			}
		}
	}

	// Secrets are encrypted in the database.
	for table, column := range map[string]string{"bambu_accounts": "access_token", "printers": "access_code", "signing_credentials": "private_key"} {
		var value string
		if err := e.app.DB().Select(column).From(table).Row(&value); err != nil || !secret.Sealed(value) {
			t.Errorf("%s.%s is stored as %.20q (%v)", table, column, value, err)
		}
	}

	// Removing the account removes its printers and ends their sessions.
	e.member.want(404, "DELETE", records("bambu_accounts", account), nil)
	e.admin.want(204, "DELETE", records("bambu_accounts", account), nil)
	eventually(t, "the session to end", func() bool { return e.manager.Session(printer) == nil })
}

func TestControls(t *testing.T) {
	e := setup(t, 1)
	_, printer := e.connect()
	base := "/api/v1/printers/" + printer
	dashboard := func(path ...string) any { return dig(e.member.do("GET", base+"/dashboard", nil).json, path...) }

	for _, c := range []struct {
		route string
		body  object
		path  []string
		want  any
	}{
		{"light", object{"mode": "on"}, []string{"controls", "light", "on"}, true},
		{"print", object{"action": "pause"}, []string{"printer", "state"}, "PAUSE"},
		{"speed", object{"level": "silent"}, []string{"controls", "print", "speed_level"}, "silent"},
		{"temperature", object{"heater": "bed", "target": 60}, []string{"controls", "temperatures", "bed", "target"}, 60.0},
		{"temperature", object{"heater": "bed", "target": 0}, []string{"controls", "temperatures", "bed", "target"}, 0.0},
		{"fan", object{"fan": "chamber", "percent": 100}, []string{"controls", "fans", "chamber_percent"}, 100.0},
	} {
		e.member.want(202, "POST", base+"/"+c.route, c.body)
		eventually(t, c.route, func() bool { return dashboard(c.path...) == c.want })
	}

	before := len(e.printers[0].Received())
	for route, bodies := range map[string][]string{
		"light":       {`{}`, `{"mode":"strobe"}`, `{"on":true}`},
		"print":       {`{"action":"start"}`, `{}`, `[]`},
		"speed":       {`{"level":"turbo"}`, `{"level":2}`},
		"temperature": {`{}`, `{"heater":"bed"}`, `{"heater":"nozzle","target":301}`, `{"heater":"bed","target":101}`, `{"heater":"bed","target":-1}`, `{"heater":"bed","target":1.5}`, `{"heater":"bed","target":"60\nG28"}`, `{"heater":"bed","target":60,"gcode":"G28"}`, `{"heater":"bed","target":60}{}`},
		"fan":         {`{"fan":"part"}`, `{"fan":"heatbreak","percent":1}`, `{"fan":"aux","percent":101}`, `{"fan":"aux","percent":0.5}`},
	} {
		for _, body := range bodies {
			if r := e.member.do("POST", base+"/"+route, body); r.status != 422 || r.code() != "invalid_body" {
				t.Errorf("%s %s = %d %s", route, body, r.status, r.raw)
			}
		}
	}
	e.member.want(413, "POST", base+"/light", `{"mode":"`+strings.Repeat("x", bodyLimit)+`"}`)
	if after := len(e.printers[0].Received()); after != before {
		t.Errorf("%d invalid commands reached the printer", after-before)
	}

	e.printers[0].SetReply(fake.Reject)
	if r := e.member.want(409, "POST", base+"/print", object{"action": "resume"}); r.code() != "command_rejected" {
		t.Error(r.raw)
	}
	if r := e.member.want(404, "POST", "/api/v1/printers/nope/light", object{"mode": "on"}); r.code() != "unknown_printer" {
		t.Error(r.raw)
	}
	if r := e.member.want(200, "GET", base+"/state", nil); r.json["wifi_signal"] != "-48dBm" {
		t.Error(r.raw)
	}
	e.printers[0].Key = &rsa.PublicKey{N: e.cloud.Key.N, E: 3}
	e.printers[0].SetReply(fake.Accept)
	if r := e.member.want(409, "POST", base+"/print", object{"action": "resume"}); r.code() != "signature_rejected" {
		t.Error(r.raw)
	}
}

type stream struct {
	id     string
	events chan [2]string
}

func (c *client) listen() *stream {
	c.env.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c.env.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", c.env.url+"/api/realtime", nil)
	res, err := c.http.Do(req)
	if err != nil {
		c.env.t.Fatal(err)
	}
	s := &stream{events: make(chan [2]string, 100)}
	go func() {
		defer res.Body.Close()
		defer close(s.events)
		scanner := bufio.NewScanner(res.Body)
		scanner.Buffer(nil, 1<<20)
		var name string
		for scanner.Scan() {
			if v, ok := strings.CutPrefix(scanner.Text(), "event:"); ok {
				name = v
			} else if v, ok := strings.CutPrefix(scanner.Text(), "data:"); ok {
				s.events <- [2]string{name, v}
			}
		}
	}()
	var hello struct{ ClientID string }
	_ = json.Unmarshal([]byte((<-s.events)[1]), &hello)
	s.id = hello.ClientID
	return s
}

func TestRealtime(t *testing.T) {
	e := setup(t, 1)
	_, printer := e.connect()
	topic := "live/" + printer
	subscribe := func(c *client, s *stream) response {
		return c.do("POST", "/api/realtime", object{"clientId": s.id, "subscriptions": []string{topic}})
	}

	outsider := e.guest.listen()
	if r := subscribe(e.guest, outsider); r.status != 401 {
		t.Fatalf("a guest subscribed: %d", r.status)
	}

	s := e.member.listen()
	if r := subscribe(e.member, s); r.status != 204 {
		t.Fatalf("subscribe: %d %s", r.status, r.raw)
	}
	next := func() object {
		t.Helper()
		select {
		case event := <-s.events:
			var body object
			if event[0] != topic || json.Unmarshal([]byte(event[1]), &body) != nil {
				t.Fatalf("event %q", event)
			}
			return body
		case <-time.After(5 * time.Second):
			t.Fatal("no live update")
			return nil
		}
	}
	// The current state arrives without waiting for a change.
	if dig(next(), "printer", "id") != printer {
		t.Fatal("wrong first update")
	}

	begin, updates := time.Now(), 0
	go func() {
		for i := range 100 {
			e.printers[0].Report(object{"mc_percent": i + 1})
			time.Sleep(10 * time.Millisecond)
		}
	}()
	for dig(next(), "job", "progress_percent") != 100.0 {
		updates++
	}
	if limit := int(time.Since(begin)/(500*time.Millisecond)) + 2; updates > limit {
		t.Errorf("%d updates in %v", updates, time.Since(begin))
	}
	if len(outsider.events) != 0 {
		t.Error("a guest received live data")
	}

	// A new password signs the old sessions out of live updates too.
	e.member.user.SetPassword("password789")
	if err := e.app.Save(e.member.user); err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	for len(s.events) > 0 {
		<-s.events
	}
	e.printers[0].Report(object{"mc_percent": 7})
	select {
	case event := <-s.events:
		t.Errorf("update after a password change: %.60s", event[1])
	case <-time.After(1500 * time.Millisecond):
	}
}

func TestMedia(t *testing.T) {
	e := setup(t, 1)
	_, printer := e.connect()
	r := e.member.want(200, "POST", "/api/v1/media-session", nil)
	cookie, err := http.ParseSetCookie(r.header.Get("Set-Cookie"))
	if err != nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %q", r.header.Get("Set-Cookie"))
	}
	get := func(path, token string) response {
		req, _ := http.NewRequest("GET", e.url+path, nil)
		req.AddCookie(&http.Cookie{Name: mediaCookie, Value: token})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return response{status: res.StatusCode, header: res.Header, raw: string(raw)}
	}
	// The cookie is not a sign-in, and a sign-in is not the cookie.
	if r := (&client{env: e, token: cookie.Value, http: http.DefaultClient}).do("GET", "/api/v1/homeassistant/entities", nil); r.status != 401 {
		t.Errorf("the media token works as a sign-in: %d", r.status)
	}
	if r := get("/camera/stream.html", e.member.token); r.status != 401 {
		t.Errorf("an auth token works as the media cookie: %d", r.status)
	}

	host := strings.TrimPrefix(e.url, "http://")
	if r := get("/camera/stream.html?src=p1s", cookie.Value); r.raw != "camera /stream.html host="+host {
		t.Errorf("player: %d %s", r.status, r.raw)
	}
	if r := get("/camera/api/ws?src=p1s&dst=x", cookie.Value); r.raw != "camera /api/ws?src=p1s host="+host {
		t.Errorf("signalling: %d %s", r.status, r.raw)
	}
	for _, path := range []string{"api/config", "api/streams", "api", "", "index.html", "api/ws?src=exec:id", "api/ws", "api/ws/../config", "%2e%2e/api/config"} {
		if r := get("/camera/"+path, cookie.Value); r.status == 200 && strings.Contains(r.raw, "camera ") {
			t.Errorf("/camera/%s reached go2rtc: %s", path, r.raw)
		}
	}

	path := "/api/v1/printers/" + printer + "/thumbnail"
	if r := get(path, cookie.Value); r.status != 404 {
		t.Errorf("thumbnail without a job = %d", r.status)
	}
	e.printers[0].Report(object{"subtask_name": "Benchy", "gcode_state": "RUNNING"})
	var job object
	eventually(t, "the thumbnail", func() bool {
		job, _ = e.member.do("GET", "/api/v1/printers/"+printer+"/dashboard", nil).json["job"].(object)
		return job["thumbnail_url"] != nil
	})
	if job["profile"] != "Snail" {
		t.Errorf("job %v", job)
	}
	r = get(job["thumbnail_url"].(string), cookie.Value)
	if r.status != 200 || r.header.Get("Content-Type") != "image/png" || !strings.HasPrefix(r.raw, "\x89PNG") {
		t.Errorf("thumbnail: %d %v", r.status, r.header)
	}

	// Until the cloud lists the new print, there is no image rather than the
	// previous one.
	e.printers[0].Report(object{"subtask_name": "Vase"})
	calls := e.cloud.Calls("/v1/user-service/my/tasks")
	eventually(t, "a history lookup", func() bool { return e.cloud.Calls("/v1/user-service/my/tasks") > calls })
	job = e.member.do("GET", "/api/v1/printers/"+printer+"/dashboard", nil).json["job"].(object)
	if job["name"] != "Vase" || job["thumbnail_url"] != nil {
		t.Errorf("job %v shows the previous plate", job)
	}
}

func TestBambuLogin(t *testing.T) {
	e := setup(t, 2)
	login := func(account, password string, codeLogin bool) response {
		return e.admin.do("POST", "/api/v1/bambu/login", object{"account": account, "password": password, "region": "global", "code_login": codeLogin})
	}
	if r := login("me@example.com", "wrong", false); r.status != 422 || r.code() != "invalid_credentials" {
		t.Errorf("wrong password: %d %s", r.status, r.raw)
	}
	for _, body := range []string{`{"account":"","password":"x"}`, `{"account":"a@b.c"}`, `{"account":"a@b.c","password":"x","region":"mars"}`} {
		if r := e.admin.do("POST", "/api/v1/bambu/login", body); r.status != 422 {
			t.Errorf("%s = %d", body, r.status)
		}
	}

	const sent = "/v1/user-service/user/sendemail/code"
	r := login("code@example.com", fake.Password, false)
	if r.json["result"] != "code_required" || e.cloud.Calls(sent) != 0 {
		t.Fatalf("code login: %s, %d extra codes", r.raw, e.cloud.Calls(sent))
	}
	verify := func(c *client, code string) response {
		return c.do("POST", "/api/v1/bambu/verify", object{"flow": r.json["flow"], "code": code})
	}
	if r := verify(e.admin, "000000"); r.code() != "code_incorrect" {
		t.Errorf("wrong code: %s", r.raw)
	}
	if r := verify(e.admin, " "+fake.Code+" "); r.status != 200 || r.json["result"] != "authenticated" {
		t.Fatalf("right code: %s", r.raw)
	}
	if r := verify(e.admin, fake.Code); r.code() != "no_pending_login" {
		t.Errorf("reused flow: %s", r.raw)
	}

	r = login("tfa@example.com", fake.Password, false)
	if r.json["result"] != "tfa_required" || verify(e.admin, fake.Code).status != 200 {
		t.Errorf("authenticator login: %s", r.raw)
	}
	r = login("me@example.com", "", true)
	if r.json["result"] != "code_required" || e.cloud.Calls(sent) != 1 {
		t.Errorf("emailed code: %s", r.raw)
	}

	// With several printers on the account, the admin picks.
	if n, _ := e.app.CountRecords("printers"); n != 0 {
		t.Fatalf("%d printers were added", n)
	}
	account := e.admin.want(200, "GET", "/api/v1/bambu/accounts", nil).json["accounts"].([]any)[0].(object)["id"].(string)
	base := "/api/v1/bambu/accounts/" + account
	first := e.admin.want(200, "POST", base+"/printers", object{"serial": "S1"}).json["id"].(string)
	second := e.admin.want(200, "POST", base+"/printers", object{"serial": "S2"}).json["id"].(string)
	e.admin.want(404, "POST", base+"/printers", object{"serial": "S3"})
	devices := e.admin.want(200, "GET", base+"/devices", nil)
	if strings.Count(devices.raw, `"added":true`) != 2 || strings.Contains(devices.raw, "code-S1") {
		t.Errorf("devices: %s", devices.raw)
	}

	// Both run at once, and one failing leaves the other alone.
	eventually(t, "both printers", func() bool {
		a, b := e.manager.Session(first), e.manager.Session(second)
		return a != nil && b != nil && a.Online() && b.Online()
	})
	for i, id := range []string{first, second} {
		e.member.want(202, "POST", "/api/v1/printers/"+id+"/light", object{"mode": "on"})
		eventually(t, "the light command", func() bool { return e.printers[i].Count("ledctrl") == 1 })
	}
	if r := e.admin.want(200, "POST", base+"/signing", nil); r.json["expires_at"] == nil {
		t.Error(r.raw)
	}
}

func TestReconnects(t *testing.T) {
	e := setup(t, 1)
	_, printer := e.connect()
	e.broker.DropClients()
	eventually(t, "the drop", func() bool { return !e.manager.Session(printer).Online() })
	if r := e.member.want(503, "POST", "/api/v1/printers/"+printer+"/light", object{"mode": "on"}); r.code() != "printer_offline" {
		t.Error(r.raw)
	}
	eventually(t, "the reconnect", func() bool { return e.manager.Session(printer).Online() })
	e.member.want(202, "POST", "/api/v1/printers/"+printer+"/speed", object{"level": "sport"})
	if n := e.printers[0].Count("pushall"); n != 1 {
		t.Errorf("%d full status requests, want 1", n)
	}
}

func TestLANTransport(t *testing.T) {
	e := setup(t, 1)
	_, printer := e.connect()
	lan, err := fake.NewBroker("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lan.Close)
	local, err := lan.Add("S1", "bblp", "code-S1")
	if err != nil {
		t.Fatal(err)
	}
	local.Key = &e.cloud.Key.PublicKey
	e.admin.want(200, "PATCH", "/api/collections/printers/records/"+printer, object{"transport": "lan", "host": lan.Address})
	eventually(t, "a LAN command", func() bool {
		return e.member.do("POST", "/api/v1/printers/"+printer+"/speed", object{"level": "sport"}).status == 202 && local.Count("print_speed") > 0
	})

	e.admin.want(200, "PATCH", "/api/collections/printers/records/"+printer, object{"enabled": false})
	eventually(t, "the session to end", func() bool { return e.manager.Session(printer) == nil })
	e.member.want(404, "GET", "/api/v1/printers/"+printer+"/dashboard", nil)
}

func (e *env) superuser() *client {
	e.t.Helper()
	collection, err := e.app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		e.t.Fatal(err)
	}
	r := core.NewRecord(collection)
	r.SetEmail("super@example.com")
	r.SetPassword("password123")
	if err := e.app.Save(r); err != nil {
		e.t.Fatal(err)
	}
	token, err := r.NewAuthToken()
	if err != nil {
		e.t.Fatal(err)
	}
	return &client{env: e, token: token, http: &http.Client{}, user: r}
}

func TestHomeAssistant(t *testing.T) {
	e := setup(t, 0)
	super := e.superuser()
	ha, evil := fake.NewHomeAssistant(), fake.NewHomeAssistant()
	t.Cleanup(ha.Close)
	t.Cleanup(evil.Close)
	const (
		path     = "/api/v1/homeassistant"
		instance = "/api/collections/home_assistant/records"
		entities = "/api/collections/home_assistant_entities/records"
	)

	e.member.want(409, "GET", path+"/entities", nil)
	e.admin.want(403, "POST", instance, object{"base_url": ha.URL, "token": fake.HomeAssistantToken})
	for _, c := range []struct {
		field string
		body  object
	}{
		{"token", object{"base_url": ha.URL}},
		{"token", object{"base_url": ha.URL, "token": "wrong"}},
		{"base_url", object{"base_url": "http://127.0.0.1:1", "token": "x"}},
		{"base_url", object{"base_url": "homeassistant.local", "token": "x"}},
	} {
		if r := super.want(400, "POST", instance, c.body); dig(r.json, "data", c.field, "message") == nil {
			t.Errorf("%v: %s", c.body, r.raw)
		}
	}

	r := super.want(200, "POST", instance, object{"base_url": ha.URL + "/lovelace", "token": " " + fake.HomeAssistantToken + "\n"})
	if strings.Contains(r.raw, fake.HomeAssistantToken) || r.json["base_url"] != ha.URL {
		t.Error(r.raw)
	}
	record := instance + "/" + r.json["id"].(string)
	super.want(400, "POST", instance, object{"base_url": ha.URL, "token": fake.HomeAssistantToken})
	// The dashboard sends the encrypted token back when it was not edited.
	super.want(200, "PATCH", record, object{"base_url": ha.URL, "token": r.json["token"]})
	// The stored token never goes to a new address.
	if r := super.want(400, "PATCH", record, object{"base_url": evil.URL}); dig(r.json, "data", "token") == nil {
		t.Error(r.raw)
	}
	super.want(200, "PATCH", record, object{"base_url": evil.URL, "token": fake.HomeAssistantToken})
	super.want(200, "PATCH", record, object{"base_url": ha.URL, "token": fake.HomeAssistantToken})

	for position, body := range []object{
		{"entity_id": "light.desk", "group": "light"}, {"entity_id": "sensor.room", "group": "temperature"}, {"entity_id": "fan.room", "group": "fan"},
	} {
		body["position"] = position
		super.want(200, "POST", entities, body)
	}
	super.want(400, "POST", entities, object{"entity_id": "Desk", "group": "light"})
	super.want(400, "POST", entities, object{"entity_id": "light.desk", "group": "fan"})

	if r := e.member.want(200, "GET", path+"/entities", nil); len(r.json["entities"].([]any)) != 3 || strings.Contains(r.raw, "lock.front") {
		t.Error(r.raw)
	}
	e.member.want(202, "POST", path+"/control", object{"group": "light", "entity_id": "light.desk", "on": true, "percentage": 40})
	if ha.State("light.desk") != "on" {
		t.Error("the reply came before the light was on")
	}
	for code, body := range map[string]object{
		"entity_not_configured": {"group": "light", "entity_id": "lock.front", "on": true},
		"read_only":             {"group": "temperature", "entity_id": "sensor.room", "on": true},
		"missing_action":        {"group": "fan", "entity_id": "fan.room"},
	} {
		if r := e.member.do("POST", path+"/control", body); r.code() != code {
			t.Errorf("%s: %d %s", code, r.status, r.raw)
		}
	}
	super.want(204, "DELETE", record, nil)
	e.member.want(409, "GET", path+"/entities", nil)
}

func TestSite(t *testing.T) {
	e := setup(t, 0)
	for _, path := range []string{"/", "/settings"} {
		if r := e.guest.want(200, "GET", path, nil); r.raw != "<title>app</title>" || r.header.Get("Content-Security-Policy") == "" {
			t.Errorf("%s: %s", path, r.raw)
		}
	}
	if r := e.guest.want(200, "GET", "/assets/a.js", nil); !strings.Contains(r.header.Get("Cache-Control"), "immutable") {
		t.Error("assets are not cached")
	}
	for _, path := range []string{"/assets/old.js", "/api/nope", "/api/v1/nope"} {
		e.guest.want(404, "GET", path, nil)
	}
	if _, err := os.Stat(filepath.Join(e.app.DataDir(), "data.db")); err != nil {
		t.Error(err)
	}
}
