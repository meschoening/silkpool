package pool

import (
	"fmt"
	"maps"
	"slices"
	"time"
)

// The Hub's own notices are in "Define Silkpool's events, audit trail,
// notices and redaction".
// They live on the Hub, while a node's own live on the node and reach
// the Hub in its mirror. Each is about a condition, so it can't be
// dismissed, and clears itself when the condition ends. Raising or
// clearing one writes nothing, except that a lost or refused target's
// entries record it.

// A Notice is a message the Hub shows about something the operator may
// need to act on, beside a node or a target. It never changes a node's
// state.
type Notice struct {
	Kind NoticeKind
	// Node is the node it's about, or empty for a target's.
	Node string
	// Target is the target it's about, for NoticeTargetLost and
	// NoticeTargetRefused.
	Target string
	// Since is when the condition began, or zero if the Hub doesn't know.
	Since time.Time
	// Detail is the plain detail: the refusal, for NoticeVersionRefused,
	// and why the Hub refuses the target, for NoticeTargetRefused.
	Detail string
	// ExcludesAll reports, for NoticeNoTarget, that the node excludes
	// every target of the Hub's, rather than that the Hub has none.
	ExcludesAll bool
}

// A NoticeKind is what one of the Hub's notices is about.
type NoticeKind int

const (
	// NoticeKeyInUse: the node's key is in use on two machines, whose
	// connections keep replacing each other. It clears only when the
	// node is removed: the operator removes it and enrolls each copy.
	NoticeKeyInUse NoticeKind = iota + 1
	// NoticeTargetLost: the Hub can no longer see the target on GitHub.
	// It clears when the Hub sees it again.
	NoticeTargetLost
	// NoticeVersionRefused: the Hub refuses the node's connections for
	// its agent's protocol version. It clears on the next connection the
	// Hub accepts.
	NoticeVersionRefused
	// NoticeNoTarget: the node serves no target, so its slots get no
	// runners: it excludes every one of the Hub's, or the Hub has none. It
	// clears when the node includes one, or the Hub is given one.
	NoticeNoTarget
	// NoticeTargetRefused: the target may serve a public repository, so
	// the Hub refuses it. It clears when the Hub serves it again.
	NoticeTargetRefused
)

func (k NoticeKind) String() string {
	switch k {
	case NoticeKeyInUse:
		return "key in use"
	case NoticeTargetLost:
		return "target lost"
	case NoticeVersionRefused:
		return "connection refused for version"
	case NoticeNoTarget:
		return "no target"
	case NoticeTargetRefused:
		return "target refused"
	}
	return fmt.Sprintf("NoticeKind(%d)", int(k))
}

// Condition reports whether a notice of kind k is about a condition, so
// it can't be dismissed. Every one of the Hub's own is.
func (k NoticeKind) Condition() bool { return true }

// Notices returns the Hub's notices, as p's state calls for them: each
// node's, in the order the nodes enrolled, then each lost or refused
// target's, by key. A tombstone has none.
func (p Pool) Notices() []Notice {
	var notices []Notice
	for _, n := range p.Nodes {
		if !n.Removed.IsZero() {
			continue
		}
		if !n.KeyInUse.IsZero() {
			notices = append(notices, Notice{Kind: NoticeKeyInUse, Node: n.ID, Since: n.KeyInUse})
		}
		if !n.Refused.IsZero() {
			notices = append(notices, Notice{Kind: NoticeVersionRefused, Node: n.ID, Since: n.Refused, Detail: n.Mismatch.Error()})
		}
		if len(p.Serves(n)) == 0 {
			notices = append(notices, Notice{Kind: NoticeNoTarget, Node: n.ID, ExcludesAll: len(p.Targets) > 0})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(p.Targets)) {
		t := p.Targets[key]
		if !t.Lost.IsZero() {
			notices = append(notices, Notice{Kind: NoticeTargetLost, Target: key, Since: t.Lost})
		}
		if !t.Refused.IsZero() {
			notices = append(notices, Notice{Kind: NoticeTargetRefused, Target: key, Since: t.Refused, Detail: t.RefusedFor.String()})
		}
	}
	return notices
}

// targetLost marks the target lost, and writes it, unless it's already
// lost. A target the pool doesn't hold is ignored.
func (a *applying) targetLost(key string) {
	t, ok := a.p.Targets[key]
	if !ok || !t.Lost.IsZero() {
		return
	}
	t.Lost = a.now
	a.putTarget(key, t)
	a.store(Entry{At: a.now, Origin: hubOrigin, What: LostTarget{Target: key}})
}

// targetRegained clears the target's lost mark, and writes it, if it was
// lost.
func (a *applying) targetRegained(key string) {
	t, ok := a.p.Targets[key]
	if !ok || t.Lost.IsZero() {
		return
	}
	t.Lost = time.Time{}
	a.putTarget(key, t)
	a.store(Entry{At: a.now, Origin: hubOrigin, What: RegainedTarget{Target: key}})
}

// targetRefused marks the target refused for e's reason, and writes it,
// unless it's already refused. A target the pool doesn't hold is
// ignored. Its lost mark is left as it is.
func (a *applying) targetRefused(e TargetRefused) {
	t, ok := a.p.Targets[e.Target]
	if !ok || !t.Refused.IsZero() {
		return
	}
	t.Refused, t.RefusedFor = a.now, e.Reason
	a.putTarget(e.Target, t)
	a.store(Entry{At: a.now, Origin: hubOrigin, What: RefusedTarget(e)})
}

// targetServed clears the target's refused mark, and writes it, if it
// was refused. Its lost mark is left as it is.
func (a *applying) targetServed(key string) {
	t, ok := a.p.Targets[key]
	if !ok || t.Refused.IsZero() {
		return
	}
	t.Refused, t.RefusedFor = time.Time{}, 0
	a.putTarget(key, t)
	a.store(Entry{At: a.now, Origin: hubOrigin, What: ServedTarget{Target: key}})
}
