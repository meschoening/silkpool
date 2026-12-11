package winslot

import (
	"bytes"
	"errors"
	"io"
	"regexp"
)

// startedLine is a line of the listener's that says it has started: it
// listens for jobs, or runs one, as actions/runner prints them after the
// time in UTC, `2026-11-02 15:04:05Z: Listening for Jobs`. The agent
// reads the same lines (internal/agentos).
var startedLine = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}Z: (Listening for Jobs|Running job: .+)$`)

// maxStartedLine is the longest line a startScan looks at: the rest of
// a longer one is skipped, since no line that says the listener has
// started is that long.
const maxStartedLine = 4 << 10

// A startScan reads a listener's log as it's written, from its start,
// and tells when a line says the listener has started.
type startScan struct {
	// at is how far the log is read, and partial the start of a line not
	// yet ended there, unless skipping, when it's too long to matter.
	at       int64
	partial  []byte
	skipping bool
}

// read reads what log holds past what's read already, and reports
// whether a line in it says the listener has started. A line still
// being written waits for its end.
func (s *startScan) read(log io.ReaderAt) (bool, error) {
	buf := make([]byte, 32<<10)
	for {
		n, err := log.ReadAt(buf, s.at)
		s.at += int64(n)
		if s.scan(buf[:n]) {
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// scan takes data, the log's next bytes, and reports whether a line it
// ends says the listener has started.
func (s *startScan) scan(data []byte) bool {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			if !s.skipping {
				s.partial = append(s.partial, data...)
				if len(s.partial) > maxStartedLine {
					s.partial, s.skipping = nil, true
				}
			}
			return false
		}
		line := append(s.partial, data[:i]...)
		skipped := s.skipping
		s.partial, s.skipping, data = nil, false, data[i+1:]
		if !skipped && startedLine.Match(bytes.TrimSuffix(line, []byte("\r"))) {
			return true
		}
	}
	return false
}
