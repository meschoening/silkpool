package hubops

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/meschoening/silkpool/internal/authorized"
	"github.com/meschoening/silkpool/internal/hubstore"
	"github.com/meschoening/silkpool/internal/node"
)

// AuthorizedUsers is a GitHub connection's list of authorized users
// (ADR 0021): the GitHub logins whose jobs the nodes serving its targets
// run. Logins is empty only for an organization's connection added
// before the operator first signed in, whose nodes run no job until it
// has one. Changed reports that a change changed it.
type AuthorizedUsers struct {
	Connection string   `json:"connection"`
	Kind       string   `json:"kind"`
	Logins     []string `json:"logins"`
	Changed    bool     `json:"changed,omitempty"`
}

// authorizedOf returns c's list.
func authorizedOf(c hubstore.Connection) AuthorizedUsers {
	return AuthorizedUsers{Connection: c.Account, Kind: string(c.Kind), Logins: append([]string{}, c.Authorized...)}
}

// Authorized returns every GitHub connection's list of authorized users,
// in the order the connections were added.
func (o *Ops) Authorized(ctx context.Context) ([]AuthorizedUsers, error) {
	h, err := o.state(ctx)
	if err != nil {
		return nil, err
	}
	out := []AuthorizedUsers{}
	for _, c := range h.Connections {
		out = append(out, authorizedOf(c))
	}
	return out, nil
}

// AddAuthorized adds logins to the list of authorized users of the
// GitHub connection to connection, or of the Hub's only connection if
// it's empty. A login listed already, ignoring case, changes nothing.
// Each connected node serving one of its targets gets the new list, for
// its next job.
func (o *Ops) AddAuthorized(ctx context.Context, from node.Origin, connection string, logins []string) (AuthorizedUsers, error) {
	return o.changeAuthorized(ctx, from, connection, logins, func(_ string, have, logins []string) ([]string, error) {
		out := slices.Clone(have)
		for _, l := range logins {
			if !authorized.Listed(out, l) {
				out = append(out, l)
			}
		}
		return out, nil
	})
}

// RemoveAuthorized takes logins, ignoring case, from the list of
// authorized users of the GitHub connection to connection, or of the
// Hub's only connection if it's empty. A login that isn't listed is
// refused rather than ignored, since it's most likely a typo of one that
// is, and so is removing every login: the list is never empty.
func (o *Ops) RemoveAuthorized(ctx context.Context, from node.Origin, connection string, logins []string) (AuthorizedUsers, error) {
	return o.changeAuthorized(ctx, from, connection, logins, func(account string, have, logins []string) ([]string, error) {
		var unlisted []string
		for _, l := range logins {
			if !authorized.Listed(have, l) {
				unlisted = append(unlisted, l)
			}
		}
		if len(unlisted) > 0 {
			return nil, refuse("not-listed", "nothing changed: %s of the GitHub connection %s, whose list is %s", authorized.Unlisted(unlisted), account, listOrNone(have))
		}
		out := slices.DeleteFunc(slices.Clone(have), func(l string) bool { return authorized.Listed(logins, l) })
		if len(out) == 0 {
			return nil, refuse("empty-list", "the GitHub connection %s needs at least one authorized user, or its nodes would take no jobs: add another before removing %s", account, strings.Join(logins, ", "))
		}
		return out, nil
	})
}

// listOrNone is a list of logins in words, or "none yet".
func listOrNone(logins []string) string {
	if len(logins) == 0 {
		return "none yet"
	}
	return strings.Join(logins, ", ")
}

// changeAuthorized normalizes logins, finds the connection, and applies
// the list f makes from its account, its list and them, if it's another.
func (o *Ops) changeAuthorized(ctx context.Context, from node.Origin, connection string, logins []string, f func(account string, have, logins []string) ([]string, error)) (AuthorizedUsers, error) {
	o.changing.Lock()
	defer o.changing.Unlock()
	logins, err := authorized.Normalize(logins)
	switch {
	case errors.Is(err, authorized.ErrEmpty):
		return AuthorizedUsers{}, refuse("invalid-login", "name at least one GitHub login")
	case err != nil:
		return AuthorizedUsers{}, refuse("invalid-login", "%s", err)
	}
	h, err := o.state(ctx)
	if err != nil {
		return AuthorizedUsers{}, err
	}
	c, err := findConnection(h, connection)
	if err != nil {
		return AuthorizedUsers{}, err
	}
	out := authorizedOf(c)
	list, err := f(c.Account, c.Authorized, logins)
	if err != nil {
		return AuthorizedUsers{}, err
	}
	if slices.Equal(list, c.Authorized) {
		return out, nil
	}
	if err := o.apply(ctx, hubstore.SetAuthorized{Account: c.Account, Logins: list, Origin: from}); err != nil {
		return AuthorizedUsers{}, err
	}
	out.Logins, out.Changed = list, true
	return out, nil
}

// findConnection returns the connection to account, ignoring case, or
// the Hub's only connection if account is empty.
func findConnection(h hubstore.Hub, account string) (hubstore.Connection, error) {
	account = strings.TrimSpace(account)
	if account == "" {
		switch len(h.Connections) {
		case 0:
			return hubstore.Connection{}, refuse("unknown-connection", "the Hub has no GitHub connection yet: setup in the dashboard connects the first")
		case 1:
			return h.Connections[0], nil
		}
		var accounts []string
		for _, c := range h.Connections {
			accounts = append(accounts, c.Account)
		}
		return hubstore.Connection{}, refuse("connection-needed", "the Hub has more than one GitHub connection, so name the one to change: %s", strings.Join(accounts, ", "))
	}
	i := slices.IndexFunc(h.Connections, func(c hubstore.Connection) bool { return strings.EqualFold(c.Account, account) })
	if i < 0 {
		return hubstore.Connection{}, refusalOf(hubstore.UnknownConnection{Account: account})
	}
	return h.Connections[i], nil
}
