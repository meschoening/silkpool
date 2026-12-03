//go:build !darwin

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// focusPanel does nothing beyond Wails' focus: on Windows, the panel
// takes the keyboard as it shows.
func focusPanel(*application.WebviewWindow) {}

// panelShowing reports whether w, the panel's window, is on screen.
func panelShowing(w *application.WebviewWindow) bool { return w.IsVisible() }

// panelKey reports whether w, the panel's window, has the focus. Only
// macOS asks, where Wails' hiding as it loses focus is replaced.
func panelKey(*application.WebviewWindow) bool { return false }
