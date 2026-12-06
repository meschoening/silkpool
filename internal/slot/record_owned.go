//go:build windows || darwin

package slot

// isRecorded reports whether slot n's record names runner.
func (l Layout) isRecorded(n int, runner string) (bool, error) {
	recorded, err := l.recordedRunner(n)
	return err == nil && recorded == runner, err
}
