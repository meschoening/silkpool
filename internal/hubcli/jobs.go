package hubcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/meschoening/silkpool/internal/hubops"
	"github.com/meschoening/silkpool/internal/hubsocket"
	"github.com/meschoening/silkpool/internal/wording"
)

// runJobs shows the jobs waiting for the pool, as the Hub last read them,
// and the nodes that could take each. --watch asks again every Wait and
// prints the list again when it changes; with --json each list is one
// line, for a script that wakes a node.
func runJobs(ctx context.Context, s *session, args []string) int {
	fs := s.flags("jobs", "silkpool-hub jobs [--json] [--watch]")
	watch := fs.Bool("watch", false, "")
	if _, code, ok := s.parse(fs, args, 0, 0); !ok {
		return code
	}
	if !*watch {
		var l hubops.JobList
		if code := s.ask(ctx, hubsocket.Request{Op: "jobs"}, &l); code != ExitOK || s.json {
			return code
		}
		s.printJobs(l)
		return ExitOK
	}
	var last []byte
	for {
		r, err := hubsocket.Do(ctx, s.env.Socket, s.env.ServerUID, hubsocket.Request{Op: "jobs", Version: s.env.Version})
		switch {
		case ctx.Err() != nil:
			return ExitOK
		case err != nil:
			return s.cantAsk(err)
		case r.Refused != nil || r.Error != nil:
			return s.answered(r)
		}
		var l hubops.JobList
		if err := json.Unmarshal(r.Raw, &l); err != nil {
			fmt.Fprintf(s.env.Stderr, "The Hub's reply to jobs isn't one the CLI reads: %v\n", err)
			return ExitCantAsk
		}
		if key := changed(l); !bytes.Equal(key, last) {
			if s.json {
				var b bytes.Buffer
				if err := json.Compact(&b, r.Raw); err != nil {
					b.Reset()
					b.Write(r.Raw)
				}
				fmt.Fprintln(s.env.Stdout, b.String())
			} else {
				if last != nil {
					s.out("")
				}
				s.printJobs(l)
			}
			last = key
		}
		if err := s.env.Wait(ctx); err != nil {
			return ExitOK
		}
	}
}

// changed is what a change of the waiting jobs is told by: everything
// jobs replies but when each target was last read, or last failed, which
// change with every read. Whether a target has been read at all counts.
func changed(l hubops.JobList) []byte {
	l.Targets = slices.Clone(l.Targets)
	for i := range l.Targets {
		if !l.Targets[i].Read.IsZero() {
			l.Targets[i].Read = time.Unix(0, 0)
		}
		l.Targets[i].FailedAt = time.Time{}
	}
	b, _ := json.Marshal(l)
	return b
}

// answered reports a refusal or a failure the Hub replied with, as ask
// does, and returns its exit code.
func (s *session) answered(r hubsocket.Reply) int {
	if s.json {
		s.printRaw(r.Raw)
	}
	if r.Refused != nil {
		if !s.json {
			fmt.Fprintln(s.env.Stderr, wording.Sentence(r.Refused.Message))
		}
		return ExitRefused
	}
	if !s.json {
		fmt.Fprintln(s.env.Stderr, s.failure(r.Error))
	}
	return ExitCantAsk
}

// printJobs prints the waiting jobs, then each target the Hub couldn't
// read, or hasn't yet.
func (s *session) printJobs(l hubops.JobList) {
	c := s.clock()
	if len(l.Jobs) == 0 {
		s.out("No jobs are waiting for the pool.")
	}
	for i, j := range l.Jobs {
		if i > 0 {
			s.out("")
		}
		s.out("%s · %s · %s", j.Repository, j.Workflow, j.Name)
		if j.Target != j.Repository {
			s.line("  Target", wording.Quote(j.Target))
		}
		s.line("  Runs on", "["+strings.Join(j.RunsOn, ", ")+"]")
		s.line("  Queued", fmt.Sprintf("%s, %s ago", c.When(j.Queued), wording.Duration(c.Now.Sub(j.Queued))))
		if len(j.Nodes) == 0 {
			s.line("  Nodes", fmt.Sprintf("None: no node that serves %s carries every label it asks for.", wording.Quote(j.Target)))
		}
		for k, n := range j.Nodes {
			label := ""
			if k == 0 {
				label = "  Nodes"
			}
			s.line(label, n.Name+" · "+wording.JobNode(c, n.Intent, n.ResumeAt, n.State, n.Connected))
		}
		s.line("  Stuck", j.StuckLine(c))
		s.line("  On GitHub", j.URL)
	}
	var notes []string
	for _, r := range l.Targets {
		if n := wording.Unread(c, r.Target, r.Read, r.Failed, r.FailedAt, r.Lost, r.Refused); n != "" {
			notes = append(notes, n)
		}
	}
	if len(notes) > 0 {
		s.out("")
	}
	for _, n := range notes {
		s.out("%s", n)
	}
}
