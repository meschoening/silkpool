package node

import "time"

// A free slot the node doesn't want isn't prepared, so nothing would find
// that what its exposure check hit is gone, or is now something else
// (#508). So while such a slot's failure is SlotExposed, the node asks
// for the exposure check alone: first at the failure's RetryAt, then on
// the same Backoff, until one passes.

// A Recheck is the exposure checks of a slot that's free, unwanted and
// failing with SlotExposed, since its last preparation. It's zero
// otherwise. The checks leave the failure's Attempts and RetryAt to the
// preparations, so once the slot is wanted again it's prepared when it
// would have been without them.
type Recheck struct {
	// Checks counts those that have ended without passing.
	Checks int
	// At is when the next is due, or zero before the first has ended,
	// which is due at the failure's RetryAt.
	At time.Time
	// Asked is when the one under way was asked for, or zero while none
	// is.
	Asked time.Time
}

// rechecked reports whether s is a slot the node asks exposure checks of:
// one that's free and unwanted, and failing with SlotExposed.
func (n Node) rechecked(s Slot) bool {
	return s.Phase == Free && s.Failure.Reason == SlotExposed && !n.wants(s) && !n.Removal.Started
}

// recheckAt returns when s's next exposure check is due, or zero while
// one is under way.
func (s Slot) recheckAt() time.Time {
	switch {
	case !s.Recheck.Asked.IsZero():
		return time.Time{}
	case s.Recheck.At.IsZero():
		return s.Failure.RetryAt
	}
	return s.Recheck.At
}

// Awaits reports whether e is the result of the exposure check n waits
// for in its slot, rather than one that comes late.
func (n Node) Awaits(e ExposureChecked) bool {
	for _, s := range n.Slots {
		if s.Number == e.Slot {
			return n.rechecked(s) && !s.Recheck.Asked.IsZero() && s.Recheck.Asked.Equal(e.Asked)
		}
	}
	return false
}

// exposureChecked records the result of a slot's exposure check. One
// that passed ends the failure, one that found something gives the
// failure its detail, and one that couldn't run says nothing, so the
// failure stays as it is.
func (a *applying) exposureChecked(e ExposureChecked) {
	if !a.n.Awaits(e) {
		return
	}
	s := a.slot(e.Slot, Free)
	if e.Outcome == CheckPassed {
		s.Failure, s.Recheck = Failure{}, Recheck{}
		return
	}
	if e.Outcome == CheckFound {
		s.Failure.Detail = e.Detail
	}
	checks := s.Recheck.Checks + 1
	s.Recheck = Recheck{Checks: checks, At: a.now.Add(Backoff(s.Failure.Attempts + checks))}
}

// recheck asks for s's exposure check, if it needs one, once it's due.
func (a *applying) recheck(s *Slot) {
	if !a.n.rechecked(*s) || !s.Recheck.Asked.IsZero() || a.now.Before(s.recheckAt()) {
		return
	}
	s.Recheck.Asked = a.now
	a.emit(CheckExposure{Slot: s.Number, Asked: a.now})
}
