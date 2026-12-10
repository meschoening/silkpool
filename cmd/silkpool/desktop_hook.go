package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/meschoening/silkpool/internal/authorized"
	"github.com/meschoening/silkpool/internal/node"
	"github.com/meschoening/silkpool/internal/slot"
)

// approvalLimit is how long a desktop job's hook waits for the operator's
// answer: the node denies the job after node.ApprovalWait, and this is a
// backstop past it, for a node that never answers.
const approvalLimit = node.ApprovalWait + 10*time.Minute

// jobStarted is the job-started hook (ADR 0021): the authorized-users
// check, then, for a job the desktop slot took, the wait for the
// operator's approval, and the authorized-users check again, since the
// list may have changed as the job waited (ADR 0022). A job that isn't
// approved is refused before its first step, as an unauthorized one is.
// So is one that runs as a person's account outside the desktop slot,
// whose slot has no record of its desktop account.
func jobStarted(ctx context.Context, args []string, getenv func(string) string, out io.Writer) int {
	if code := authorized.Hook(args, getenv, out); code != 0 {
		return code
	}
	desktop, err := slot.IsDesktop(args[1])
	switch {
	case err != nil:
		fmt.Fprintf(out, "Silkpool refused this job: %v.\n", err)
		return authorized.Refused
	case !desktop && runsAsAPerson():
		fmt.Fprintln(out, "Silkpool refused this job: it runs as a person's account, which only the desktop slot's jobs may, but its slot isn't the desktop slot.")
		return authorized.Refused
	case !desktop:
		return 0
	}
	if code := desktopApproval(ctx, args[1], getenv("RUNNER_NAME"), time.Second, approvalLimit, out); code != 0 {
		return code
	}
	var again bytes.Buffer
	if code := authorized.Hook(args, getenv, &again); code != 0 {
		io.Copy(out, &again)
		return code
	}
	return 0
}

// desktopApproval waits for the answer to the desktop job of the runner
// whose root is root, and says what it waits for and what came of it in
// the job's log, out.
func desktopApproval(ctx context.Context, root, runner string, poll, limit time.Duration, out io.Writer) int {
	fmt.Fprintln(out, "Silkpool: this is a desktop job, which runs as a person on the node, in their session. It waits for the operator to approve it, from the node's tray, its dashboard page or `silkpool desktop approve`.")
	err := slot.WaitForDesktopAnswer(ctx, root, runner, poll, limit)
	switch {
	case err == nil:
		fmt.Fprintln(out, "Silkpool: the operator approved this desktop job.")
		return 0
	case errors.Is(err, slot.ErrDenied):
		fmt.Fprintf(out, "Silkpool refused this job: %v.\n", err)
	default:
		fmt.Fprintf(out, "Silkpool refused this job: it couldn't read the operator's answer: %v.\n", err)
	}
	return authorized.Refused
}
