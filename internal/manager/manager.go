// Package manager keeps one live session per enabled printer.
package manager

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/printer"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/signing"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

const (
	checkInterval = 30 * time.Minute
	// Signing keys are renewed well before they expire, and weekly so that the
	// revocation list stays fresh.
	signingMargin  = 7 * 24 * time.Hour
	signingMaxAge  = 7 * 24 * time.Hour
	signingBackoff = time.Hour
)

type Manager struct {
	Store     *store.Store
	Endpoints func(cloud.Region) cloud.Endpoints
	// Publish sends a dashboard to subscribed browsers. It returns false when
	// some of them missed it, and is then called again with newer data.
	Publish func(printerID string, dashboard []byte) bool

	wake chan struct{}

	mu       sync.Mutex
	workers  map[string]*worker
	signing  sync.Mutex
	nextSign map[string]time.Time
}

func New(s *store.Store, endpoints func(cloud.Region) cloud.Endpoints) *Manager {
	m := &Manager{
		Store: s, Endpoints: endpoints, wake: make(chan struct{}, 1),
		workers: map[string]*worker{}, nextSign: map[string]time.Time{},
		Publish: func(string, []byte) bool { return true },
	}
	changed := func(e *core.RecordEvent) error {
		m.Wake()
		return e.Next()
	}
	collections := []string{store.Accounts, store.Printers, store.Signing}
	s.App.OnRecordAfterCreateSuccess(collections...).BindFunc(changed)
	s.App.OnRecordAfterUpdateSuccess(collections...).BindFunc(changed)
	s.App.OnRecordAfterDeleteSuccess(collections...).BindFunc(changed)
	return m
}

// Wake applies changed settings soon.
func (m *Manager) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Run supervises the sessions until ctx ends, then waits for them to close.
func (m *Manager) Run(ctx context.Context) {
	var running sync.WaitGroup
	defer running.Wait()
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		if err := m.reconcile(ctx, &running); err != nil {
			slog.Error("could not load the printers", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.wake:
		}
	}
}

func (m *Manager) reconcile(ctx context.Context, running *sync.WaitGroup) error {
	printers, err := m.Store.EnabledPrinters()
	if err != nil {
		return err
	}
	wanted := map[string]target{}
	for _, p := range printers {
		account, err := m.Store.Account(p.AccountID)
		if err != nil {
			slog.Error("could not read a printer's Bambu account", "printer", p.Name, "error", err)
			continue
		}
		t := target{printer: p, account: account, config: p.Config(account, m.Endpoints(account.Region).MQTT)}
		credentials, stored, err := m.Store.Credentials(account.ID)
		if err != nil {
			slog.Error("could not read the signing keys", "account", account.ID, "error", err)
		} else if credentials != nil {
			t.credentials = *credentials
		}
		if err == nil && (credentials == nil || time.Until(credentials.NotAfter) < signingMargin || time.Since(stored) > signingMaxAge) {
			m.renewLater(ctx, running, account.ID)
		}
		wanted[p.ID] = t
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for id, w := range m.workers {
		if _, ok := wanted[id]; !ok {
			w.cancel()
			delete(m.workers, id)
		}
	}
	for id, t := range wanted {
		if w := m.workers[id]; w != nil {
			w.update(t)
			continue
		}
		workerCtx, cancel := context.WithCancel(ctx)
		w := newWorker(m, id, t, cancel)
		m.workers[id] = w
		running.Go(func() { w.run(workerCtx) })
	}
	return nil
}

// renewLater fetches signing keys in the background, at most once per backoff.
func (m *Manager) renewLater(ctx context.Context, running *sync.WaitGroup, account string) {
	m.mu.Lock()
	due := time.Now().After(m.nextSign[account])
	if due {
		m.nextSign[account] = time.Now().Add(signingBackoff)
	}
	m.mu.Unlock()
	if !due {
		return
	}
	running.Go(func() {
		if _, err := m.RenewSigning(ctx, account); err != nil && ctx.Err() == nil {
			slog.Warn("could not renew the signing keys", "account", account, "error", err)
		}
	})
}

// RenewSigning fetches and stores new signing keys. The old ones stay in place
// if anything fails.
func (m *Manager) RenewSigning(ctx context.Context, accountID string) (time.Time, error) {
	m.signing.Lock()
	defer m.signing.Unlock()
	account, err := m.Store.Account(accountID)
	if err != nil {
		return time.Time{}, err
	}
	credentials, err := signing.Provision(ctx, http.DefaultClient, m.Endpoints(account.Region).API, account.Token)
	if err != nil {
		return time.Time{}, err
	}
	if err := m.Store.SaveCredentials(accountID, credentials); err != nil {
		return time.Time{}, errors.New("could not store the signing keys")
	}
	return credentials.NotAfter, nil
}

func (m *Manager) worker(id string) *worker {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.workers[id]
}

// Session returns the live session of an enabled printer, or nil.
func (m *Manager) Session(id string) *printer.Session {
	if w := m.worker(id); w != nil {
		return w.session
	}
	return nil
}

// Dashboard returns the current dashboard document, or nil for a printer that
// is unknown or disabled.
func (m *Manager) Dashboard(id string) ([]byte, error) {
	w := m.worker(id)
	if w == nil {
		return nil, nil
	}
	return w.dashboard()
}

// Refresh publishes the current dashboard again, for a new subscriber.
func (m *Manager) Refresh(id string) {
	if w := m.worker(id); w != nil {
		w.poke()
	}
}

// Thumbnail returns the plate image of the current job, or nil.
func (m *Manager) Thumbnail(id string) *Thumbnail {
	w := m.worker(id)
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.thumbnail
}

// HasCamera reports whether an enabled printer uses this camera stream.
func (m *Manager) HasCamera(stream string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.workers {
		if stream != "" && w.settings().printer.CameraStream == stream {
			return true
		}
	}
	return false
}
