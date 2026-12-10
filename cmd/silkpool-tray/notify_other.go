//go:build !darwin

package main

import (
	"log/slog"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/meschoening/silkpool/cmd/silkpool-tray/panel"
)

// A notifier posts nothing off macOS, which alone runs desktop jobs so
// far (ADR 0022).
type notifier struct{}

func newNotifier(*slog.Logger) *notifier { return &notifier{} }

func (*notifier) services() []application.Service { return nil }

func (*notifier) onClick(func()) {}

func (*notifier) post(panel.Question) {}
