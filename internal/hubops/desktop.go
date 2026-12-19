package hubops

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/meschoening/silkpool/internal/availability"
	"github.com/meschoening/silkpool/internal/hubstore"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/pool"
	"github.com/meschoening/silkpool/internal/wording"
)

// Desktop jobs from the Hub's CLI are in ADR 0026: the Hub turns a Mac's
// desktop jobs on as the desktop account the Mac has, and off, as the
// dashboard does. It never names the account, forgets it, or runs
// desktop jobs without asking: only the Mac does.

// A DesktopReply is the desktop command the Hub's CLI sent a node, and
// the node's desktop jobs as it last reported them.
type DesktopReply struct {
	// NodeID is the node's ID, which the command is followed by, and Node
	// its name.
	NodeID string `json:"node_id"`
	Node   string `json:"node"`
	// ID is the command's, and State where it is.
	ID    string       `json:"id"`
	State CommandState `json:"state"`
	// RefusedBecause says why the node refused it, while State is
	// refused. It isn't "refused", which the Hub's socket keeps for its
	// own refusals.
	RefusedBecause string `json:"refused_because,omitempty"`
	// On, Account and Auto are the node's desktop jobs, as it last
	// reported them: Account is its desktop account, or empty for none,
	// and Auto is kept while they're off.
	On      bool   `json:"on"`
	Account string `json:"account,omitempty"`
	Auto    bool   `json:"auto,omitempty"`
	// Line is the node's Desktop jobs line, as its page shows it.
	Line string `json:"line"`
}

// SetDesktop sends the node named name the command that turns its
// desktop jobs on, as its desktop account, based on the revision it last
// reported, or off, from from, as Command does, and returns it, sending.
// The node is found once, and sent the command by its ID, so a rename
// meanwhile can't send it to another node.
func (o *Ops) SetDesktop(ctx context.Context, from node.Origin, name string, on bool) (DesktopReply, error) {
	h, err := o.state(ctx)
	if err != nil {
		return DesktopReply{}, err
	}
	n, err := findNode(h, strings.TrimSpace(name))
	if err != nil {
		return DesktopReply{}, err
	}
	e := availability.SetDesktop{}
	if on {
		e = availability.SetDesktop{Base: n.Mirror.Availability.Revision, On: true}
	}
	c, err := o.send(ctx, nodeWithID(n.ID), DesktopCommand, func(id string) node.Event { return node.Command{ID: id, Origin: from, Event: e} })
	if err != nil {
		return DesktopReply{}, err
	}
	return o.FollowDesktop(ctx, n.ID, c.ID)
}

// Desktop sends the node with ID id the desktop command e, from from, as
// Command does: turning desktop jobs on as its desktop account, off, or
// running them without asking off. The dashboard's desktop forms post the
// ID of the node their page showed, so a rename since can't send it to
// another node that took the name. It returns the node's name as the
// command was sent, or refused, for the page that follows; a node with
// no such ID has none.
func (o *Ops) Desktop(ctx context.Context, from node.Origin, id string, e availability.Event) (string, error) {
	if kind, _ := kindOf(e); kind != DesktopCommand {
		return "", fmt.Errorf("hubops: %T isn't a desktop command", e)
	}
	var name string
	find := func(h hubstore.Hub) (pool.Node, error) {
		n, err := nodeWithID(id)(h)
		name = n.Name
		return n, err
	}
	_, err := o.send(ctx, find, DesktopCommand, func(cid string) node.Event { return node.Command{ID: cid, Origin: from, Event: e} })
	return name, err
}

// nodeWithID finds the node with id, unless it's a tombstone.
func nodeWithID(id string) func(hubstore.Hub) (pool.Node, error) {
	return func(h hubstore.Hub) (pool.Node, error) {
		n, ok := byID(h, id)
		if !ok || !n.Removed.IsZero() {
			return pool.Node{}, refuse("unknown-node", "the Hub has no node with the ID %s", id)
		}
		return n, nil
	}
}

// DesktopUnknown is where a desktop command the Hub's CLI follows is
// once the Hub no longer follows it, having sent the node another
// command, or restarted, and the replies the node keeps don't hold its:
// the Hub can't tell what came of it.
const DesktopUnknown CommandState = "unknown"

// FollowDesktop returns where the desktop command with ID id that the
// node with ID nodeID was sent is, and its desktop jobs as its reply
// left them, or, until it replies, as it last reported them. Once the
// Hub no longer follows it, having sent the node another command,
// restarted, or removed the node, the node's kept replies say what came
// of it, or, without its reply, it's DesktopUnknown.
func (o *Ops) FollowDesktop(ctx context.Context, nodeID, id string) (DesktopReply, error) {
	h, err := o.state(ctx)
	if err != nil {
		return DesktopReply{}, err
	}
	// A removed node's tombstone keeps the replies it last reported,
	// which say what came of the command.
	n, ok := byID(h, nodeID)
	if !ok {
		return DesktopReply{}, refuse("unknown-node", "the Hub has no node with the ID %s", nodeID)
	}
	var c Command
	if n.Removed.IsZero() {
		c = o.commandOf(n)
	}
	if c.ID != id {
		c = Command{ID: id, State: DesktopUnknown}
		if i := slices.IndexFunc(n.Mirror.Replies, func(r node.Reply) bool { return r.ID == id }); i >= 0 {
			c.Reply, c.State = n.Mirror.Replies[i], CommandApplied
			if c.Reply.Refused != nil {
				c.State = CommandRefused
			}
		}
	}
	// Once the node has replied, its desktop jobs are as the reply left
	// them, not as a later report says, which a change since could reach.
	m := n.Mirror
	if c.Reply.ID == c.ID && (c.State == CommandApplied || c.State == CommandConfirmed || c.State == CommandRefused) {
		m.Availability = c.Reply.Settings
	}
	d := m.Availability.Desktop
	r := DesktopReply{NodeID: n.ID, Node: n.Name, ID: c.ID, State: c.State, On: d.On, Account: d.Account, Auto: d.Auto,
		Line: wording.View{Node: m, Name: n.Name}.Desktop()}
	if c.State == CommandRefused && c.Reply.Refused != nil {
		r.RefusedBecause = c.Reply.Refused.Error()
	}
	return r, nil
}
