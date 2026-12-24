// Package pool is the pure core of the Hub's view of its nodes: their
// enrollment, whether each is connected, the mirror of its reports, the
// commands the Hub has sent it, the outbox entries it has delivered, and
// its removal. The decisions behind it are in "Define node enrollment,
// removal, identity and Hub-agent transport".
//
// It's the Hub's half of that decision, beside package registration,
// which keeps the runners the Hub mints, and package node, which is the
// agent's half. The Hub's targets are one list, and a node serves every
// one of them but those it excludes (ADR 0028). The pool sends each node
// its Hub settings: the targets it serves, what they cover, their
// accounts' lists of authorized users, and the newest runner version
// package runnerapp picks for them.
//
// It writes the Hub's history, keeps each node's last seen, and raises
// the Hub's own notices, as "Define Silkpool's events, audit trail,
// notices and redaction"
// and ADR 0012 decide. A node's outbox entries reach history through
// it, marked late if they happened before the connection that delivered
// them. The Hub writes its own for connections, enrollment and removal,
// its targets, the operator's settings changes and sign-ins, and prunes
// history daily.
//
// Everything here is a function of (pool, event, now). The Hub applies
// an event for everything it learns from its nodes and its operator,
// saves the Pool that comes back with the history it asks for, and only
// then carries out the effects. It applies a Tick at each WakeAt.
// Nothing reads the clock, sleeps or does I/O.
//
// What the Hub keeps of its codes and nodes, and the node names it
// accepts, are in "Define what the Hub and the agent persist".
package pool

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/runnerapp"
)

// A Pool is the Hub's nodes, and the codes that enroll new ones.
type Pool struct {
	// Nodes are in the order they enrolled, tombstones included. Each
	// name is unique among the nodes that aren't tombstones, ignoring
	// case.
	Nodes []Node
	// Codes are the enrollment codes the Hub has made, oldest first, for
	// CodeRetention after each was made.
	Codes []Code
	// Targets are what the pool keeps of each target the Hub holds, by
	// its key, to send its nodes their Hub settings and to raise the
	// notice of a lost target. Order is their keys, in the order the
	// operator added them, which is the order of the list (Held).
	Targets map[string]Target
	Order   []string
	// Protocol is the version of the Hub-agent protocol the Hub speaks,
	// as of its latest start.
	Protocol int
	// KeepHistory is the Hub's history setting, in days: zero for
	// DefaultKeepHistory, or KeepForever.
	KeepHistory int
	// PruneAt is when the Hub next prunes its history, or zero before it
	// first starts. It isn't stored: every start prunes.
	PruneAt time.Time
	// Alive is the latest time the Hub noted it was running, once every
	// AliveEvery, or zero before it first starts. The next start tells
	// from it how long the Hub was down.
	Alive time.Time
	// SignInsRefused holds when the Hub last wrote a refused sign-in for
	// each GitHub login, in lower case, for SignInRefusedEvery after it.
	SignInsRefused map[string]time.Time
}

// AliveEvery is how often the Hub notes that it's alive, waking to do so,
// so it knows to the minute how long it was down.
const AliveEvery = time.Minute

// A Target is what the pool keeps of one target. The Hub's own record of
// the target, with its GitHub connection, is the store's.
type Target struct {
	// Scope is what the target covers, which the node needs to tell its
	// own runs from others'.
	Scope node.Scope
	// RunnerApp is the target's runner version, as package runnerapp
	// last changed it, or zero until it has found one.
	RunnerApp runnerapp.Version
	// Lost is when the target became a lost target, or zero while the Hub
	// can see it on GitHub.
	Lost time.Time
	// Refused is when the target became a refused target, or zero while
	// the Hub serves it, and RefusedFor why. A target can be both lost
	// and refused, and the Hub serves it only once it's neither.
	Refused    time.Time
	RefusedFor Refusal
	// Authorized is the list of authorized users of the target's GitHub
	// connection (ADR 0021), which its nodes enforce, or nil if it has
	// none. The Hub's store keeps it, with the connection.
	Authorized []string
}

// Served reports whether the Hub serves t: it's neither lost nor
// refused.
func (t Target) Served() bool { return t.Lost.IsZero() && t.Refused.IsZero() }

// A Refusal is why the Hub refuses a target: it may serve a public
// repository, which Silkpool never serves.
type Refusal int

const (
	// RepositoryPublic: a repository target's repository is public.
	RepositoryPublic Refusal = iota + 1
	// GroupAllowsPublic: an organization target's runner group allows
	// public repositories.
	GroupAllowsPublic
)

func (r Refusal) String() string {
	switch r {
	case RepositoryPublic:
		return "repository public"
	case GroupAllowsPublic:
		return "runner group allows public repositories"
	}
	return fmt.Sprintf("Refusal(%d)", int(r))
}

// Held returns the keys of the Hub's targets, in the order of its list.
// One Order doesn't name comes after those it does, by key.
func (p Pool) Held() []string {
	var keys []string
	for _, key := range p.Order {
		if _, ok := p.Targets[key]; ok {
			keys = append(keys, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(p.Targets)) {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// Serves returns the keys of the targets n serves, in the order of the
// Hub's list: every one n doesn't exclude, lost and refused ones too.
func (p Pool) Serves(n Node) []string {
	return slices.DeleteFunc(p.Held(), n.Excludes)
}

// Excludes reports whether n excludes the target key.
func (n Node) Excludes(key string) bool { return slices.Contains(n.Excluded, key) }

// A Code is an enrollment code. Holding it is the approval for one
// machine to enroll: there's no queue of machines waiting in the Hub.
type Code struct {
	// ID names the code, as the Hub keys it and as code list and code
	// revoke show it: random, but not secret, so it enrolls nothing.
	ID string
	// Hash is the hash of the code's secret, which an enrollment is
	// matched by. The code the operator copies bundles the secret with
	// the Hub's URL and identity, and the core never sees any of them.
	Hash Hash
	// Made is when the Hub made it. It expires CodeLifetime later.
	Made time.Time
	// Used is the ID of the node that enrolled with it, or empty while
	// it's unused. A code enrolls one machine.
	Used string
	// Revoked reports that the operator revoked it before it was used.
	Revoked bool
}

// A Hash is the SHA-256 hash of an enrollment code's secret. The Hub
// keeps only the hash, so a copy of its database can't enroll a machine.
type Hash [sha256.Size]byte

// A Node is the Hub's record of one node.
type Node struct {
	// ID is the node's ID, which the Hub assigns when it enrolls: opaque
	// and permanent.
	ID string
	// Name is the node's name, which the Hub owns. It starts as the name
	// the machine asked for when it enrolled, and keeps to node.CheckName.
	Name string
	// Key is the node's public key, as it presented it when it enrolled.
	// The Hub checks each connection's signature against it, and a
	// tombstone keeps it.
	Key string
	// Excluded are the Hub's targets the node excludes, a Hub-owned
	// setting, in the order it excluded them. It serves every other one,
	// and one added later (ADR 0028).
	Excluded []string
	// OneTarget reports that the node's agent, as it last connected, is
	// from before nodes shared the Hub's targets: it can't be told which
	// target a runner is in, or keep a list of authorized users for each
	// account. The Hub grants it no runners, and sends it no Hub settings
	// unless it has no target (lacksTarget), so it keeps what it has until
	// it's upgraded.
	OneTarget bool
	// Connected reports that the node holds a live, authenticated
	// connection. A node that isn't connected shows as Last known, and
	// the Hub sends it nothing.
	Connected bool
	// ConnectedAt is when the Hub accepted the connection the node holds,
	// or zero if it isn't connected. An outbox entry that happened
	// before it is late.
	ConnectedAt time.Time
	// Dropped reports that the node's latest connection ended while the
	// Hub was running, so the gap until it reconnects is written to
	// history when it does. A connection that ends because the Hub goes
	// down leaves it unset: "Hub started" stands for every such gap.
	Dropped bool
	// Seen is the node's last seen: the last time the Hub heard anything
	// from it, pings included, or zero if it never has. A node that isn't
	// connected shows "Not connected since" it.
	Seen time.Time
	// Platform is the platform the node's agent stated when it last
	// connected, which picks the SHA-256 of its runner application: one
	// of runnerapp.Platforms, UnknownPlatform for any other, or empty if
	// it has never connected.
	Platform runnerapp.Platform
	// Mirror is the node as it last reported itself. Nothing else
	// changes it: the Hub never updates it ahead of a report.
	Mirror node.Node
	// Sent holds the IDs of the commands sent on the current connection
	// that haven't been replied to.
	Sent []string
	// NotConfirmed holds the IDs of the commands whose connection ended
	// before their reply. They show as "Not confirmed" until the node's
	// next report, and resending one with its ID is safe.
	NotConfirmed []string
	// Stored is the sequence number of the newest outbox entry the Hub
	// has stored.
	Stored int64
	// Removing reports that the node's removal has started, which can't
	// be undone.
	Removing bool
	// Remove is the Remove sent to the node, sent again, with the same
	// ID, on each connection that replaces the one it went out on.
	Remove node.Remove
	// Removed is when the node became a tombstone, or zero if it isn't
	// one. A tombstone's key is revoked for good and its name is freed,
	// and its history is kept for audit.
	Removed time.Time
	// Replaced holds when the node's connection was replaced by a newer
	// one, oldest first: the latest replacement, and those within
	// KeyInUseWindow before it.
	Replaced []time.Time
	// Refused is when the Hub began refusing the node's connections for
	// their protocol version, and Mismatch the versions, or zero while it
	// accepts them. WrongKey is when it began refusing connections that
	// name the node without proving its key, or zero. Each is an episode
	// that lasts until the Hub accepts a connection, and writes one entry,
	// not one per retry. Another mismatch starts a new version episode.
	Refused  time.Time
	Mismatch VersionMismatch
	WrongKey time.Time
	// KeyInUse is when the Hub raised the notice "This node's key is in
	// use on two machines", or zero if it hasn't. The notice stays: the
	// operator removes the node and enrolls each copy.
	KeyInUse time.Time
}
