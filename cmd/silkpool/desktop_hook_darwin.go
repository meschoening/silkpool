package main

import "os"

// runsAsAPerson reports whether the hook runs as a person's account,
// whose UID macOS gives from 501 on, as only the desktop slot's jobs do:
// every other slot's run as the service account, a role account below
// 501 (ADR 0007).
func runsAsAPerson() bool { return os.Geteuid() >= 501 }
