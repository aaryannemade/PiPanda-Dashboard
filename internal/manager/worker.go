package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/cloud"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/printer"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/signing"
	"git.hellish.dev/adg/pipanda-dashboard/internal/bambu/status"
	"git.hellish.dev/adg/pipanda-dashboard/internal/store"
)

const (
	publishInterval = 500 * time.Millisecond
	// staleCheck notices a printer that went silent, which sends no report.
	staleCheck      = 15 * time.Second
	jobCheck        = 5 * time.Second
	thumbnailRetry  = 30 * time.Second
	minBackoff      = 2 * time.Second
	maxBackoff      = time.Minute
	rejectedBackoff = 5 * time.Minute
)

// target is everything a worker needs. It is comparable.
type target struct {
	printer     store.Printer
	account     store.Account
	config      printer.Config
	credentials signing.Credentials
}

type Thumbnail struct {
	Bytes []byte
	Type  string
	// TaskID identifies the print, so it doubles as the image version.
	TaskID  int64
	job     string
	profile string
}

type worker struct {
	manager *Manager
	id      string
	session *printer.Session
	cancel  context.CancelFunc
	restart chan struct{}
	changed chan struct{}

	mu        sync.Mutex
	target    target
	lastError error
	thumbnail *Thumbnail
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func newWorker(m *Manager, id string, t target, cancel context.CancelFunc) *worker {
	w := &worker{
		manager: m, id: id, target: t, cancel: cancel, session: printer.New(t.config, nil),
		restart: make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
	w.session.OnChange = w.poke
	return w
}

func (w *worker) poke() { signal(w.changed) }

func (w *worker) settings() target {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.target
}

// update applies new settings, reconnecting only when the connection is
// affected. Renaming a printer must not disturb it.
func (w *worker) update(t target) {
	w.mu.Lock()
	old := w.target
	w.target = t
	w.mu.Unlock()
	if old.config != t.config || old.credentials != t.credentials {
		signal(w.restart)
	}
	if old != t {
		w.poke()
	}
}

func (w *worker) run(ctx context.Context) {
	defer w.cancel()
	var group sync.WaitGroup
	group.Go(func() { w.connect(ctx) })
	group.Go(func() { w.publish(ctx) })
	group.Go(func() { w.followJob(ctx) })
	group.Wait()
}

func (w *worker) connect(ctx context.Context) {
	backoff := minBackoff
	logged := ""
	for ctx.Err() == nil {
		select {
		case <-w.restart:
		default:
		}
		t := w.settings()
		var signer *signing.Signer
		if t.credentials.Key != "" {
			var err error
			if signer, err = signing.NewSigner(t.credentials); err != nil {
				slog.Error("stored signing keys are unusable", "printer", t.printer.Name, "error", err)
			}
		}
		w.session.Configure(t.config, signer)

		started := time.Now()
		runCtx, stop := context.WithCancel(ctx)
		restarted := make(chan bool, 1)
		go func() {
			select {
			case <-w.restart:
				stop()
				restarted <- true
			case <-runCtx.Done():
				restarted <- false
			}
		}()
		err := w.session.Run(runCtx)
		stop()
		if <-restarted {
			w.setError(nil)
			backoff = minBackoff
			continue
		}
		if ctx.Err() != nil {
			return
		}
		w.setError(err)
		if time.Since(started) > maxBackoff {
			backoff, logged = minBackoff, ""
		}
		// A printer that is switched off fails every minute. Say it once.
		if message := fmt.Sprint(err); message != logged {
			logged = message
			slog.Warn("printer connection ended", "printer", t.printer.Name, "error", err)
		}
		delay := backoff
		backoff = min(backoff*2, maxBackoff)
		if errors.Is(err, printer.ErrNotAuthorized) {
			delay = rejectedBackoff
		}
		select {
		case <-ctx.Done():
		case <-w.restart:
			backoff = minBackoff
		case <-time.After(delay):
		}
	}
}

func (w *worker) setError(err error) {
	w.mu.Lock()
	w.lastError = err
	w.mu.Unlock()
	w.poke()
}

func (w *worker) publish(ctx context.Context) {
	ticker := time.NewTicker(staleCheck)
	defer ticker.Stop()
	online := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.changed:
		case <-ticker.C:
			if w.session.Online() == online {
				continue
			}
		}
		online = w.session.Online()
		payload, err := w.dashboard()
		if err != nil {
			slog.Error("could not encode the dashboard", "error", err)
		} else if !w.manager.Publish(w.id, payload) {
			w.poke()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(publishInterval):
		}
	}
}

func (w *worker) dashboard() ([]byte, error) {
	w.mu.Lock()
	t, thumbnail, lastError := w.target, w.thumbnail, w.lastError
	w.mu.Unlock()
	meta := status.Meta{
		ID: w.id, Serial: t.printer.Serial, Name: t.printer.Name, Model: t.printer.Model,
		CameraStream: t.printer.CameraStream, Connection: "connecting",
	}
	switch {
	case w.session.Connected():
		meta.Connection = "connected"
	case errors.Is(lastError, printer.ErrNotAuthorized):
		meta.Connection = "unauthorized"
	case lastError != nil:
		meta.Connection = "unreachable"
	}
	if t.printer.CameraStream != "" {
		meta.CameraURL = "/camera/stream.html?mode=webrtc&src=" + url.QueryEscape(t.printer.CameraStream)
	}
	if thumbnail != nil && thumbnail.job == w.session.JobName() {
		meta.ThumbnailURL = fmt.Sprintf("/api/v1/printers/%s/thumbnail?v=%d", w.id, thumbnail.TaskID)
		meta.JobProfile = thumbnail.profile
	}
	return w.session.Dashboard(meta)
}

// followJob fetches the plate image once per print. The cloud is asked only
// when the job name changes, never while serving a request.
func (w *worker) followJob(ctx context.Context) {
	ticker := time.NewTicker(jobCheck)
	defer ticker.Stop()
	var job string
	var retry time.Time
	var previous int64
	for {
		current := w.session.JobName()
		w.mu.Lock()
		done := w.thumbnail != nil && w.thumbnail.job == current
		w.mu.Unlock()
		if current != job {
			job, retry = current, time.Time{}
		}
		if job != "" && !done && time.Now().After(retry) {
			thumbnail, err := w.fetchThumbnail(ctx, job, previous)
			if err != nil || thumbnail == nil {
				if err != nil && ctx.Err() == nil {
					slog.Debug("no job thumbnail", "error", err)
				}
				retry = time.Now().Add(thumbnailRetry)
			} else {
				previous = thumbnail.TaskID
				w.mu.Lock()
				w.thumbnail = thumbnail
				w.mu.Unlock()
				w.poke()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *worker) fetchThumbnail(ctx context.Context, job string, previous int64) (*Thumbnail, error) {
	t := w.settings()
	client := cloud.New(w.manager.Endpoints(t.account.Region))
	task, err := client.LatestTask(ctx, t.account.Token, t.printer.Serial)
	// History lags behind the printer. The last print's record under a new job
	// name would show the wrong plate.
	if err != nil || task == nil || task.ID == previous {
		return nil, err
	}
	image, kind, err := client.Cover(ctx, task.CoverURL)
	if err != nil {
		return nil, err
	}
	return &Thumbnail{Bytes: image, Type: kind, TaskID: task.ID, job: job, profile: task.Profile(job)}, nil
}
