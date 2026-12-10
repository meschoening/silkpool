//go:build !darwin

package slot

import (
	"context"
	"errors"

	"github.com/meschoening/silkpool/internal/node"
)

// errNoDesktop refuses desktop jobs on a machine whose slots can't run
// them: only a Mac's can so far (ADR 0022), and the node never asks
// another for them.
var errNoDesktop = errors.New("only a Mac's slots run desktop jobs so far")

// ReadyDesktop refuses to ready a slot for desktop jobs, which only a
// Mac's slots run (ADR 0022).
func (s *Slots) ReadyDesktop(_ context.Context, n int, _ string) node.Event {
	return node.PrepareFailed{Slot: n, Reason: node.SlotCantStart, Detail: detail(errNoDesktop)}
}

// Answer refuses, since no slot here holds a desktop job.
func (s *Slots) Answer(context.Context, int, string, bool) error { return ErrNoSuchJob }

// Console reports nobody: only a Mac's desktop slot runs in a signed-in
// session.
func (s *Slots) Console(context.Context) (string, error) { return "", nil }
