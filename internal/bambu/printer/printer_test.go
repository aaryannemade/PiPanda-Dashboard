package printer

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/signing"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/status"
	"git.hellish.dev/adg/pipanda-dashboard/internal/fake"
)

func testSigner(t *testing.T) (*signing.Signer, *rsa.PublicKey) {
	t.Helper()
	raw, err := os.ReadFile("../testdata/test-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := signing.NewSigner(signing.Credentials{
		Cert: "-----BEGIN CERTIFICATE-----\n", CRL: "-----BEGIN X509 CRL-----\n", CertID: "1CN=test", Key: string(raw),
	})
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return signer, &key.(*rsa.PrivateKey).PublicKey
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

type rig struct {
	broker  *fake.Broker
	printer *fake.Printer
	session *Session
	done    chan error
	stop    context.CancelFunc
}

func start(t *testing.T, signer *signing.Signer, setup func(*fake.Printer)) *rig {
	t.Helper()
	broker, err := fake.NewBroker("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.Close)
	p, err := broker.Add("S1", "bblp", "code")
	if err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		setup(p)
	}
	r := &rig{broker: broker, printer: p}
	r.session = New(Config{Serial: "S1", Broker: LANBroker(broker.Address), Username: "bblp", Password: "code", UserID: "42", Insecure: true}, signer)
	r.run(t)
	return r
}

func (r *rig) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r.stop, r.done = cancel, make(chan error, 1)
	go func(done chan error) { done <- r.session.Run(ctx) }(r.done)
	t.Cleanup(cancel)
	eventually(t, "the printer to be online", r.session.Online)
}

func (r *rig) dashboard(t *testing.T) *status.Dashboard {
	t.Helper()
	raw, err := r.session.Dashboard(status.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	var d status.Dashboard
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return &d
}

func TestStatusAndLight(t *testing.T) {
	r := start(t, nil, nil)
	if on := r.dashboard(t).Controls.Light.On; on == nil || *on {
		t.Fatalf("light = %v, want off", on)
	}
	if err := r.session.Light("on"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the light", func() bool { return *r.dashboard(t).Controls.Light.On })
	if err := r.session.Light("strobe"); !errors.Is(err, ErrInvalidValue) {
		t.Fatal(err)
	}
	if n := r.printer.Count("app_cert_install"); n != 0 {
		t.Fatalf("installed a certificate without having one (%d)", n)
	}
}

func TestSignedCommands(t *testing.T) {
	signer, public := testSigner(t)
	r := start(t, signer, func(p *fake.Printer) { p.Key = public })
	ctx := context.Background()
	for _, run := range []func() error{
		func() error { return r.session.Control(ctx, "pause") },
		func() error { return r.session.Speed(ctx, "sport") },
		func() error { return r.session.Temperature(ctx, "nozzle", 220) },
		func() error { return r.session.Temperature(ctx, "bed", 0) },
		func() error { return r.session.Fan(ctx, "aux", 50) },
	} {
		if err := run(); err != nil {
			t.Fatal(err)
		}
	}
	var got [][3]string
	for _, c := range r.printer.Received() {
		if c[0] == "print" {
			got = append(got, c)
		}
	}
	want := [][3]string{
		{"print", "pause", ""}, {"print", "print_speed", "3"},
		{"print", "gcode_line", "M104 S220\n"}, {"print", "gcode_line", "M140 S0\n"}, {"print", "gcode_line", "M106 P2 S128\n"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if first := r.printer.Received()[0]; first[1] != "app_cert_install" {
		t.Fatalf("first command was %v", first)
	}
}

func TestLimits(t *testing.T) {
	signer, _ := testSigner(t)
	r := start(t, signer, nil)
	ctx := context.Background()
	for _, err := range []error{
		r.session.Temperature(ctx, "nozzle", 301), r.session.Temperature(ctx, "bed", 101), r.session.Temperature(ctx, "bed", -1),
		r.session.Temperature(ctx, "chamber", 40), r.session.Fan(ctx, "part", 101), r.session.Fan(ctx, "heatbreak", 1),
		r.session.Speed(ctx, "turbo"), r.session.Control(ctx, "start"),
	} {
		if !errors.Is(err, ErrInvalidValue) {
			t.Errorf("err = %v", err)
		}
	}
	for _, c := range r.printer.Received() {
		if c[0] == "print" {
			t.Fatalf("an invalid command was sent: %v", c)
		}
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	r := start(t, nil, nil)
	if err := r.session.Temperature(ctx, "bed", 50); !errors.Is(err, ErrSigningRequired) {
		t.Fatalf("unsigned G-code: %v", err)
	}
	r.printer.SetReply(fake.Reject)
	if err := r.session.Control(ctx, "pause"); !errors.Is(err, ErrRejected) {
		t.Fatalf("rejected: %v", err)
	}
	r.printer.SetReply(fake.RequireSigning)
	if err := r.session.Control(ctx, "pause"); !errors.Is(err, ErrSigningRequired) {
		t.Fatalf("signing required: %v", err)
	}

	signer, _ := testSigner(t)
	r = start(t, signer, func(p *fake.Printer) { p.RefuseCertificate(true) })
	if err := r.session.Control(ctx, "pause"); !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("untrusted certificate: %v", err)
	}
	if r.printer.Count("pause") != 0 {
		t.Fatal("a command was sent before the certificate was trusted")
	}
}

// A lost reply, or one for another command, must end in a timeout and a single
// send: the command may have been carried out.
func TestTimeoutIsNotRetried(t *testing.T) {
	for name, reply := range map[string]fake.Reply{"silent": fake.Silent, "stale sequence": fake.StaleSequence} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := start(t, nil, nil)
			r.printer.SetReply(reply)
			begin := time.Now()
			if err := r.session.Control(context.Background(), "stop"); !errors.Is(err, ErrTimeout) {
				t.Fatal(err)
			}
			if waited := time.Since(begin); waited < ackTimeout {
				t.Fatalf("gave up after %v", waited)
			}
			if n := r.printer.Count("stop"); n != 1 {
				t.Fatalf("sent %d times", n)
			}
		})
	}
}

func TestReconnectKeepsStateAndLimitsPushAll(t *testing.T) {
	signer, public := testSigner(t)
	r := start(t, signer, func(p *fake.Printer) { p.Key = public })
	eventually(t, "the full status", func() bool { return r.dashboard(t).Printer.WifiSignal != nil })

	r.broker.DropClients()
	if err := <-r.done; err == nil {
		t.Fatal("a dropped connection ended without an error")
	}
	if r.session.Online() {
		t.Fatal("still online")
	}
	if err := r.session.Control(context.Background(), "pause"); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	if r.dashboard(t).Printer.WifiSignal == nil {
		t.Fatal("the state was lost")
	}

	// The certificate reply is what brings the session back online here.
	r.run(t)
	if err := r.session.Control(context.Background(), "pause"); err != nil {
		t.Fatal(err)
	}
	if n := r.printer.Count("app_cert_install"); n != 2 {
		t.Errorf("certificate installed %d times, want once per connection", n)
	}
	if n := r.printer.Count("pushall"); n != 1 {
		t.Errorf("full status requested %d times within the limit", n)
	}
}

func TestWrongPassword(t *testing.T) {
	broker, err := fake.NewBroker("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	if _, err := broker.Add("S1", "bblp", "code"); err != nil {
		t.Fatal(err)
	}
	config := Config{Serial: "S1", Broker: LANBroker(broker.Address), Username: "bblp", Password: "wrong", Insecure: true}
	if err := New(config, nil).Run(context.Background()); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("err = %v", err)
	}
	// Only LAN sessions may skip certificate verification.
	config.Password, config.Insecure = "code", false
	if err := New(config, nil).Run(context.Background()); err == nil || errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("a self-signed certificate was accepted: %v", err)
	}
}

func TestLANBroker(t *testing.T) {
	for host, want := range map[string]string{
		"192.168.1.5": "ssl://192.168.1.5:8883", "p1s.local:1883": "ssl://p1s.local:1883",
		"fe80::1": "ssl://[fe80::1]:8883", "[fe80::1]": "ssl://[fe80::1]:8883",
	} {
		if got := LANBroker(host); got != want {
			t.Errorf("LANBroker(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestSequenceAndPushDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{}, nil)
		s.sequence = 29999
		if n := s.next(); n != 20000 {
			t.Fatalf("sequence wrapped to %d", n)
		}
		if d := s.pushDelay(); d != 0 {
			t.Fatalf("first request delayed by %v", d)
		}
		s.lastPush = time.Now()
		time.Sleep(time.Minute)
		if d := s.pushDelay(); d != PushAllInterval-time.Minute {
			t.Fatalf("delay is %v", d)
		}
	})
}
