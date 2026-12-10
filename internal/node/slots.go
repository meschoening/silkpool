package node

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"

	"github.com/meschoening/silkpool/internal/availability"
)

// A SlotSet is a set of slot numbers, from 1 to availability.MaxSlotLimit.
// The zero SlotSet holds none.
type SlotSet uint64

// SlotsOf returns the set holding numbers. A number outside 1 to
// availability.MaxSlotLimit is left out.
func SlotsOf(numbers ...int) SlotSet {
	var s SlotSet
	for _, n := range numbers {
		if 1 <= n && n <= availability.MaxSlotLimit {
			s |= 1 << (n - 1)
		}
	}
	return s
}

// Has reports whether s holds slot number n.
func (s SlotSet) Has(n int) bool {
	return 1 <= n && n <= availability.MaxSlotLimit && s&(1<<(n-1)) != 0
}

// Numbers returns the slot numbers s holds, lowest first.
func (s SlotSet) Numbers() []int {
	var out []int
	for rest := uint64(s); rest != 0; rest &= rest - 1 {
		out = append(out, bits.TrailingZeros64(rest)+1)
	}
	return out
}

// Lowest returns the lowest slot number s holds, or 0 if it holds none.
func (s SlotSet) Lowest() int {
	if s == 0 {
		return 0
	}
	return bits.TrailingZeros64(uint64(s)) + 1
}

// String writes s as the slots' numbers, with each run of two or more as
// its first and last joined by a hyphen, such as "1-2, 5": the form
// ParseSlots reads.
func (s SlotSet) String() string {
	var parts []string
	numbers := s.Numbers()
	for i := 0; i < len(numbers); {
		j := i
		for j+1 < len(numbers) && numbers[j+1] == numbers[j]+1 {
			j++
		}
		if j == i {
			parts = append(parts, strconv.Itoa(numbers[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", numbers[i], numbers[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// ErrSlots refuses slots written in a way ParseSlots doesn't read.
var ErrSlots = errors.New("write slots as numbers and ranges, such as 2, 2-3 or 1,3")

// ParseSlots reads slots written as numbers and ranges joined by commas,
// such as "2", "2-3" or "1, 3-4", each from 1 to
// availability.MaxSlotLimit. A range may be written with an en dash too.
func ParseSlots(written string) (SlotSet, error) {
	var s SlotSet
	for part := range strings.SplitSeq(written, ",") {
		part = strings.TrimSpace(strings.ReplaceAll(part, "–", "-"))
		first, last, ranged := strings.Cut(part, "-")
		lo, err := slotNumber(first)
		if err != nil {
			return 0, err
		}
		hi := lo
		if ranged {
			if hi, err = slotNumber(last); err != nil {
				return 0, err
			}
		}
		if hi < lo {
			return 0, fmt.Errorf("%s runs backwards: %w", part, ErrSlots)
		}
		for n := lo; n <= hi; n++ {
			s |= SlotsOf(n)
		}
	}
	return s, nil
}

// slotNumber reads one slot number.
func slotNumber(written string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(written))
	if err != nil {
		return 0, fmt.Errorf("%q isn't a slot number: %w", strings.TrimSpace(written), ErrSlots)
	}
	if n < 1 || n > availability.MaxSlotLimit {
		return 0, fmt.Errorf("slots are numbered from 1 to %d: %w", availability.MaxSlotLimit, ErrSlots)
	}
	return n, nil
}

// A SlotTarget gives some of a node's slots a target other than the
// node's own, with what it covers.
type SlotTarget struct {
	Slots  SlotSet
	Target string
	Scope  Scope
}

// TargetOf returns the target slot number slot registers its runners in,
// and what it covers: the one SlotTargets give it, or else the node's.
func (n Node) TargetOf(slot int) (string, Scope) {
	for _, t := range n.SlotTargets {
		if t.Slots.Has(slot) {
			return t.Target, t.Scope
		}
	}
	return n.Target, n.Scope
}
