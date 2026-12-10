//go:build darwin

package main

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/meschoening/silkpool/cmd/silkpool-tray/panel"
)

// The tray's notifications on macOS (ADR 0022): a desktop job waits for
// the operator's approval, which the panel's notice asks for, so the
// tray posts a user notification as it appears, through Wails'
// notifications service. Clicking it opens the panel.

// A notifier posts the tray's notifications. The service needs the app's
// bundle and the user's permission: without either it posts nothing, and
// the panel's notice still asks.
type notifier struct {
	ns  *notifications.NotificationService
	log *slog.Logger
	// ok reports that the service started, and authorized that the user
	// allows the app's notifications, once asked.
	ok         atomic.Bool
	ask        sync.Once
	authorized bool
}

func newNotifier(log *slog.Logger) *notifier { return &notifier{ns: notifications.New(), log: log} }

// services are the Wails services the notifier needs.
func (n *notifier) services() []application.Service {
	return []application.Service{application.NewService(n)}
}

// ServiceStartup starts Wails' service. Its failure, as outside the
// app's bundle, only keeps the tray from posting: Wails would otherwise
// refuse to start the app.
func (n *notifier) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	if err := n.ns.ServiceStartup(ctx, options); err != nil {
		n.log.Warn("the tray can't post notifications: " + err.Error())
		return nil
	}
	n.ok.Store(true)
	return nil
}

// ServiceShutdown stops Wails' service.
func (n *notifier) ServiceShutdown() error { return n.ns.ServiceShutdown() }

// onClick calls f when the user clicks one of the tray's notifications.
func (n *notifier) onClick(f func()) {
	n.ns.OnNotificationResponse(func(notifications.NotificationResult) { f() })
}

// post posts q, asking the user's permission the first time, without
// holding up the caller.
func (n *notifier) post(q panel.Question) {
	if !n.ok.Load() {
		return
	}
	go func() {
		n.ask.Do(func() {
			ok, err := n.ns.CheckNotificationAuthorization()
			if err == nil && !ok {
				ok, err = n.ns.RequestNotificationAuthorization()
			}
			if err != nil {
				n.log.Warn("the tray can't ask to post notifications: " + err.Error())
			}
			n.authorized = ok
		})
		if !n.authorized {
			return
		}
		if err := n.ns.SendNotification(notifications.NotificationOptions{ID: q.ID, Title: q.Title, Body: q.Body}); err != nil {
			n.log.Warn("the tray can't post a notification: " + err.Error())
		}
	}()
}
