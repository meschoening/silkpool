package wording

import (
	"fmt"
	"strings"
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

// A StuckNode is a node that could take a waiting job, but is stuck: it
// isn't connected, and was last seen at Seen, or, with no Seen, it's
// Degraded, with Failure, a failure's title.
type StuckNode struct {
	Name    string
	Failure string
	Seen    time.Time
}

// StuckJob says that no node can take a waiting job now, and why, from
// the stuck nodes that could take it, or none if no node matches it: "No
// node can take it now. win-vm is Degraded: Slot can't start."
func (c Clock) StuckJob(nodes []StuckNode) string {
	return "No node can take it now. " + c.stuck(nodes, "it asks")
}

// StuckJobs says that no node can take n jobs waiting in repository, and
// why, as StuckJob does, and how long the oldest, queued at queued, has
// waited: "1 job in acme/app is waiting, and no node can take it.
// win-vm is Degraded: Slot can't start. Queued 21 min ago."
func (c Clock) StuckJobs(n int, repository string, nodes []StuckNode, queued time.Time) string {
	are, them, ask, oldest := "is", "it", "it asks", "Queued"
	if n > 1 {
		are, them, ask, oldest = "are", "them", "they ask", "The oldest was queued"
	}
	return fmt.Sprintf("%s in %s %s waiting, and no node can take %s. %s %s %s ago.",
		plural(n, "job"), repository, are, them, c.stuck(nodes, ask), oldest, Duration(c.Now.Sub(queued)))
}

// stuck says what's wrong with each of nodes, or, with none, that no node
// carries every label the jobs ask for.
func (c Clock) stuck(nodes []StuckNode, ask string) string {
	if len(nodes) == 0 {
		return fmt.Sprintf("No node carries every label %s for.", ask)
	}
	var out []string
	for _, n := range nodes {
		if n.Seen.IsZero() {
			out = append(out, fmt.Sprintf("%s is Degraded: %s.", n.Name, n.Failure))
		} else {
			out = append(out, fmt.Sprintf("%s isn't connected, last seen %s ago.", n.Name, Duration(c.Now.Sub(n.Seen))))
		}
	}
	return strings.Join(out, " ")
}
