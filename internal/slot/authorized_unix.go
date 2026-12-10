//go:build unix

package slot

import "os"

// hookProgram is the silkpool program the hook runs, the launcher's.
func (l Layout) hookProgram() string { return l.Launcher }

// writeShared writes data to path in a slot's folder, which the agent
// owns: mode 0644, so the service account can read it but not change
// it, through a new file renamed into place, so a job's hook reads the
// old file or the new one, never part of one.
func (s *Slots) writeShared(path string, data []byte) error {
	tmp := path + ".new"
	os.Remove(tmp)
	err := os.WriteFile(tmp, data, 0o644)
	if err == nil {
		// WriteFile's mode is masked by the umask.
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
