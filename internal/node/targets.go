package node

import (
	"slices"
	"strings"
)

// The targets a node serves are in "Share every node across the Hub's
// repositories" (#518), recorded as ADR 0028. The Hub holds one list of
// targets, and a node serves every one of them but those it excludes. A
// slot has no target of its own: the Hub chooses one for each runner as
// it mints it, and says which in the grant.

// A Target is a target a node serves, by the Hub's key for it, with what
// it covers.
type Target struct {
	Key   string
	Scope Scope
}

// An AuthorizedList is the list of authorized users of one GitHub
// account's connection (ADR 0021): the node runs a job of one of Owner's
// repositories only if its people are all among Logins.
type AuthorizedList struct {
	Owner  string
	Logins []string
}

// target returns the target key names, if n serves it.
func (n Node) target(key string) (Target, bool) {
	i := slices.IndexFunc(n.Targets, func(t Target) bool { return t.Key == key })
	if i < 0 {
		return Target{}, false
	}
	return n.Targets[i], true
}

// listed reports whether n holds a list of authorized users for the
// account t belongs to, without which it takes no runner there.
func (n Node) listed(t Target) bool {
	return slices.ContainsFunc(n.Authorized, func(l AuthorizedList) bool {
		return len(l.Logins) > 0 && strings.EqualFold(l.Owner, t.Scope.Owner)
	})
}

// takes reports whether n takes runners in the target key: it serves it,
// and holds its account's list.
func (n Node) takes(key string) bool {
	t, ok := n.target(key)
	return ok && !n.OlderHub && n.listed(t)
}

// NoListDetail is the detail of a slot that takes no runner because the
// Hub sent the node no list of authorized users for any account whose
// targets it serves (ADR 0021). The reason is VersionMismatch, which
// every Hub reads.
const NoListDetail = "The Hub sent this node no list of authorized GitHub users, so it takes no jobs. Set the list for its targets' GitHub connections in the Hub's Settings."

// OlderHubDetail is the detail of a slot that takes no runner because the
// Hub is from before nodes shared its targets (ADR 0028), so it can't say
// which target a runner is in. The reason is VersionMismatch.
const OlderHubDetail = "Upgrade Silkpool on the Hub: this version of Silkpool runs jobs for every target the Hub shares, and the Hub's version can't say which target a runner is for."

// unserved returns why n takes no runner in any target though it serves
// some, as a slot's failure's detail, or "": its Hub is an older one, or
// sent it no list for any of their accounts.
func (n Node) unserved() string {
	switch {
	case n.OlderHub:
		return OlderHubDetail
	case len(n.Targets) > 0 && !slices.ContainsFunc(n.Targets, n.listed):
		return NoListDetail
	}
	return ""
}

// settings keeps the Hub-owned settings e brings. An older Hub's say only
// that it's one, beside the runner application it wants: the node keeps
// the targets and lists it has, so its cache's folders stay.
func (a *applying) settings(e HubSettings) {
	n := a.n
	was := n.Authorized
	n.OlderHub = e.OlderHub
	if !e.OlderHub {
		n.Targets, n.Excluded, n.Authorized = slices.Clone(e.Targets), slices.Clone(e.Excluded), cloneLists(e.Authorized)
	}
	a.wanted(e.RunnerApp)
	if !slices.EqualFunc(was, n.Authorized, sameList) {
		// The file the hook reads always follows the Hub. The agent hands
		// the slots the node's lists itself as it starts.
		a.emit(SetAuthorized{Lists: cloneLists(n.Authorized)})
	}
	if n.unserved() != "" {
		return
	}
	// A slot that waited for these settings prepares at once.
	for i := range n.Slots {
		if s := &n.Slots[i]; s.Phase == Free && (s.Failure.Detail == NoListDetail || s.Failure.Detail == OlderHubDetail) {
			s.Failure.RetryAt = a.now
		}
	}
}

// unservedSlot fails s because n takes no runner in any target.
func (a *applying) unservedSlot(s *Slot) { a.fail(s, VersionMismatch, a.n.unserved()) }

func sameList(a, b AuthorizedList) bool {
	return a.Owner == b.Owner && slices.Equal(a.Logins, b.Logins)
}

func cloneLists(lists []AuthorizedList) []AuthorizedList {
	lists = slices.Clone(lists)
	for i := range lists {
		lists[i].Logins = slices.Clone(lists[i].Logins)
	}
	return lists
}
