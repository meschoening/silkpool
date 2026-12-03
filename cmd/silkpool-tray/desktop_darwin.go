//go:build darwin && desktop

package main

// The desktop check's hands and eyes on the Mac (desktop_darwin_test.go):
// real mouse and keyboard events, as a person's, and what Accessibility
// and the window server say of a running tray app. Go's test files can't
// use cgo, so they're here, built only with the desktop tag.

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>
#include <string.h>

static int deskTrusted(void) { return AXIsProcessTrusted(); }

static int deskFront(void) {
	@autoreleasepool {
		NSRunningApplication *a = [[NSWorkspace sharedWorkspace] frontmostApplication];
		return a ? a.processIdentifier : -1;
	}
}

// deskWindows counts pid's windows on screen, but for its menu-bar icon's.
static int deskWindows(int pid) {
	@autoreleasepool {
		CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly, kCGNullWindowID);
		if (!list) return -1;
		int n = 0;
		int status = (int)CGWindowLevelForKey(kCGStatusWindowLevelKey);
		for (NSDictionary *w in (__bridge NSArray *)list) {
			if ([w[(id)kCGWindowOwnerPID] intValue] == pid && [w[(id)kCGWindowLayer] intValue] != status) n++;
		}
		CFRelease(list);
		return n;
	}
}

static CFTypeRef deskAttr(AXUIElementRef e, CFStringRef name) {
	CFTypeRef v = NULL;
	if (AXUIElementCopyAttributeValue(e, name, &v) != kAXErrorSuccess) return NULL;
	return v;
}

static int deskCenter(AXUIElementRef e, double *x, double *y) {
	CFTypeRef pv = deskAttr(e, kAXPositionAttribute), sv = deskAttr(e, kAXSizeAttribute);
	CGPoint p = CGPointZero;
	CGSize s = CGSizeZero;
	int ok = pv && sv && AXValueGetValue(pv, kAXValueCGPointType, &p) && AXValueGetValue(sv, kAXValueCGSizeType, &s);
	if (pv) CFRelease(pv);
	if (sv) CFRelease(sv);
	if (!ok || s.width <= 0 || s.height <= 0) return 0;
	*x = p.x + s.width / 2;
	*y = p.y + s.height / 2;
	return 1;
}

// deskStatusItem finds the centre of pid's menu-bar icon.
static int deskStatusItem(int pid, double *x, double *y) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	CFTypeRef bar = deskAttr(app, CFSTR("AXExtrasMenuBar"));
	int ok = 0;
	if (bar) {
		CFTypeRef kids = deskAttr((AXUIElementRef)bar, kAXChildrenAttribute);
		if (kids && CFArrayGetCount(kids) > 0) ok = deskCenter((AXUIElementRef)CFArrayGetValueAtIndex(kids, 0), x, y);
		if (kids) CFRelease(kids);
		CFRelease(bar);
	}
	CFRelease(app);
	return ok;
}

static int deskIs(AXUIElementRef e, CFStringRef name, const char *want) {
	@autoreleasepool {
		CFTypeRef v = deskAttr(e, name);
		int ok = v && CFGetTypeID(v) == CFStringGetTypeID() && strcmp([(__bridge NSString *)v UTF8String], want) == 0;
		if (v) CFRelease(v);
		return ok;
	}
}

// deskFind finds the first element under e, depth first, with the role
// and title given, skipping the app's menu bar. The caller releases it.
static AXUIElementRef deskFind(AXUIElementRef e, const char *role, const char *title, int depth) {
	if (depth > 30) return NULL;
	if (deskIs(e, kAXRoleAttribute, "AXMenuBar")) return NULL;
	if (deskIs(e, kAXRoleAttribute, role) && deskIs(e, kAXTitleAttribute, title)) return (AXUIElementRef)CFRetain(e);
	CFTypeRef kids = deskAttr(e, kAXChildrenAttribute);
	AXUIElementRef found = NULL;
	if (kids) {
		for (CFIndex i = 0; i < CFArrayGetCount(kids) && !found; i++) {
			found = deskFind((AXUIElementRef)CFArrayGetValueAtIndex(kids, i), role, title, depth + 1);
		}
		CFRelease(kids);
	}
	return found;
}

// deskMenuItem reports whether pid's menu-bar icon has its menu open,
// with an item of the title on screen.
static int deskMenuItem(int pid, const char *title) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	CFTypeRef bar = deskAttr(app, CFSTR("AXExtrasMenuBar"));
	int ok = 0;
	if (bar) {
		CFTypeRef items = deskAttr((AXUIElementRef)bar, kAXChildrenAttribute);
		for (CFIndex i = 0; items && i < CFArrayGetCount(items) && !ok; i++) {
			CFTypeRef menus = deskAttr((AXUIElementRef)CFArrayGetValueAtIndex(items, i), kAXChildrenAttribute);
			for (CFIndex j = 0; menus && j < CFArrayGetCount(menus) && !ok; j++) {
				AXUIElementRef found = deskFind((AXUIElementRef)CFArrayGetValueAtIndex(menus, j), "AXMenuItem", title, 0);
				if (found) {
					// A closed menu's items are there too, with no size.
					double x, y;
					ok = deskCenter(found, &x, &y);
					CFRelease(found);
				}
			}
			if (menus) CFRelease(menus);
		}
		if (items) CFRelease(items);
		CFRelease(bar);
	}
	CFRelease(app);
	return ok;
}

// deskElement finds the centre of pid's element with the role and title.
static int deskElement(int pid, const char *role, const char *title, double *x, double *y) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	AXUIElementRef e = deskFind(app, role, title, 0);
	int ok = e && deskCenter(e, x, y);
	if (e) CFRelease(e);
	CFRelease(app);
	return ok;
}

// deskValue is the value of pid's element with the role and title, as
// text, or NULL. The caller frees it.
static char *deskValue(int pid, const char *role, const char *title) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	AXUIElementRef e = deskFind(app, role, title, 0);
	char *out = NULL;
	if (e) {
		CFTypeRef v = deskAttr(e, kAXValueAttribute);
		if (v) {
			@autoreleasepool {
				out = strdup([[(__bridge id)v description] UTF8String]);
			}
			CFRelease(v);
		}
		CFRelease(e);
	}
	CFRelease(app);
	return out;
}

// deskFrame finds the frame of pid's window with the title.
static int deskFrame(int pid, const char *title, double *x, double *y, double *w, double *h) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	AXUIElementRef win = deskFind(app, "AXWindow", title, 0);
	int ok = 0;
	if (win) {
		CFTypeRef pv = deskAttr(win, kAXPositionAttribute), sv = deskAttr(win, kAXSizeAttribute);
		CGPoint p = CGPointZero;
		CGSize s = CGSizeZero;
		ok = pv && sv && AXValueGetValue(pv, kAXValueCGPointType, &p) && AXValueGetValue(sv, kAXValueCGSizeType, &s);
		if (pv) CFRelease(pv);
		if (sv) CFRelease(sv);
		*x = p.x; *y = p.y; *w = s.width; *h = s.height;
		CFRelease(win);
	}
	CFRelease(app);
	return ok;
}

// deskTitleOf is the title of el's window, or NULL. The caller frees it.
static char *deskTitleOf(AXUIElementRef el) {
	CFTypeRef win = deskAttr(el, kAXWindowAttribute);
	if (!win && deskIs(el, kAXRoleAttribute, "AXWindow")) win = CFRetain(el);
	char *out = NULL;
	if (win) {
		CFTypeRef t = deskAttr((AXUIElementRef)win, kAXTitleAttribute);
		if (t && CFGetTypeID(t) == CFStringGetTypeID()) {
			@autoreleasepool {
				out = strdup([(__bridge NSString *)t UTF8String]);
			}
		}
		if (t) CFRelease(t);
		CFRelease(win);
	}
	return out;
}

// deskWindowAt is the pid and window title of what's on screen at x, y.
// The caller frees the title.
static char *deskWindowAt(double x, double y, int *pid) {
	AXUIElementRef sys = AXUIElementCreateSystemWide();
	AXUIElementRef el = NULL;
	char *out = NULL;
	*pid = -1;
	if (AXUIElementCopyElementAtPosition(sys, x, y, &el) == kAXErrorSuccess && el) {
		pid_t p = -1;
		AXUIElementGetPid(el, &p);
		*pid = p;
		out = deskTitleOf(el);
		CFRelease(el);
	}
	CFRelease(sys);
	return out;
}

// deskFocusedWindow is the title of pid's focused window, or NULL. The
// caller frees it.
static char *deskFocusedWindow(int pid) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	CFTypeRef win = deskAttr(app, kAXFocusedWindowAttribute);
	char *out = win ? deskTitleOf((AXUIElementRef)win) : NULL;
	if (win) CFRelease(win);
	CFRelease(app);
	return out;
}

// deskMoveWindow moves pid's window with the title to x, y.
static int deskMoveWindow(int pid, const char *title, double x, double y) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	AXUIElementRef win = deskFind(app, "AXWindow", title, 0);
	int ok = 0;
	if (win) {
		CGPoint p = CGPointMake(x, y);
		AXValueRef v = AXValueCreate(kAXValueCGPointType, &p);
		ok = AXUIElementSetAttributeValue(win, kAXPositionAttribute, v) == kAXErrorSuccess;
		CFRelease(v);
		CFRelease(win);
	}
	CFRelease(app);
	return ok;
}

// deskCloseWindow presses the close button of pid's window with the
// title.
static int deskCloseWindow(int pid, const char *title) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	AXUIElementRef w = deskFind(app, "AXWindow", title, 0);
	int ok = 0;
	if (w) {
		CFTypeRef b = deskAttr(w, kAXCloseButtonAttribute);
		if (b) {
			ok = AXUIElementPerformAction((AXUIElementRef)b, kAXPressAction) == kAXErrorSuccess;
			CFRelease(b);
		}
		CFRelease(w);
	}
	CFRelease(app);
	return ok;
}

// deskClick clicks the left button, or the right one if right, at x, y,
// in screen points.
static void deskClick(double x, double y, int right) {
	CGPoint p = CGPointMake(x, y);
	CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
	CGEventType types[] = {kCGEventMouseMoved, kCGEventLeftMouseDown, kCGEventLeftMouseUp};
	if (right) {
		types[1] = kCGEventRightMouseDown;
		types[2] = kCGEventRightMouseUp;
	}
	for (int i = 0; i < 3; i++) {
		CGEventRef ev = CGEventCreateMouseEvent(src, types[i], p, right ? kCGMouseButtonRight : kCGMouseButtonLeft);
		CGEventPost(kCGHIDEventTap, ev);
		CFRelease(ev);
		usleep(60000);
	}
	CFRelease(src);
}

// deskKeyThenClick presses and lets go of the key with the virtual key
// code, and clicks at x, y at once after, with no pause between the
// events: the pointer moves there first.
static void deskKeyThenClick(int code, double x, double y) {
	CGPoint p = CGPointMake(x, y);
	CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
	CGEventRef move = CGEventCreateMouseEvent(src, kCGEventMouseMoved, p, kCGMouseButtonLeft);
	CGEventPost(kCGHIDEventTap, move);
	CFRelease(move);
	usleep(100000);
	CGEventRef evs[] = {
		CGEventCreateKeyboardEvent(src, (CGKeyCode)code, true),
		CGEventCreateKeyboardEvent(src, (CGKeyCode)code, false),
		CGEventCreateMouseEvent(src, kCGEventLeftMouseDown, p, kCGMouseButtonLeft),
		CGEventCreateMouseEvent(src, kCGEventLeftMouseUp, p, kCGMouseButtonLeft),
	};
	for (int i = 0; i < 4; i++) {
		CGEventPost(kCGHIDEventTap, evs[i]);
		CFRelease(evs[i]);
	}
	CFRelease(src);
}

// deskKey presses and lets go of the key with the virtual key code.
static void deskKey(int code) {
	CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
	for (int down = 1; down >= 0; down--) {
		CGEventRef ev = CGEventCreateKeyboardEvent(src, (CGKeyCode)code, down);
		CGEventPost(kCGHIDEventTap, ev);
		CFRelease(ev);
		usleep(40000);
	}
	CFRelease(src);
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// deskTrusted reports whether this process may read Accessibility and
// post events, as the desktop check needs.
func deskTrusted() bool { return C.deskTrusted() != 0 }

// deskFront is the frontmost app's process ID.
func deskFront() int { return int(C.deskFront()) }

// deskWindows counts pid's windows on screen, but for its menu-bar icon's.
func deskWindows(pid int) int { return int(C.deskWindows(C.int(pid))) }

// errNotFound is a missing element or icon.
var errNotFound = errors.New("not found")

// deskStatusItem is the centre of pid's menu-bar icon.
func deskStatusItem(pid int) (x, y float64, err error) {
	var cx, cy C.double
	if C.deskStatusItem(C.int(pid), &cx, &cy) == 0 {
		return 0, 0, errNotFound
	}
	return float64(cx), float64(cy), nil
}

// deskElement is the centre of pid's element with the role and title.
func deskElement(pid int, role, title string) (x, y float64, err error) {
	r, tl := C.CString(role), C.CString(title)
	defer C.free(unsafe.Pointer(r))
	defer C.free(unsafe.Pointer(tl))
	var cx, cy C.double
	if C.deskElement(C.int(pid), r, tl, &cx, &cy) == 0 {
		return 0, 0, errNotFound
	}
	return float64(cx), float64(cy), nil
}

// deskValue is the value of pid's element with the role and title.
func deskValue(pid int, role, title string) (string, error) {
	r, tl := C.CString(role), C.CString(title)
	defer C.free(unsafe.Pointer(r))
	defer C.free(unsafe.Pointer(tl))
	v := C.deskValue(C.int(pid), r, tl)
	if v == nil {
		return "", errNotFound
	}
	defer C.free(unsafe.Pointer(v))
	return C.GoString(v), nil
}

// deskClick clicks at x, y, in screen points.
func deskClick(x, y float64) { C.deskClick(C.double(x), C.double(y), 0) }

// deskRightClick right-clicks at x, y, in screen points.
func deskRightClick(x, y float64) { C.deskClick(C.double(x), C.double(y), 1) }

// deskMenuItem reports whether pid's menu-bar icon has its menu open,
// with an item of the title.
func deskMenuItem(pid int, title string) bool {
	tl := C.CString(title)
	defer C.free(unsafe.Pointer(tl))
	return C.deskMenuItem(C.int(pid), tl) != 0
}

// deskKey presses the key with the virtual key code.
func deskKey(code int) { C.deskKey(C.int(code)) }

// deskCloseWindow presses the close button of pid's window with the
// title.
func deskCloseWindow(pid int, title string) bool {
	tl := C.CString(title)
	defer C.free(unsafe.Pointer(tl))
	return C.deskCloseWindow(C.int(pid), tl) != 0
}

// deskFrame is the frame of pid's window with the title.
func deskFrame(pid int, title string) (x, y, w, h float64, err error) {
	tl := C.CString(title)
	defer C.free(unsafe.Pointer(tl))
	var cx, cy, cw, ch C.double
	if C.deskFrame(C.int(pid), tl, &cx, &cy, &cw, &ch) == 0 {
		return 0, 0, 0, 0, errNotFound
	}
	return float64(cx), float64(cy), float64(cw), float64(ch), nil
}

// deskWindowAt is the process and window title of what's on screen at
// x, y.
func deskWindowAt(x, y float64) (pid int, title string) {
	var p C.int
	t := C.deskWindowAt(C.double(x), C.double(y), &p)
	if t != nil {
		defer C.free(unsafe.Pointer(t))
		title = C.GoString(t)
	}
	return int(p), title
}

// deskFocusedWindow is the title of pid's focused window.
func deskFocusedWindow(pid int) string {
	t := C.deskFocusedWindow(C.int(pid))
	if t == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(t))
	return C.GoString(t)
}

// deskMoveWindow moves pid's window with the title to x, y.
func deskMoveWindow(pid int, title string, x, y float64) bool {
	tl := C.CString(title)
	defer C.free(unsafe.Pointer(tl))
	return C.deskMoveWindow(C.int(pid), tl, C.double(x), C.double(y)) != 0
}

// deskKeyThenClick presses the key with the virtual key code and clicks
// at x, y at once after, with no pause between the events.
func deskKeyThenClick(code int, x, y float64) {
	C.deskKeyThenClick(C.int(code), C.double(x), C.double(y))
}
