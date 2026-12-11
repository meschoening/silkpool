package winslot

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
)

// Worker is the runner application's worker program, in a runner root.
var Worker = filepath.Join("bin", "Runner.Worker.exe")

// NotePrefix starts each line the host writes in the listener's log.
const NotePrefix = "Silkpool's slot host: "

// What the host notes of the job's worker after a graceful stop, from
// "live-windows: an Emergency stop held until the worker was up still
// left the job in_progress on GitHub" (#423). A stopped job ends failed
// on GitHub only if its worker reports it. After Ctrl+C, the listener
// sends its worker the stop and waits for it to exit, but never looks at
// how it exited, so a worker that ends without reporting leaves GitHub
// showing the job running until GitHub's own timeout, and nothing on the
// node says so. The worker's exit code does: actions/runner's worker
// exits with 100 plus the result it reported, and with anything else,
// such as 1 when an exception ends it, having reported none. So when
// the host sends Ctrl+C, it keeps each worker in the slot's job, and
// once the listener has ended it notes how each ended (WorkerNote),
// which the agent reads (ParseWorkerNote).

// stillRunning is the code WorkerNote takes for a worker that still ran
// when the listener ended, which the host then ends with the job. It's
// STILL_ACTIVE, which Windows reads as the exit code of a process that
// hasn't exited.
const stillRunning = 259

// Reported reports whether code, a worker's exit code, says the worker
// reported its job's result to GitHub: 100 plus actions/runner's
// TaskResult, from Succeeded (0) to Abandoned (5).
func Reported(code uint32) bool { return code >= 100 && code <= 105 }

// WorkerNote is the host's note, after NotePrefix, of how the job's
// worker, process pid, ended after the host sent Ctrl+C: with code, or
// still running as the listener ended if exited is false.
func WorkerNote(pid, code uint32, exited bool) string {
	switch {
	case !exited:
		return fmt.Sprintf("after Ctrl+C, the job's worker, process %d, still ran as the listener ended, having reported no result to GitHub, which may show the job running until its own timeout", pid)
	case Reported(code):
		return fmt.Sprintf("after Ctrl+C, the job's worker, process %d, ended with code %d, the result it reported to GitHub", pid, code)
	}
	return fmt.Sprintf("after Ctrl+C, the job's worker, process %d, ended with code %d, having reported no result to GitHub, which may show the job running until its own timeout", pid, code)
}

var workerNote = regexp.MustCompile(`^` + regexp.QuoteMeta(NotePrefix) +
	`after Ctrl\+C, the job's worker, process \d+, (?:ended with code (\d+)|still ran as the listener ended),`)

// ParseWorkerNote returns how the job's worker ended, as a line of the
// listener's log that WorkerNote wrote says: its exit code, and whether
// that reports a result. ok is false for any other line.
func ParseWorkerNote(line string) (code uint32, reported, ok bool) {
	m := workerNote.FindStringSubmatch(line)
	if m == nil {
		return 0, false, false
	}
	if m[1] == "" {
		return stillRunning, false, true
	}
	n, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil {
		return 0, false, false
	}
	return uint32(n), Reported(uint32(n)), true
}
