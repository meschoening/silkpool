package store

import (
	"encoding/json"
	"slices"
)

// ShareTargets returns the stored form of a node, body, from before nodes
// shared the Hub's targets, as it's stored since (ADR 0028, #518). It
// serves its own target and its slots', and its list of authorized users
// is their owner's: they had one. Each runner it hosts, and each job whose
// slot is still being reset, was in its slot's target. A node that has
// none of these stays as it is.
func ShareTargets(body json.RawMessage) (json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	var was struct {
		Target      string `json:"target"`
		Scope       Scope  `json:"scope"`
		SlotTargets []struct {
			Slots  []int  `json:"slots"`
			Target string `json:"target"`
			Scope  Scope  `json:"scope"`
		} `json:"slot_targets"`
		Authorized []string                     `json:"authorized"`
		Slots      []map[string]json.RawMessage `json:"slots"`
	}
	if err := json.Unmarshal(body, &was); err != nil {
		return nil, err
	}
	for _, old := range []string{"target", "scope", "slot_targets", "authorized", "unlisted"} {
		delete(fields, old)
	}
	set := func(m map[string]json.RawMessage, name string, v any) error {
		b, err := json.Marshal(v)
		m[name] = b
		return err
	}
	var targets []Target
	add := func(t Target) {
		if t.Key != "" && !slices.ContainsFunc(targets, func(o Target) bool { return o.Key == t.Key }) {
			targets = append(targets, t)
		}
	}
	add(Target{was.Target, was.Scope})
	for _, t := range was.SlotTargets {
		add(Target{t.Target, t.Scope})
	}
	if len(targets) > 0 {
		if err := set(fields, "targets", targets); err != nil {
			return nil, err
		}
	}
	if was.Scope.Owner != "" && len(was.Authorized) > 0 {
		if err := set(fields, "lists", []List{{Owner: was.Scope.Owner, Logins: was.Authorized}}); err != nil {
			return nil, err
		}
	}
	for _, slot := range was.Slots {
		var s struct {
			Number int                        `json:"number"`
			Runner map[string]json.RawMessage `json:"runner"`
			Ended  json.RawMessage            `json:"ended"`
		}
		b, err := json.Marshal(slot)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, err
		}
		t := Target{was.Target, was.Scope}
		for _, st := range was.SlotTargets {
			if slices.Contains(st.Slots, s.Number) {
				t = Target{st.Target, st.Scope}
			}
		}
		if t.Key != "" && len(s.Runner) > 0 {
			if err := set(s.Runner, "target", t.Key); err != nil {
				return nil, err
			}
			if err := set(s.Runner, "scope", t.Scope); err != nil {
				return nil, err
			}
			if err := set(slot, "runner", s.Runner); err != nil {
				return nil, err
			}
		}
		if t.Scope != (Scope{}) && len(s.Ended) > 0 {
			if err := set(slot, "ended_scope", t.Scope); err != nil {
				return nil, err
			}
		}
	}
	if len(was.Slots) > 0 {
		if err := set(fields, "slots", was.Slots); err != nil {
			return nil, err
		}
	}
	return json.Marshal(fields)
}
