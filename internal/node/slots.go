package node

import (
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
// its first and last joined by a hyphen, such as "1-2, 5".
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
