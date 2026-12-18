package wording

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/meschoening/silkpool/internal/node"
)

// The words of a slot's wait for every slot to be idle (#492): what it
// waits for, as "for slot 3's job to finish", and what then happens, so
// every surface can say "Slot 1 waits for slot 3's job to finish, so the
// service account can be cleaned."

// waitsFor is what a wait on the slots on waits for, read from the
// node: "for slot 3's job to finish" while each holds a job, "for slot
// 3's idle runner to retire" while each holds an idle runner, and
// otherwise "for slot 3 to be idle".
func (v View) waitsFor(on node.SlotSet) string {
	numbers := on.Numbers()
	if len(numbers) == 0 {
		return "for every slot to be idle"
	}
	jobs, idle := 0, 0
	named := numbersOf(on)
	for _, n := range numbers {
		for _, s := range v.Node.Slots {
			switch {
			case s.Number != n || s.Phase != node.Hosting:
			case s.Runner.Job != "":
				jobs++
			default:
				idle++
			}
		}
	}
	one := len(numbers) == 1
	switch {
	case jobs == len(numbers) && one:
		return fmt.Sprintf("for slot %s's job to finish", named[0])
	case jobs == len(numbers):
		return fmt.Sprintf("for the jobs in slots %s to finish", list(named))
	case idle == len(numbers) && one:
		return fmt.Sprintf("for slot %s's idle runner to retire", named[0])
	case idle == len(numbers):
		return fmt.Sprintf("for the idle runners in slots %s to retire", list(named))
	case one:
		return fmt.Sprintf("for slot %s to be idle", named[0])
	}
	return fmt.Sprintf("for slots %s to be idle", list(named))
}

// waitsSo is what a wait for why is for, as "the service account can be
// cleaned".
func waitsSo(why node.WaitReason) string {
	if why == node.WaitsForCache {
		return "a cache folder of a target the node no longer serves can be deleted"
	}
	return "the service account can be cleaned"
}

// waitThen is a waiting slot's row's second line: what happens once the
// wait ends.
func waitThen(why node.WaitReason) string {
	if why == node.WaitsForCache {
		return "Then Silkpool deletes a cache folder of a target the node no longer serves"
	}
	return "Then Silkpool cleans the service account"
}

// waitsWhile is what a wait for why waits on once no slot holds a
// runner: the clean or the tidy it was for, as "while Silkpool cleans
// the service account".
func waitsWhile(why node.WaitReason) string {
	if why == node.WaitsForCache {
		return "while Silkpool deletes a cache folder of a target the node no longer serves"
	}
	return "while Silkpool cleans the service account"
}

// Waits says what the node's waiting slots wait for, and why, in a
// sentence: "Slot 1 waits for slot 3's job to finish, so the service
// account can be cleaned." The slots waiting longest come first, and
// those waiting with them for the same reason are named with them. Once
// no slot holds a runner, it says the clean or the tidy runs: "Slot 1
// waits while Silkpool cleans the service account." It's empty while no
// slot waits.
func (v View) Waits() string {
	var waiting []node.Slot
	for _, s := range v.Node.Slots {
		if s.Wait.For != 0 {
			waiting = append(waiting, s)
		}
	}
	if len(waiting) == 0 {
		return ""
	}
	slices.SortStableFunc(waiting, func(a, b node.Slot) int { return a.Wait.Since.Compare(b.Wait.Since) })
	first := waiting[0].Wait
	var who node.SlotSet
	on := first.On
	for _, s := range waiting {
		if s.Wait.For == first.For {
			who |= node.SlotsOf(s.Number)
			on |= s.Wait.On
		}
	}
	on &^= who
	subject := "Slot " + who.String() + " waits"
	if len(who.Numbers()) > 1 {
		subject = "Slots " + list(numbersOf(who)) + " wait"
	}
	if on == 0 {
		return fmt.Sprintf("%s %s.", subject, waitsWhile(first.For))
	}
	return fmt.Sprintf("%s %s, so %s.", subject, v.waitsFor(on), waitsSo(first.For))
}

// waitedSince is when the node's longest wait began.
func (v View) waitedSince() time.Time {
	var since time.Time
	for _, s := range v.Node.Slots {
		if w := s.Wait; w.For != 0 && (since.IsZero() || w.Since.Before(since)) {
			since = w.Since
		}
	}
	return since
}

// numbersOf writes s's numbers.
func numbersOf(s node.SlotSet) []string {
	var out []string
	for _, n := range s.Numbers() {
		out = append(out, strconv.Itoa(n))
	}
	return out
}
