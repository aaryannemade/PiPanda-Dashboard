package server

import (
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/subscriptions"
)

// livePrefix is not `printers/`: that is PocketBase's own topic for changes to
// the stored printer record.
const livePrefix = "live/"

const sendTimeout = 2 * time.Second

// subscribe rejects signed-out clients and sends the current state right away,
// which also covers a browser that reconnects after a gap.
func (s *Server) subscribe(e *core.RealtimeSubscribeRequestEvent) error {
	var ids []string
	for _, topic := range e.Subscriptions {
		topic, _, _ = strings.Cut(topic, "?")
		if id, ok := strings.CutPrefix(topic, livePrefix); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 && e.Auth == nil {
		return fail(http.StatusUnauthorized, "auth_required", "Sign in to see live updates.")
	}
	if err := e.Next(); err != nil {
		return err
	}
	for _, id := range ids {
		s.manager.Refresh(id)
	}
	return nil
}

func (s *Server) publish(id string, dashboard []byte) bool {
	message := subscriptions.Message{Name: livePrefix + id, Data: dashboard}
	var group sync.WaitGroup
	var missed atomic.Bool
	for _, client := range s.app.SubscriptionsBroker().Clients() {
		// PocketBase clears the auth of clients whose user was deleted or whose
		// password changed.
		if user, _ := client.Get(apis.RealtimeClientAuthKey).(*core.Record); user == nil || !client.HasSubscription(message.Name) {
			continue
		}
		group.Go(func() {
			if !send(client, message) {
				missed.Store(true)
			}
		})
	}
	group.Wait()
	return !missed.Load()
}

// send is client.Send with a limit. A browser that stopped reading must not
// hold up the others or collect goroutines.
func send(client subscriptions.Client, message subscriptions.Message) (delivered bool) {
	// The channel closes when the client disconnects.
	defer func() {
		if recover() != nil {
			delivered = true
		}
	}()
	if client.IsDiscarded() {
		return true
	}
	timer := time.NewTimer(sendTimeout)
	defer timer.Stop()
	select {
	case client.Channel() <- message:
		return true
	case <-timer.C:
		return false
	}
}
