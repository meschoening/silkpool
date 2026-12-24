package hub

import (
	"errors"

	"github.com/meschoening/silkpool/internal/assign"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/pool"
	"github.com/meschoening/silkpool/internal/registration"
	"github.com/meschoening/silkpool/internal/secret"
)

// The Hub shares every node across its targets (ADR 0028): package assign
// chooses the target of each runner a slot asks for, and the idle slots
// that move to where a job waits, from the Hub's state and the waiting
// jobs the loop keeps. A move is logged, and never written in history: it
// changes no setting, and the job it's for shows where it ran.

// assigning returns what a choice of target is made from now.
func (h *Hub) assigning() assign.State {
	state := h.store.Hub()
	s := assign.State{
		Pool: state.Pool, Records: state.Records, Labels: state.Labels, PoolLabel: state.Settings.PoolLabel,
		Queue: assign.Queue{Taken: h.taken, Tried: h.tried},
	}
	for _, t := range h.waiting {
		s.Queue.Reads = append(s.Queue.Reads, assign.Read{Target: t.Target, Began: t.Began, Jobs: t.Jobs})
	}
	return s
}

// requested answers a node's request for a runner: it's minted in the
// target assign chooses for the slot, or refused with why there's none.
func (h *Hub) requested(id string, m node.RequestRunner) {
	n, _ := h.nodeOf(id)
	if n.OneTarget {
		h.send(id, node.GrantFailed{Slot: m.Slot, Reason: node.VersionMismatch, Detail: OldAgentDetail})
		return
	}
	target, err := h.assigning().Choose(id, m.Slot, h.c.Now())
	if err != nil {
		failed := node.GrantFailed{Slot: m.Slot, Reason: node.GitHubRefused, Detail: err.Error()}
		var none assign.NoTarget
		if errors.As(err, &none) {
			failed.Reason, failed.Detail = none.Reason, none.Detail
		}
		h.send(id, failed)
		return
	}
	h.apply(registration.RunnerRequested{Node: id, NodeName: n.Name, Slot: m.Slot, Target: target, Desktop: m.Desktop, Random: random()})
}

// took notes the runners a node's report first showed holding a job,
// each of which accounts for a waiting job until its target is read again.
func (h *Hub) took(before registration.Records) {
	h.taken = h.assigning().Took(before, h.store.Hub().Records, h.c.Now())
}

// moveSlots moves idle slots to where jobs wait. The loop calls it after
// everything it does, since anything it applies, reads or lets pass can
// leave a job uncovered or a slot idle.
func (h *Hub) moveSlots() {
	waits := false
	for _, t := range h.waiting {
		waits = waits || len(t.Jobs) > 0
	}
	if h.err != nil || !waits {
		h.tried = nil
		return
	}
	s := h.assigning()
	now := h.c.Now()
	h.tried = s.Try(now)
	s.Queue.Tried = h.tried
	for _, m := range s.Moves(now) {
		h.log.Info("moving an idle slot to a target where a job waits", "node", m.Node, "slot", m.Slot, "runner", m.Runner,
			"from", m.From, "to", m.To, "repository", secret.Scrub(m.Job.Repository), "job", m.Job.ID)
		h.apply(registration.Move{Runner: m.Runner})
	}
}

// reported reports whether e brings a node's report.
func reported(e any) bool {
	_, ok := e.(pool.Reported)
	return ok
}
