#import <Cocoa/Cocoa.h>

// The direct AppKit calls that give the panel the keyboard and read
// whether it shows (focus_darwin.go).

// findWebView is the web view in v, or nil.
static NSView *findWebView(NSView *v, Class web) {
	if (v == nil || web == nil) return nil;
	if ([v isKindOfClass:web]) return v;
	for (NSView *s in [v subviews]) {
		NSView *w = findWebView(s, web);
		if (w) return w;
	}
	return nil;
}

// silkpoolFocusPanel makes window the key window and its web view the
// first responder. It runs on the main thread. A non-activating panel,
// as the tray's is, takes the keyboard while the app stays inactive, so
// the app isn't activated for it (#389); any other window is, as before.
void silkpoolFocusPanel(void *window) {
	NSWindow *w = (NSWindow *)window;
	BOOL nonActivating = [w isKindOfClass:[NSPanel class]] &&
		([w styleMask] & NSWindowStyleMaskNonactivatingPanel) != 0;
	if (nonActivating) {
		// Wails has ordered it front as it showed it; a panel hidden
		// since stays hidden.
		[w makeKeyWindow];
	} else {
		if (@available(macOS 14.0, *)) {
			[NSApp activate];
		} else {
			[NSApp activateIgnoringOtherApps:YES];
		}
		[w makeKeyAndOrderFront:nil];
	}
	NSView *web = findWebView([w contentView], NSClassFromString(@"WKWebView"));
	if (web) [w makeFirstResponder:web];
}

// silkpoolPanelShowing reports whether window is on screen, ordered in.
// It runs on the main thread.
bool silkpoolPanelShowing(void *window) {
	return [(NSWindow *)window isVisible];
}

// silkpoolPanelKey reports whether window is the key window. It runs on
// the main thread.
bool silkpoolPanelKey(void *window) {
	return [(NSWindow *)window isKeyWindow];
}
