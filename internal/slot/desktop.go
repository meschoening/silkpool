package slot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// desktopFile is the record in a slot's folder of the account its
// runners run as while it's the desktop slot: its name, UID, primary
// group and home, one a line. Without it, the slot's runners run as the
// service account.
const desktopFile = "desktop"

// AnswerFile is the file in a desktop slot's folder that holds the
// operator's answer to its runner's job, which the job's started hook
// waits for before the job's first step: the runner's name, then
// "approve" or "deny". It's root's, mode 0644, so the job can read it
// but not write it.
const AnswerFile = "desktop-answer"

// ErrNoSuchJob refuses an answer for a runner the slot doesn't hold, or
// in a slot that isn't the desktop slot: there's no job to tell.
var ErrNoSuchJob = errors.New("the slot holds no such desktop job")

// ErrDenied is a desktop job's answer when the operator denied it, or
// nobody answered it in time.
var ErrDenied = errors.New("the desktop job wasn't approved")

// IsDesktop reports whether the runner whose root is root runs in the
// desktop slot, by the slot's record of its desktop account, which the
// job can read but not change. A record that can't be told there or not
// is an error.
func IsDesktop(root string) (bool, error) {
	_, err := os.Stat(filepath.Join(filepath.Dir(filepath.Clean(root)), desktopFile))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, fmt.Errorf("can't tell whether the slot is the desktop slot: %w", err)
}

// WaitForDesktopAnswer waits for the operator's answer to the desktop job
// of the runner named runner, whose root is root, as its job's started
// hook does before the job's first step in the desktop slot (ADR 0022),
// reading the slot's answer file every poll. runner may be empty for a
// runner that doesn't name itself to its hooks: the slot's record names
// it. It returns nil once the job is approved while its account is the
// one signed in at the console, and ErrDenied once it's denied, once
// limit has passed with no answer (the node denies a job after
// node.ApprovalWait, so limit is a backstop past it), or while the
// account isn't at the console, as with fast user switching. A slot with
// no record of its desktop account refuses the job. An answer for another
// runner is a stale one, and is waited past.
func WaitForDesktopAnswer(ctx context.Context, root, runner string, poll, limit time.Duration) error {
	return desktopWait(ctx, root, runner, poll, limit, func() (int, error) { return consoleUID(consoleDevice) })
}

// desktopWait is WaitForDesktopAnswer with console naming the UID of the
// console's owner.
func desktopWait(ctx context.Context, root, runner string, poll, limit time.Duration, console func() (int, error)) error {
	folder := filepath.Dir(filepath.Clean(root))
	record, err := os.ReadFile(filepath.Join(folder, desktopFile))
	if err != nil {
		return fmt.Errorf("%w: the slot's record of its desktop account can't be read: %w", ErrDenied, err)
	}
	if runner == "" {
		b, err := os.ReadFile(filepath.Join(folder, runnerFile))
		if err != nil {
			return fmt.Errorf("can't tell which runner the job is: %w", err)
		}
		runner = strings.TrimSpace(string(b))
	}
	fields := strings.Split(strings.TrimSpace(string(record)), "\n")
	atConsole := func() error {
		owner, err := console()
		if err != nil {
			return fmt.Errorf("can't tell who's signed in at the console: %w", err)
		}
		if len(fields) < 2 || fields[1] != strconv.Itoa(owner) {
			return fmt.Errorf("%w: its account isn't the one signed in at the console", ErrDenied)
		}
		return nil
	}
	if err := atConsole(); err != nil {
		return err
	}
	deadline := time.Now().Add(limit)
	for {
		b, err := os.ReadFile(filepath.Join(folder, AnswerFile))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("can't read the desktop job's answer: %w", err)
		default:
			who, verdict, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
			if who == runner && verdict == "approve" {
				// The account may have left the console while the job
				// waited: it's checked again as the job is released.
				return atConsole()
			}
			if who == runner {
				return ErrDenied
			}
		}
		if !time.Now().Before(deadline) {
			return ErrDenied
		}
		select {
		case <-time.After(poll):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
