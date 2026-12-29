// Package store reads and writes the PiPanda collections. Secret columns are
// encrypted on every write, whichever way the write came in.
package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/printer"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/signing"
	"git.hellish.dev/adg/pipanda-dashboard/internal/homeassistant"
	"git.hellish.dev/adg/pipanda-dashboard/internal/secret"
)

const (
	Accounts   = "bambu_accounts"
	Printers   = "printers"
	Signing    = "signing_credentials"
	HA         = "home_assistant"
	HAEntities = "home_assistant_entities"
)

var secrets = map[string][]string{
	Accounts: {"access_token"},
	Printers: {"access_code"},
	Signing:  {"private_key"},
	HA:       {"token"},
}

// ErrNotConfigured means Home Assistant was never set up.
var ErrNotConfigured = errors.New("home assistant is not configured")

type Store struct {
	App core.App
	box *secret.Box
}

// New registers the encryption and validation hooks on app.
func New(app core.App, box *secret.Box) *Store {
	s := &Store{app, box}
	for collection, fields := range secrets {
		seal := func(e *core.RecordEvent) error {
			for _, field := range fields {
				e.Record.Set(field, box.Seal(collection+"."+field, e.Record.GetString(field)))
			}
			return e.Next()
		}
		app.OnRecordCreate(collection).BindFunc(seal)
		app.OnRecordUpdate(collection).BindFunc(seal)
	}
	app.OnRecordValidate(Printers).BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("transport") == "lan" && e.Record.GetString("host") == "" {
			return validation.Errors{"host": validation.NewError("validation_host_required", "A LAN connection needs the printer's address.")}
		}
		return e.Next()
	})
	return s
}

func (s *Store) open(r *core.Record, field string) (string, error) {
	return s.box.Open(r.Collection().Name+"."+field, r.GetString(field))
}

// Account is a Bambu login.
type Account struct {
	ID, Account  string
	Region       cloud.Region
	MQTTUsername string
	Token        string
	Expires      time.Time
}

func (s *Store) account(r *core.Record) (Account, error) {
	token, err := s.open(r, "access_token")
	return Account{
		ID: r.Id, Account: r.GetString("account"), Region: cloud.Region(r.GetString("region")),
		MQTTUsername: r.GetString("mqtt_username"), Token: token, Expires: r.GetDateTime("expires_at").Time(),
	}, err
}

func (s *Store) Account(id string) (Account, error) {
	r, err := s.App.FindRecordById(Accounts, id)
	if err != nil {
		return Account{}, err
	}
	return s.account(r)
}

func (s *Store) Accounts() ([]Account, error) {
	records, err := s.App.FindAllRecords(Accounts)
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(records))
	for _, r := range records {
		a, err := s.account(r)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// SaveAccount creates a login or renews the existing one for the same account.
func (s *Store) SaveAccount(a Account) (string, error) {
	r, err := s.App.FindFirstRecordByFilter(Accounts, "account = {:account} && region = {:region}",
		dbx.Params{"account": a.Account, "region": string(a.Region)})
	if err != nil {
		if r, err = s.blank(Accounts); err != nil {
			return "", err
		}
	}
	r.Load(map[string]any{
		"account": a.Account, "region": string(a.Region), "mqtt_username": a.MQTTUsername,
		"access_token": a.Token, "expires_at": a.Expires,
	})
	err = s.App.Save(r)
	return r.Id, err
}

func (s *Store) blank(collection string) (*core.Record, error) {
	c, err := s.App.FindCachedCollectionByNameOrId(collection)
	if err != nil {
		return nil, err
	}
	r := core.NewRecord(c)
	return r, nil
}

// Credentials returns the signing credentials of an account and when they were
// stored, or nil when there are none.
func (s *Store) Credentials(account string) (*signing.Credentials, time.Time, error) {
	r, err := s.App.FindFirstRecordByData(Signing, "bambu_account", account)
	if err != nil {
		return nil, time.Time{}, nil
	}
	key, err := s.open(r, "private_key")
	if err != nil {
		return nil, time.Time{}, err
	}
	return &signing.Credentials{
		Cert: r.GetString("cert"), CRL: r.GetString("crl"), CertID: r.GetString("cert_id"),
		Key: key, NotAfter: r.GetDateTime("expires_at").Time(),
	}, r.GetDateTime("updated").Time(), nil
}

func (s *Store) SaveCredentials(account string, c *signing.Credentials) error {
	r, err := s.App.FindFirstRecordByData(Signing, "bambu_account", account)
	if err != nil {
		if r, err = s.blank(Signing); err != nil {
			return err
		}
	}
	r.Load(map[string]any{
		"bambu_account": account, "cert": c.Cert, "crl": c.CRL, "cert_id": c.CertID,
		"private_key": c.Key, "expires_at": c.NotAfter,
	})
	return s.App.Save(r)
}

// Printer is a configured printer with its access code decrypted.
type Printer struct {
	ID, AccountID, Serial, Name, Model string
	LAN                                bool
	Host, AccessCode, CameraStream     string
}

// EnabledPrinters lists the printers to connect to.
func (s *Store) EnabledPrinters() ([]Printer, error) {
	records, err := s.App.FindAllRecords(Printers, dbx.HashExp{"enabled": true})
	if err != nil {
		return nil, err
	}
	out := make([]Printer, 0, len(records))
	for _, r := range records {
		code, err := s.open(r, "access_code")
		if err != nil {
			return nil, err
		}
		out = append(out, Printer{
			ID: r.Id, AccountID: r.GetString("bambu_account"), Serial: r.GetString("serial"),
			Name: r.GetString("name"), Model: r.GetString("model"), LAN: r.GetString("transport") == "lan",
			Host: r.GetString("host"), AccessCode: code, CameraStream: r.GetString("camera_stream"),
		})
	}
	return out, nil
}

// Config is how to reach the printer. The cloud broker takes the account's
// token; the printer's own broker takes its access code.
func (p Printer) Config(a Account, broker string) printer.Config {
	config := printer.Config{Serial: p.Serial, UserID: strings.TrimPrefix(a.MQTTUsername, "u_")}
	if p.LAN {
		config.Broker, config.Username, config.Password, config.Insecure = printer.LANBroker(p.Host), "bblp", p.AccessCode, true
	} else {
		config.Broker, config.Username, config.Password = broker, a.MQTTUsername, a.Token
	}
	return config
}

// SavePrinter adds a printer from the account, or refreshes the account link
// and access code of one that exists. User settings are left alone.
func (s *Store) SavePrinter(account string, d cloud.Device) (*core.Record, error) {
	r, err := s.App.FindFirstRecordByData(Printers, "serial", d.Serial)
	if err != nil {
		if r, err = s.blank(Printers); err != nil {
			return nil, err
		}
		name := d.Name
		if name == "" {
			name = d.Serial
		}
		r.Load(map[string]any{"serial": d.Serial, "name": name, "model": d.Model, "transport": "cloud", "enabled": true})
		// The Pi has one camera, so only the first printer gets it.
		if n, err := s.App.CountRecords(Printers, dbx.Not(dbx.HashExp{"camera_stream": ""})); err == nil && n == 0 {
			r.Set("camera_stream", "p1s")
		}
	}
	r.Set("bambu_account", account)
	if d.AccessCode != "" {
		r.Set("access_code", d.AccessCode)
	}
	return r, s.App.Save(r)
}

// HomeAssistant is the configured instance.
type HomeAssistant struct {
	BaseURL, Token string
	Entities       homeassistant.Entities
}

func (s *Store) HomeAssistant() (*HomeAssistant, error) {
	r, err := s.App.FindFirstRecordByFilter(HA, "id != ''")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotConfigured
	} else if err != nil {
		return nil, err
	}
	token, err := s.open(r, "token")
	if err != nil {
		return nil, err
	}
	records, err := s.App.FindRecordsByFilter(HAEntities, "", "position,created", 0, 0)
	if err != nil {
		return nil, err
	}
	out := &HomeAssistant{BaseURL: r.GetString("base_url"), Token: token}
	for _, r := range records {
		out.Entities.Add(homeassistant.Group(r.GetString("group")), r.GetString("entity_id"))
	}
	return out, nil
}

// HomeAssistantToken is the token of a record that may not be saved yet.
func (s *Store) HomeAssistantToken(r *core.Record) (string, error) {
	if token := r.GetString("token"); !secret.Sealed(token) {
		return strings.TrimSpace(token), nil
	}
	return s.open(r, "token")
}
