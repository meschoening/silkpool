// Package authorized is the check that a node's runners run only
// authorized GitHub users' jobs (ADR 0021). The Hub keeps a list of
// GitHub logins for each GitHub connection and sends it to the nodes
// serving that connection's targets. A node keeps one for each account
// whose targets it serves (ADR 0028), and enforces it with the runner
// application's job-started hook, which the runner runs before any step
// of a job: a job runs only if its actor, its triggering actor and, for a
// pull_request* event, its pull request's author are all on the list of
// the account that owns its repository.
//
// The hook is a script the agent writes in each slot's folder (Script),
// which the runner runs with its own Node.js. It runs silkpool in its
// hidden Mode, as the service account, which decides (Hook). On anything
// but silkpool's yes, the script kills the job's Worker, its parent:
// a hook that only fails leaves the runner running later steps whose
// `if:` still holds, such as `if: always()`, and actions' `pre:` steps.
package authorized

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Mode is the hidden first argument that runs silkpool as the
// job-started hook: `silkpool job-started <list file> <runner root>`.
const Mode = "job-started"

// The files the agent writes in a slot's folder, which root owns and the
// service account can read but not change, and the record the hook
// writes in a runner's `_diag` folder when it refuses a job.
const (
	// ListFile holds the node's lists, each an account's: a line naming
	// it, then one login a line.
	ListFile = "authorized-users"
	// HookFile is the hook script, which ACTIONS_RUNNER_HOOK_JOB_STARTED
	// names.
	HookFile = "job-started.js"
	// RefusalFile is the hook's record of a job it refused, in the runner
	// root's `_diag` folder, which the slot's reset reads.
	RefusalFile = "silkpool-refused.json"
)

// HookVar is the runner application's variable that names its
// job-started hook, which the listener passes on to its Worker.
const HookVar = "ACTIONS_RUNNER_HOOK_JOB_STARTED"

// Refused is the hook's exit code for a refused job.
const Refused = 3

// login is the form of a GitHub login: letters, digits and hyphens, not
// first, at most 39 characters, or an App's bot, such as
// dependabot[bot]. It's looser than GitHub's rule for new accounts,
// which older ones may break.
var login = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}(\[bot\])?$`)

// ErrEmpty refuses an empty list: it would refuse every job.
var ErrEmpty = errors.New("the list needs at least one GitHub login")

// CheckLogin refuses what isn't a GitHub login.
func CheckLogin(s string) error {
	if !login.MatchString(s) {
		return fmt.Errorf("%q isn't a GitHub login: use letters, digits and hyphens, or a bot such as dependabot[bot]", s)
	}
	return nil
}

// Normalize returns logins without surrounding space or an @ in front,
// each once, ignoring case, in their first order. It refuses one that
// isn't a GitHub login, and an empty list.
func Normalize(logins []string) ([]string, error) {
	var out []string
	for _, l := range logins {
		l = strings.TrimPrefix(strings.TrimSpace(l), "@")
		if err := CheckLogin(l); err != nil {
			return nil, err
		}
		if !Listed(out, l) {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return nil, ErrEmpty
	}
	return out, nil
}

// Listed reports whether login is on list, ignoring case as GitHub does.
func Listed(list []string, login string) bool {
	return slices.ContainsFunc(list, func(l string) bool { return strings.EqualFold(l, login) })
}

// A Job is who a job is for, as the runner tells its hook: its actor,
// triggering actor and, for a pull_request* event, its pull request's
// author.
type Job struct {
	Actor           string `json:"actor"`
	TriggeringActor string `json:"triggering_actor"`
	// Event is the event that started the run, such as push.
	Event string `json:"event"`
	// PullRequestAuthor is the pull request's author, from the event's
	// payload, for a pull_request* event, or empty.
	PullRequestAuthor string `json:"pull_request_author,omitempty"`
}

// A Refusal is the hook's record of a job it refused: who the job was
// for, and the ones not on the list, each once, in the order actor,
// triggering actor, author. Unlisted is empty when the node had no list.
type Refusal struct {
	Job
	Unlisted []string `json:"unlisted"`
}

// ReadJob reads who the job is for from the hook's environment:
// GITHUB_ACTOR, GITHUB_TRIGGERING_ACTOR, GITHUB_EVENT_NAME and, for a
// pull_request* event, the pull request's author from the event payload
// at GITHUB_EVENT_PATH. The runner sets them from GitHub's own context,
// after anything the job's workflow sets.
func ReadJob(getenv func(string) string, open func(string) (io.ReadCloser, error)) (Job, error) {
	j := Job{Actor: getenv("GITHUB_ACTOR"), TriggeringActor: getenv("GITHUB_TRIGGERING_ACTOR"), Event: getenv("GITHUB_EVENT_NAME")}
	if !strings.HasPrefix(j.Event, "pull_request") {
		return j, nil
	}
	path := getenv("GITHUB_EVENT_PATH")
	if path == "" {
		return j, errors.New("the runner named no event payload for a pull request's event")
	}
	f, err := open(path)
	if err != nil {
		return j, fmt.Errorf("can't read the event payload: %w", err)
	}
	defer f.Close()
	var payload struct {
		PullRequest *struct {
			User struct {
				Login string `json:"login"`
			} `json:"user"`
		} `json:"pull_request"`
	}
	if err := json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&payload); err != nil {
		return j, fmt.Errorf("can't read the event payload: %w", err)
	}
	if payload.PullRequest == nil {
		return j, errors.New("the event payload names no pull request")
	}
	j.PullRequestAuthor = payload.PullRequest.User.Login
	return j, nil
}

// Check returns nil if every one of j's people is on list, or else the
// refusal naming the ones who aren't. One the runner didn't name is
// refused as unlisted, by an empty name.
func Check(list []string, j Job) *Refusal {
	people := []string{j.Actor, j.TriggeringActor}
	if strings.HasPrefix(j.Event, "pull_request") {
		people = append(people, j.PullRequestAuthor)
	}
	var unlisted []string
	for _, p := range people {
		if p == "" || !Listed(list, p) {
			if !slices.ContainsFunc(unlisted, func(u string) bool { return strings.EqualFold(u, p) }) {
				unlisted = append(unlisted, p)
			}
		}
	}
	if len(unlisted) == 0 {
		return nil
	}
	return &Refusal{Job: j, Unlisted: unlisted}
}

// A List is the list of authorized users of one GitHub account, whose
// repositories' jobs it decides: the owner of some of the node's targets,
// and so of their connection, and its logins.
type List struct {
	Owner  string
	Logins []string
}

// Lists are a node's lists, as the hook reads them: one for each account
// whose targets the node serves.
type Lists []List

// ownerLine starts the line of a list file that names a list's owner.
const ownerLine = "owner "

// ParseLists reads a list file: for each list, a line naming its owner,
// then one login a line, blank lines ignored. A line that isn't a login,
// a login under no owner, or an owner named twice, is refused, so a
// damaged file refuses every job rather than letting one through.
func ParseLists(b []byte) (Lists, error) {
	var ls Lists
	for line := range strings.SplitSeq(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, ownerLine):
			owner := strings.TrimSpace(strings.TrimPrefix(line, ownerLine))
			if _, ok := ls.Of(owner); ok {
				return nil, fmt.Errorf("the lists name %s twice", owner)
			}
			ls = append(ls, List{Owner: owner})
		case CheckLogin(line) != nil:
			return nil, CheckLogin(line)
		case len(ls) == 0:
			return nil, fmt.Errorf("the lists hold %s under no GitHub account", line)
		default:
			last := &ls[len(ls)-1]
			last.Logins = append(last.Logins, line)
		}
	}
	return ls, nil
}

// Format is ls as ParseLists reads it.
func (ls Lists) Format() []byte {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(ownerLine + l.Owner + "\n")
		for _, login := range l.Logins {
			b.WriteString(login + "\n")
		}
	}
	return []byte(b.String())
}

// Of returns the list of the account owner, ignoring case as GitHub does,
// and whether there's one.
func (ls Lists) Of(owner string) (List, bool) {
	i := slices.IndexFunc(ls, func(l List) bool { return strings.EqualFold(l.Owner, owner) })
	if i < 0 {
		return List{}, false
	}
	return ls[i], true
}

// owners names the accounts whose lists hold a login, as "ana", or "ana
// and acme".
func (ls Lists) owners() string {
	var names []string
	for _, l := range ls {
		if l.Owner != "" && len(l.Logins) > 0 {
			names = append(names, l.Owner)
		}
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// Hook is the hook's decision, as silkpool runs it in Mode with args,
// the list file and the runner root, writing to out, which the runner
// puts in the job's log. It returns 0 for a job whose people are all
// on the list of the account that owns its repository, and otherwise
// writes why, records the refusal in the runner root's `_diag` folder for
// the slot's reset to read, and returns Refused, or 2 for arguments it
// doesn't take.
//
// A list file that's missing, damaged or holds no list refuses every job:
// the node has none. A job of a repository whose owner it holds no list
// for is refused too: its runner was registered in a target the node no
// longer serves, or the Hub has no list for its account, and being on
// another account's list counts for nothing.
func Hook(args []string, getenv func(string) string, out io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(out, "Silkpool: "+Mode+" takes the list file and the runner root")
		return 2
	}
	b, err := readList(args[0])
	var lists Lists
	if err == nil {
		lists, err = ParseLists(b)
	}
	if err == nil && lists.owners() == "" {
		err = ErrEmpty
	}
	if err != nil {
		fmt.Fprintf(out, "Silkpool refused this job: this node has no list of authorized GitHub users (%v). The operator sets it in the Hub.\n", err)
		record(args[1], Refusal{})
		return Refused
	}
	j, err := ReadJob(getenv, func(p string) (io.ReadCloser, error) { return os.Open(p) })
	if err != nil {
		// The pull request's author couldn't be read: one the runner
		// didn't name.
		fmt.Fprintf(out, "Silkpool refused this job: %v.\n", err)
		record(args[1], Refusal{Job: j, Unlisted: []string{""}})
		return Refused
	}
	owner := getenv("GITHUB_REPOSITORY_OWNER")
	list, ok := lists.Of(owner)
	if !ok || owner == "" || len(list.Logins) == 0 {
		fmt.Fprintf(out, "Silkpool refused this job: it's for a repository of %s, and this node now runs only %s's jobs.\n", owner, lists.owners())
		record(args[1], *Check(nil, j))
		return Refused
	}
	r := Check(list.Logins, j)
	if r == nil {
		fmt.Fprintf(out, "Silkpool: this job is for %s, all authorized users of this node.\n", People(j))
		return 0
	}
	fmt.Fprintf(out, "Silkpool refused this job: %s. Only the GitHub users the operator lists for %s in the Hub may run its jobs on this node.\n", Unlisted(r.Unlisted), list.Owner)
	record(args[1], *r)
	return Refused
}

// People names who j is for, as one phrase: "max", or "max, started
// by ana, for ana's pull request".
func People(j Job) string {
	s := j.Actor
	if !strings.EqualFold(j.TriggeringActor, j.Actor) {
		s += ", started by " + j.TriggeringActor
	}
	if j.PullRequestAuthor != "" {
		s += ", for " + j.PullRequestAuthor + "'s pull request"
	}
	return s
}

// Unlisted says who of unlisted isn't an authorized user: "ana isn't an
// authorized user", or "ana and bob aren't authorized users". An empty
// name is one the runner didn't give.
func Unlisted(unlisted []string) string {
	names := make([]string, len(unlisted))
	for i, u := range unlisted {
		names[i] = u
		if u == "" {
			names[i] = "a user the runner didn't name"
		}
	}
	switch len(names) {
	case 0:
		return "the node had no list of authorized users"
	case 1:
		return names[0] + " isn't an authorized user"
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " aren't authorized users"
}

// record writes r in root's `_diag` folder, for the slot's reset. It's
// the service account's own folder, and the record only says what the
// job was, so a failure to write it changes nothing: the Worker is
// killed all the same.
func record(root string, r Refusal) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	dir := filepath.Join(root, "_diag")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, RefusalFile), b, 0o600)
}

// DecodeRefusal decodes the refusal a runner's hook recorded, which r
// reads. The service account wrote it, so only what passes as logins is
// kept, and a record that doesn't decode is a refusal naming nobody: a
// job can forge its own record, but it can only have been refused, or
// have run as a listed user's.
func DecodeRefusal(r io.Reader) Refusal {
	var in Refusal
	if err := json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&in); err != nil {
		return Refusal{}
	}
	keep := func(s string) string {
		if CheckLogin(s) != nil {
			return ""
		}
		return s
	}
	out := Refusal{Job: Job{Actor: keep(in.Actor), TriggeringActor: keep(in.TriggeringActor), PullRequestAuthor: keep(in.PullRequestAuthor)}}
	for _, u := range in.Unlisted {
		if len(out.Unlisted) < 3 {
			out.Unlisted = append(out.Unlisted, keep(u))
		}
	}
	return out
}

// Script is the hook script for a slot whose silkpool program is
// program, whose list file is list, and whose runner root is root. The
// runner runs it with its own Node.js, whose parent is the job's Worker.
// It runs program in Mode, and unless that says yes, kills the Worker,
// so no step of the job runs, then fails.
func Script(program, list, root string) []byte {
	quote := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	return fmt.Appendf(nil, `// Silkpool's job-started hook (ADR 0021). The runner runs it before any
// step of a job. silkpool decides whether the job's people are all
// authorized users of this node. Unless it says yes, this kills the
// job's Worker, its parent, so no later step runs, not even one with
// if: always().
"use strict";
const { spawnSync } = require("child_process");
const r = spawnSync(%s, [%s, %s, %s], { stdio: "inherit", windowsHide: true });
if (r.status !== 0) {
  if (r.error) {
    console.log("Silkpool refused this job: it couldn't check who the job is for: " + r.error.message);
  }
  try {
    process.kill(process.ppid, "SIGKILL");
  } catch (e) {
    console.log("Silkpool couldn't stop this job's Worker: " + e.message);
  }
  process.exit(1);
}
`, quote(program), quote(Mode), quote(list), quote(root))
}
