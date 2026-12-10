//go:build !darwin

package main

// runsAsAPerson reports false: only a Mac's slots run desktop jobs, so
// only a Mac's hook tells a person's account from the service account.
func runsAsAPerson() bool { return false }
