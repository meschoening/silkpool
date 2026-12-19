package wording

import (
	"fmt"
	"time"
)

// JobNode says what a node that could take a waiting job is doing, from
// its intent, its resume time, its state and its connection: "On duty ·
// Busy · connected", "Paused until 7:30 AM · Last known: Drained · not
// connected", or that it hasn't reported yet.
func JobNode(c Clock, intent string, resumeAt time.Time, state string, connected bool) string {
	if intent == "" {
		return "hasn't reported yet"
	}
	if !resumeAt.IsZero() {
		intent += " until " + c.When(resumeAt)
	}
	connection := "connected"
	if !connected {
		state, connection = "Last known: "+state, "not connected"
	}
	return intent + " · " + state + " · " + connection
}

// Unread says what keeps the Hub from reading a target's waiting jobs
// now, or "" if nothing does: it's lost or refused, its last read
// failed, after a read that didn't or with none since the Hub started,
// or the Hub hasn't read it yet.
func Unread(c Clock, target string, read time.Time, failed string, failedAt, lost, refused time.Time) string {
	target = Quote(target)
	switch {
	case !lost.IsZero():
		return fmt.Sprintf("%s is a lost target, so the Hub doesn't read its jobs.", target)
	case !refused.IsZero():
		return fmt.Sprintf("%s is a refused target, so the Hub doesn't read its jobs.", target)
	case failed != "" && read.IsZero():
		return fmt.Sprintf("The Hub couldn't read the jobs of %s %s: %s", target, c.At(failedAt), Sentence(failed))
	case failed != "":
		return fmt.Sprintf("The Hub couldn't read the jobs of %s %s, so they're as it read them %s: %s", target, c.At(failedAt), c.At(read), Sentence(failed))
	case read.IsZero():
		return fmt.Sprintf("The Hub hasn't read the jobs of %s yet.", target)
	}
	return ""
}
