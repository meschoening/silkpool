package main

// The panel takes the keyboard when it opens on macOS (#286). The menu
// bar's status items are drawn by macOS, out of the app's process, so a
// click on the icon doesn't make the app active, and macOS's cooperative
// activation may refuse the app's own request, or settle it late. So the
// panel is a non-activating panel, which can be the key window of an app
// that isn't active, and the app makes it the key window and gives its
// web view the keyboard, without asking to be activated. While it asked,
// a panel shown before the activation settled lost the first click in it
// to that activation, which hid it too (#389).

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#include <stdbool.h>
void silkpoolFocusPanel(void *window);
bool silkpoolPanelShowing(void *window);
bool silkpoolPanelKey(void *window);
*/
import "C"

import "github.com/wailsapp/wails/v3/pkg/application"

// focusPanel makes w, the panel's window, the key window, with its web
// view taking the keyboard.
func focusPanel(w *application.WebviewWindow) {
	application.InvokeSync(func() {
		if nw := w.NativeWindow(); nw != nil {
			C.silkpoolFocusPanel(nw)
		}
	})
}

// panelShowing reports whether w, the panel's window, is on screen, as
// the window itself says at once: Wails' IsVisible reads its occlusion
// state, which a hide changes only later (#389).
func panelShowing(w *application.WebviewWindow) bool {
	return application.InvokeSyncWithResult(func() bool {
		nw := w.NativeWindow()
		return nw != nil && bool(C.silkpoolPanelShowing(nw))
	})
}

// panelKey reports whether w, the panel's window, is the key window.
func panelKey(w *application.WebviewWindow) bool {
	return application.InvokeSyncWithResult(func() bool {
		nw := w.NativeWindow()
		return nw != nil && bool(C.silkpoolPanelKey(nw))
	})
}
