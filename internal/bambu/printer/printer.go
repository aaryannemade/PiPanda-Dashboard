// Package printer is a live MQTT session with one printer.
//
// The cloud broker takes the account's access token and works from anywhere.
// The printer's own broker (LAN) takes its access code and needs no internet.
// The protocol on top is the same.
package printer

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/signing"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/status"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

var (
	ErrOffline         = errors.New("printer is offline")
	ErrNotAuthorized   = errors.New("the broker rejected the credentials")
	ErrSigningRequired = errors.New("printer requires signed commands")
	ErrNotTrusted      = errors.New("printer does not trust the app certificate")
	ErrBadSignature    = errors.New("printer rejected the command signature")
	ErrRejected        = errors.New("printer rejected the command")
	// ErrTimeout means the outcome is unknown. Never retry automatically: the
	// command may have been carried out.
	ErrTimeout      = errors.New("no acknowledgement from the printer")
	ErrInvalidValue = errors.New("value outside the printer's limits")
)

const (
	ackTimeout     = 8 * time.Second
	networkTimeout = 10 * time.Second
	// staleAfter is how long a printer may stay silent and still count as
	// online. The cloud broker accepts connections for a printer that is off.
	staleAfter = 2 * time.Minute
	// PushAllInterval limits full status requests. Serialising the document
	// stalls the P1's controller and visibly stutters a running print.
	PushAllInterval = 5 * time.Minute
)

// Config is everything needed to connect. It is comparable, so a changed
// setting can be detected with ==.
type Config struct {
	Serial   string
	Broker   string
	Username string
	Password string
	// UserID is the numeric account id, sent inside signed commands.
	UserID string
	// Insecure skips TLS verification. Only for LAN: the printer's certificate
	// is self-signed and never matches the address dialled.
	Insecure bool
}

// LANBroker turns a host, with an optional port, into a broker address.
func LANBroker(host string) string {
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(strings.Trim(host, "[]"), "8883")
	}
	return "ssl://" + host
}

type ackKey struct {
	section, command string
	sequence         uint32
}

// Session outlives reconnects, so the accumulated document and the full-status
// limit survive a network drop.
type Session struct {
	// OnChange runs after every report and connection change. It must not block.
	OnChange func()
	// OnReport, when set, receives every raw report.
	OnReport func([]byte)
	// Passive sessions only listen; they never publish.
	Passive bool

	commands sync.Mutex

	mu         sync.Mutex
	config     Config
	signer     *signing.Signer
	client     mqtt.Client
	document   *status.Document
	lastReport time.Time
	lastPush   time.Time
	sequence   uint32
	pending    map[ackKey]chan error
	trusted    chan struct{}
	trustErr   error
}

func New(config Config, signer *signing.Signer) *Session {
	return &Session{
		config: config, signer: signer, document: status.New(), pending: map[ackKey]chan error{},
		// Signed firmware expects app-style sequence ids in 20000-29999.
		sequence: 20000 + uint32(time.Now().UnixNano()%10000),
	}
}

// Configure replaces the connection settings. They take effect on the next Run;
// calling it during one would sign with a certificate the printer lacks.
func (s *Session) Configure(config Config, signer *signing.Signer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config, s.signer = config, signer
}

func (s *Session) settings() (Config, *signing.Signer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config, s.signer
}

func (s *Session) changed() {
	if s.OnChange != nil {
		s.OnChange()
	}
}

// Run connects and serves one connection until it drops or ctx ends.
func (s *Session) Run(ctx context.Context) error {
	config, signer := s.settings()
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	lost := make(chan error, 1)

	options := mqtt.NewClientOptions().
		AddBroker(config.Broker).
		// A duplicate client id makes the broker drop the other connection.
		SetClientID("pipanda-" + hex.EncodeToString(suffix)).
		SetUsername(config.Username).
		SetPassword(config.Password).
		SetProtocolVersion(4).
		SetCleanSession(true).
		SetAutoReconnect(false).
		SetConnectRetry(false).
		SetKeepAlive(30 * time.Second).
		SetPingTimeout(networkTimeout).
		SetConnectTimeout(networkTimeout).
		SetWriteTimeout(networkTimeout).
		SetTLSConfig(tlsConfig(config.Insecure)).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) { lost <- err })
	client := mqtt.NewClient(options)

	if err := wait(client.Connect()); err != nil {
		client.Disconnect(0)
		if errors.Is(err, packets.ErrorRefusedBadUsernameOrPassword) || errors.Is(err, packets.ErrorRefusedNotAuthorised) {
			return ErrNotAuthorized
		}
		return err
	}
	defer client.Disconnect(100)

	s.mu.Lock()
	s.client = client
	s.lastReport = time.Time{}
	s.trusted, s.trustErr = make(chan struct{}), nil
	s.mu.Unlock()
	defer s.disconnected()

	topic := "device/" + config.Serial + "/report"
	if err := wait(client.Subscribe(topic, 0, func(_ mqtt.Client, m mqtt.Message) { s.receive(m.Payload()) })); err != nil {
		return err
	}
	s.changed()

	var push <-chan time.Time
	if !s.Passive {
		// The printer keeps app certificates in RAM, so they are installed on
		// every connection. This command itself is unsigned.
		if signer != nil {
			if err := s.installCertificate(signer); err != nil {
				return err
			}
		}
		timer := time.NewTimer(s.pushDelay())
		defer timer.Stop()
		push = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-lost:
			return err
		case <-push:
			if err := s.requestFullStatus(); err != nil {
				return err
			}
		}
	}
}

func tlsConfig(insecure bool) *tls.Config {
	config := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure}
	if insecure {
		// The printer's embedded TLS stack may lack the modern suites that Go
		// offers by default.
		for _, suite := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
			config.CipherSuites = append(config.CipherSuites, suite.ID)
		}
	}
	return config
}

func wait(token mqtt.Token) error {
	if !token.WaitTimeout(networkTimeout + time.Second) {
		return errors.New("the broker did not answer")
	}
	return token.Error()
}

func (s *Session) disconnected() {
	s.mu.Lock()
	s.client = nil
	for key, reply := range s.pending {
		reply <- ErrTimeout
		delete(s.pending, key)
	}
	s.mu.Unlock()
	s.changed()
}

func (s *Session) pushDelay() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastPush.IsZero() {
		return 0
	}
	return max(0, PushAllInterval-time.Since(s.lastPush))
}

func (s *Session) receive(payload []byte) {
	if s.OnReport != nil {
		s.OnReport(payload)
	}
	root, err := status.Decode(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.lastReport = time.Now()
	// Match replies before merging: error fields of an old reply stay in the
	// document after a later report has replaced its command and sequence id.
	s.observe(root)
	s.document.Apply(root)
	s.mu.Unlock()
	s.changed()
}

func (s *Session) observe(root status.Object) {
	for key, reply := range s.pending {
		section, _ := root[key.section].(status.Object)
		if section["command"] != key.command || sequenceOf(section["sequence_id"]) != key.sequence {
			continue
		}
		if done, err := outcome(section); done {
			reply <- err
			delete(s.pending, key)
		}
	}
}

func sequenceOf(v any) uint32 {
	n, err := strconv.ParseUint(fmt.Sprint(v), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

func outcome(section status.Object) (bool, error) {
	if code, ok := section["err_code"].(json.Number); ok {
		if n, err := code.Int64(); err == nil && n != 0 {
			switch {
			case n == 84033543:
				return true, ErrSigningRequired
			case n == 84033545:
				return true, ErrNotTrusted
			case n >= 84033546 && n <= 84033548:
				return true, ErrBadSignature
			}
			return true, ErrRejected
		}
	}
	result, ok := section["result"].(string)
	if !ok {
		return false, nil
	}
	switch strings.ToLower(result) {
	case "success", "succeed", "ok":
		return true, nil
	}
	return true, ErrRejected
}

func (s *Session) next() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sequence++
	if s.sequence > 29999 {
		s.sequence = 20000
	}
	return s.sequence
}

func (s *Session) expect(section, command string, sequence uint32) (ackKey, chan error) {
	key, reply := ackKey{section, command, sequence}, make(chan error, 1)
	s.mu.Lock()
	s.pending[key] = reply
	s.mu.Unlock()
	return key, reply
}

func (s *Session) forget(key ackKey) {
	s.mu.Lock()
	delete(s.pending, key)
	s.mu.Unlock()
}

func (s *Session) publish(payload []byte) error {
	s.mu.Lock()
	client, serial := s.client, s.config.Serial
	s.mu.Unlock()
	if client == nil {
		return ErrOffline
	}
	// QoS 1, so that a command is not dropped silently.
	if err := wait(client.Publish("device/"+serial+"/request", 1, false, payload)); err != nil {
		return ErrOffline
	}
	return nil
}

func (s *Session) send(v any) error {
	payload, err := signing.Marshal(v)
	if err != nil {
		return err
	}
	return s.publish(payload)
}

func (s *Session) requestFullStatus() error {
	s.mu.Lock()
	s.lastPush = time.Now()
	s.mu.Unlock()
	return s.send(struct {
		Pushing any `json:"pushing"`
	}{struct {
		Sequence string `json:"sequence_id"`
		Command  string `json:"command"`
		Version  int    `json:"version"`
		Target   int    `json:"push_target"`
	}{fmt.Sprint(s.next()), "pushall", 1, 1}})
}

func (s *Session) installCertificate(signer *signing.Signer) error {
	sequence := s.next()
	key, reply := s.expect("security", "app_cert_install", sequence)
	s.mu.Lock()
	trusted := s.trusted
	s.mu.Unlock()
	err := s.send(struct {
		Security any `json:"security"`
	}{struct {
		Sequence string `json:"sequence_id"`
		Command  string `json:"command"`
		Cert     string `json:"app_cert"`
		CRL      string `json:"crl"`
	}{fmt.Sprint(sequence), "app_cert_install", signer.Certificate, signer.CRL}})
	if err != nil {
		s.forget(key)
		return err
	}
	// The reply is matched for as long as the connection lasts; commands wait
	// for it separately.
	go func() {
		err := <-reply
		s.mu.Lock()
		if s.trusted == trusted {
			s.trustErr = err
		}
		s.mu.Unlock()
		close(trusted)
	}()
	return nil
}

func (s *Session) awaitTrust(ctx context.Context) error {
	s.mu.Lock()
	trusted, connected := s.trusted, s.client != nil
	s.mu.Unlock()
	if !connected {
		return ErrOffline
	}
	select {
	case <-trusted:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.trustErr != nil {
			return ErrNotTrusted
		}
		return nil
	case <-time.After(ackTimeout):
		return ErrNotTrusted
	case <-ctx.Done():
		return ctx.Err()
	}
}

type printCommand struct {
	Sequence string `json:"sequence_id"`
	Command  string `json:"command"`
	Param    string `json:"param"`
}

// print sends a command and waits for the printer to acknowledge it.
func (s *Session) print(ctx context.Context, command, param string) error {
	s.commands.Lock()
	defer s.commands.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	config, signer := s.settings()
	if signer != nil {
		if err := s.awaitTrust(ctx); err != nil {
			return err
		}
	}
	sequence := s.next()
	payload, err := signing.Marshal(struct {
		Print printCommand `json:"print"`
	}{printCommand{fmt.Sprint(sequence), command, param}})
	if err != nil {
		return err
	}
	if signer != nil {
		if payload, err = signer.Sign(payload, config.UserID); err != nil {
			return err
		}
	}
	key, reply := s.expect("print", command, sequence)
	defer s.forget(key)
	if err := s.publish(payload); err != nil {
		return err
	}
	select {
	case err := <-reply:
		return err
	case <-time.After(ackTimeout):
		return ErrTimeout
	}
}

// Light sets the chamber light. The firmware does not require a signature.
func (s *Session) Light(mode string) error {
	switch mode {
	case "on", "off", "flashing":
	default:
		return ErrInvalidValue
	}
	s.commands.Lock()
	defer s.commands.Unlock()
	return s.send(struct {
		System any `json:"system"`
	}{struct {
		Sequence string `json:"sequence_id"`
		Command  string `json:"command"`
		Node     string `json:"led_node"`
		Mode     string `json:"led_mode"`
		// Required even when not flashing.
		OnTime   int `json:"led_on_time"`
		OffTime  int `json:"led_off_time"`
		Loops    int `json:"loop_times"`
		Interval int `json:"interval_time"`
	}{fmt.Sprint(s.next()), "ledctrl", "chamber_light", mode, 500, 500, 0, 0}})
}

// Control pauses, resumes or stops the current job.
func (s *Session) Control(ctx context.Context, action string) error {
	switch action {
	case "pause", "resume", "stop":
		return s.print(ctx, action, "")
	}
	return ErrInvalidValue
}

func (s *Session) Speed(ctx context.Context, level string) error {
	param, ok := map[string]string{"silent": "1", "standard": "2", "sport": "3", "ludicrous": "4"}[level]
	if !ok {
		return ErrInvalidValue
	}
	return s.print(ctx, "print_speed", param)
}

// Temperature sets a heater target in whole degrees. Zero turns it off.
func (s *Session) Temperature(ctx context.Context, heater string, target int) error {
	gcode, err := temperatureGcode(heater, target)
	if err != nil {
		return err
	}
	return s.gcode(ctx, gcode)
}

// Fan sets a fan speed in percent. Zero turns it off.
func (s *Session) Fan(ctx context.Context, fan string, percent int) error {
	gcode, err := fanGcode(fan, percent)
	if err != nil {
		return err
	}
	return s.gcode(ctx, gcode)
}

// gcode is only reachable through the bounded controls above.
func (s *Session) gcode(ctx context.Context, line string) error {
	if _, signer := s.settings(); signer == nil {
		return ErrSigningRequired
	}
	return s.print(ctx, "gcode_line", line)
}

func temperatureGcode(heater string, target int) (string, error) {
	// P1S limits.
	switch {
	case heater == "nozzle" && target >= 0 && target <= 300:
		return fmt.Sprintf("M104 S%d\n", target), nil
	case heater == "bed" && target >= 0 && target <= 100:
		return fmt.Sprintf("M140 S%d\n", target), nil
	}
	return "", ErrInvalidValue
}

func fanGcode(fan string, percent int) (string, error) {
	index, ok := map[string]int{"part": 1, "aux": 2, "chamber": 3}[fan]
	if !ok || percent < 0 || percent > 100 {
		return "", ErrInvalidValue
	}
	return fmt.Sprintf("M106 P%d S%d\n", index, (percent*255+50)/100), nil
}

// Online reports whether the printer itself is talking, not just the broker.
func (s *Session) Online() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.online()
}

func (s *Session) online() bool {
	return s.client != nil && time.Since(s.lastReport) < staleAfter
}

func (s *Session) JobName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.document.JobName()
}

// State is the raw accumulated document.
func (s *Session) State() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.document.JSON()
}

// Dashboard encodes the dashboard, filling in the live parts of meta.
func (s *Session) Dashboard(meta status.Meta) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta.Online = s.online()
	meta.SignedControls = s.signer != nil
	return json.Marshal(s.document.Dashboard(meta))
}

// Connected reports whether the broker connection is up. The printer behind it
// may still be off.
func (s *Session) Connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client != nil
}
