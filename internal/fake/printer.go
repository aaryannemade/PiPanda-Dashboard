// Package fake simulates Bambu's side of the protocol for tests and for
// frontend work without a printer. The release binary does not import it.
package fake

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

// Reply is how the printer answers print commands.
type Reply int

const (
	Accept Reply = iota
	Reject
	Silent
	StaleSequence
	RequireSigning
)

// Broker is an MQTT broker with any number of simulated printers.
type Broker struct {
	Address string
	server  *mqtt.Server

	mu       sync.Mutex
	printers map[string]*Printer
}

type Printer struct {
	Serial, Username, Password string
	// Key verifies signed commands. Nil accepts unsigned ones.
	Key *rsa.PublicKey

	broker *Broker

	mu       sync.Mutex
	reply    Reply
	noTrust  bool
	state    map[string]any
	received []map[string]any
}

type authHook struct {
	mqtt.HookBase
	broker *Broker
}

func (h *authHook) ID() string { return "auth" }
func (h *authHook) Provides(b byte) bool {
	return b == mqtt.OnConnectAuthenticate || b == mqtt.OnACLCheck
}

func (h *authHook) OnConnectAuthenticate(_ *mqtt.Client, pk packets.Packet) bool {
	h.broker.mu.Lock()
	defer h.broker.mu.Unlock()
	for _, p := range h.broker.printers {
		if p.Username == string(pk.Connect.Username) && p.Password == string(pk.Connect.Password) {
			return true
		}
	}
	return false
}

func (h *authHook) OnACLCheck(*mqtt.Client, string, bool) bool { return true }

// NewBroker listens on address. With secure set it uses a self-signed
// certificate, like the printer's own broker.
func NewBroker(address string, secure bool) (*Broker, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	b := &Broker{Address: listener.Addr().String(), printers: map[string]*Printer{}}
	if secure {
		certificate, err := selfSigned()
		if err != nil {
			return nil, err
		}
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{certificate}})
	}
	b.server = mqtt.New(&mqtt.Options{InlineClient: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := b.server.AddHook(&authHook{broker: b}, nil); err != nil {
		return nil, err
	}
	if err := b.server.AddListener(listeners.NewNet("tcp", listener)); err != nil {
		return nil, err
	}
	return b, b.server.Serve()
}

func (b *Broker) Close() { _ = b.server.Close() }

// DropClients cuts every connection, as a network failure would.
func (b *Broker) DropClients() {
	for id, client := range b.server.Clients.GetAll() {
		if id != mqtt.InlineClientId {
			client.Stop(io.ErrUnexpectedEOF)
		}
	}
}

// Add starts a printer with an idle state.
func (b *Broker) Add(serial, username, password string) (*Printer, error) {
	p := &Printer{Serial: serial, Username: username, Password: password, broker: b, state: map[string]any{
		"command": "push_status", "gcode_state": "IDLE", "wifi_signal": "-48dBm", "print_error": 0,
		"nozzle_temper": 25.5, "nozzle_target_temper": 0, "bed_temper": 22, "bed_target_temper": 0,
		"cooling_fan_speed": "0", "big_fan1_speed": "0", "big_fan2_speed": "0", "spd_lvl": 2,
		"nozzle_diameter": "0.4", "hms": []any{},
		"lights_report": []any{map[string]any{"node": "chamber_light", "mode": "off"}},
		"ams": map[string]any{"tray_now": "0", "ams": []any{map[string]any{"id": "0", "humidity": "4", "tray": []any{
			map[string]any{"id": "0", "tray_type": "PLA", "tray_color": "FF6A00FF", "remain": 80},
			map[string]any{"id": "1", "tray_type": "PETG", "tray_color": "1E88E5FF", "remain": 45},
		}}}},
	}}
	b.mu.Lock()
	b.printers[serial] = p
	id := len(b.printers)
	b.mu.Unlock()
	return p, b.server.Subscribe("device/"+serial+"/request", id, func(_ *mqtt.Client, _ packets.Subscription, pk packets.Packet) {
		// Off the broker's read loop, as a real printer is.
		payload := bytes.Clone(pk.Payload)
		go p.handle(payload)
	})
}

func (p *Printer) SetReply(reply Reply) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reply = reply
}

// RefuseCertificate makes the printer reject app_cert_install.
func (p *Printer) RefuseCertificate(refuse bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noTrust = refuse
}

// Received returns the commands sent so far, as [section, command, param].
func (p *Printer) Received() [][3]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][3]string, 0, len(p.received))
	for _, message := range p.received {
		for section, body := range message {
			fields, ok := body.(map[string]any)
			if !ok || section == "header" {
				continue
			}
			param := fields["param"]
			if section == "system" {
				param = fields["led_mode"]
			}
			if param == nil {
				param = ""
			}
			out = append(out, [3]string{section, fmt.Sprint(fields["command"]), fmt.Sprint(param)})
		}
	}
	return out
}

// Count says how often a command arrived.
func (p *Printer) Count(command string) int {
	n := 0
	for _, c := range p.Received() {
		if c[1] == command {
			n++
		}
	}
	return n
}

// Report changes fields and publishes only those, as the P1 series does.
func (p *Printer) Report(fields map[string]any) {
	p.mu.Lock()
	for key, value := range fields {
		p.state[key] = value
	}
	p.mu.Unlock()
	p.publish(map[string]any{"print": fields})
}

func (p *Printer) publish(v any) {
	payload, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	_ = p.broker.server.Publish("device/"+p.Serial+"/report", payload, false, 0)
}

func (p *Printer) handle(payload []byte) {
	var message map[string]any
	if json.Unmarshal(payload, &message) != nil {
		return
	}
	p.mu.Lock()
	p.received = append(p.received, message)
	reply, noTrust := p.reply, p.noTrust
	p.mu.Unlock()

	if body, ok := message["pushing"].(map[string]any); ok && body["command"] == "pushall" {
		p.mu.Lock()
		full, _ := json.Marshal(map[string]any{"print": p.state})
		p.mu.Unlock()
		_ = p.broker.server.Publish("device/"+p.Serial+"/report", full, false, 0)
	}
	if body, ok := message["security"].(map[string]any); ok {
		body["result"] = "success"
		if noTrust {
			body["result"] = "fail"
		}
		delete(body, "app_cert")
		delete(body, "crl")
		p.publish(map[string]any{"security": body})
	}
	if body, ok := message["system"].(map[string]any); ok && body["command"] == "ledctrl" {
		p.Report(map[string]any{"lights_report": []any{map[string]any{"node": body["led_node"], "mode": body["led_mode"]}}})
	}
	if body, ok := message["print"].(map[string]any); ok {
		p.command(payload, body, reply)
	}
}

func (p *Printer) command(payload []byte, body map[string]any, reply Reply) {
	ack := func(extra map[string]any) {
		out := map[string]any{"command": body["command"], "sequence_id": body["sequence_id"], "param": body["param"]}
		for key, value := range extra {
			out[key] = value
		}
		p.publish(map[string]any{"print": out})
	}
	switch {
	case reply == Silent:
		return
	case reply == Reject:
		ack(map[string]any{"result": "fail", "reason": "busy"})
		return
	case reply == RequireSigning:
		ack(map[string]any{"err_code": 84033543, "result": "failed"})
		return
	case reply == StaleSequence:
		ack(map[string]any{"result": "success", "sequence_id": "19999"})
		return
	case p.Key != nil && !verify(payload, p.Key):
		ack(map[string]any{"err_code": 84033547, "result": "failed"})
		return
	}
	ack(map[string]any{"result": "success"})

	param := fmt.Sprint(body["param"])
	switch body["command"] {
	case "pause":
		p.Report(map[string]any{"gcode_state": "PAUSE"})
	case "resume":
		p.Report(map[string]any{"gcode_state": "RUNNING"})
	case "stop":
		p.Report(map[string]any{"gcode_state": "FAILED"})
	case "print_speed":
		level, _ := strconv.Atoi(param)
		p.Report(map[string]any{"spd_lvl": level})
	case "gcode_line":
		p.gcode(param)
	}
}

func (p *Printer) gcode(line string) {
	var a, b int
	if _, err := fmt.Sscanf(line, "M104 S%d", &a); err == nil {
		p.Report(map[string]any{"nozzle_target_temper": a})
	} else if _, err := fmt.Sscanf(line, "M140 S%d", &a); err == nil {
		p.Report(map[string]any{"bed_target_temper": a})
	} else if _, err := fmt.Sscanf(line, "M106 P%d S%d", &a, &b); err == nil {
		name := map[int]string{1: "cooling_fan_speed", 2: "big_fan1_speed", 3: "big_fan2_speed"}[a]
		p.Report(map[string]any{name: strconv.Itoa((b*15 + 127) / 255)})
	}
}

// verify checks the signature over the exact bytes before the header.
func verify(payload []byte, key *rsa.PublicKey) bool {
	body, tail, ok := bytes.Cut(payload, []byte(`,"header":`))
	if !ok {
		return false
	}
	var header struct {
		Signature string `json:"sign_string"`
		Length    int    `json:"payload_len"`
	}
	if json.Unmarshal(bytes.TrimSuffix(tail, []byte("}")), &header) != nil {
		return false
	}
	signed := append(bytes.Clone(body), '}')
	signature, err := base64.StdEncoding.DecodeString(header.Signature)
	digest := sha256.Sum256(signed)
	return err == nil && header.Length == len(signed) && strings.Contains(string(signed), `,"user_id":"`) &&
		rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil
}

func selfSigned() (tls.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, err
	}
	// Issued for the serial, never for the address, like the real one.
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "FAKE-PRINTER"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// State is the current value of one status field.
func (p *Printer) State(field string) any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state[field]
}
