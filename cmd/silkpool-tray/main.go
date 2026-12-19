// Command silkpool-tray is Silkpool's tray app on Windows and macOS (ADR
// 0009): an icon in the notification area or the menu bar that shows the
// node's state, and the panel it opens. It's a Wails v3 app in a module
// of its own, so Wails and its cgo stay out of the main module, whose
// binaries build without cgo.
//
// The panel is web content in the system web view, served through
// Wails' Go asset handler, so nothing listens on TCP. Package panel
// renders it, and the app pushes the parts that change as Wails events.
//
// It reads and commands the agent through the CLI's control-channel
// client, cli.Link, with its check that the server runs as root or
// SYSTEM, from "Connect the tray app to the agent's control channel".
// Package lifecycle decides when it quits and relaunches:
//
//	silkpool-tray [--sign-in] [--relaunched] [--fixture <name>]
//
// --sign-in says the sign-in entries started it, so in an account that
// isn't an administrator's it exits at once and shows nothing. One tray
// app runs in an account's session: started while another runs, it exits
// at once, which --relaunched, as a relaunch starts it, waits a while to
// quit (#379). Opened by hand, with neither flag, as from the Start menu
// or Finder, it shows its panel once its icon is made, or, while another
// runs, asks that one to show its own and exits (#387); so does a
// reopen of the running app on macOS, which Finder sends it in place of
// starting another. --fixture shows a fixture state instead of the
// agent's, which the menu then picks, to check the panel by hand, beside
// any tray app that runs.
//
// It carries what "Test a Wails v3 tray app on macOS and Windows" found:
//
//   - the macOS icon is set through a direct AppKit call, as a template
//     in every state but the amber Degraded one (icon_darwin.go);
//   - the window's buttons are hidden on Windows, where a frameless tool
//     window keeps its close button otherwise;
//   - the panel's window is made when the panel first shows, on a click
//     or as an app opened by hand starts, so no hidden window takes the
//     keyboard's focus as the app starts on Windows;
//   - the icon is made once the app has started, and nothing touches it
//     before: one made earlier starts on a goroutine of Wails' own, which
//     raced the readings that set its image (#286);
//   - the menu is updated once the icon is made, which groups its radio
//     items on Windows;
//   - the icon's tooltip is sent after each of its images, and the app,
//     not Wails, changes the image when the Windows taskbar turns light
//     or dark, since Windows hides the tooltip of an icon whose image
//     changes without it (#364);
//   - the window is as tall as the panel, so its buttons have room to
//     wrap, as they do on macOS;
//   - on macOS the panel is a non-activating panel, which takes clicks
//     and the keyboard without the app becoming active (#389);
//   - the exe carries version info (package versioninfo);
//   - the corners are the OS's: 8 px on Windows 11, 12 px on macOS.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"time"
	_ "time/tzdata" // Windows has no zoneinfo for Go to read.

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/meschoening/silkpool/cmd/silkpool-tray/icon"
	"github.com/meschoening/silkpool/cmd/silkpool-tray/lifecycle"
	"github.com/meschoening/silkpool/cmd/silkpool-tray/panel"
	"github.com/meschoening/silkpool/cmd/silkpool-tray/source"
	"github.com/meschoening/silkpool/internal/cli"
	"github.com/meschoening/silkpool/internal/control"
	"github.com/meschoening/silkpool/internal/version"
)

// offset is the gap between the panel and the tray icon or the menu bar.
func offset() int {
	if runtime.GOOS == "windows" {
		return 12
	}
	return 6
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	fail := func(err error) {
		log.Error("silkpool-tray: " + err.Error())
		os.Exit(1)
	}
	flags := flag.NewFlagSet("silkpool-tray", flag.ContinueOnError)
	signIn := flags.Bool(lifecycle.SignInFlag, false, "the sign-in entries started it")
	relaunched := flags.Bool(lifecycle.RelaunchedFlag, false, "a relaunch started it, so it waits for the app it replaces to quit")
	fixture := flags.String("fixture", "", "show the fixture state named `name`, to check the panel by hand")
	if err := flags.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	var lock *lifecycle.Lock
	if *fixture == "" {
		var ok bool
		if lock, ok = takeLock(log, *signIn, *relaunched); !ok {
			return
		}
	}
	// The binary's path, read before an upgrade can rename it aside, is
	// where the new one is once it has.
	exe, err := os.Executable()
	if err != nil {
		log.Warn("can't tell where the tray app's binary is, so it can't relaunch after an upgrade: " + err.Error())
	}
	host, _ := os.Hostname()
	a := app{
		life:   &lifecycle.Lifecycle{SignIn: *signIn},
		byHand: lifecycle.ByHand(*signIn, *relaunched),
		asks:   lock.Asks(),
		host:   host,
		relaunch: func() error {
			if exe == "" {
				return errNoBinary
			}
			cmd := lifecycle.Command(runtime.GOOS, exe, lifecycle.RelaunchArgs(os.Args[1:]))
			if err := cmd.Start(); err != nil {
				return err
			}
			return cmd.Process.Release()
		},
		log: log,
	}
	if *fixture != "" {
		fake, err := source.NewFake(source.Machine(runtime.GOOS), source.HubURL, *fixture, time.Now)
		if err != nil {
			fail(err)
		}
		a.src, a.send, a.fake = fake, fake, fake
	} else {
		link := cli.NewLink(cli.Env{Socket: control.Path, Version: version.Version})
		a.src, a.send = link, link
	}
	if err := a.run(); err != nil {
		fail(err)
	}
	// The app holds the account's tray-app lock as long as it runs: once
	// nothing uses it, the garbage collector would close it.
	runtime.KeepAlive(lock)
}

// takeLock takes the account's tray-app lock, and reports whether the app
// runs: it doesn't while another tray app holds it, which, opened by
// hand, it has asked to show its panel. A lock it can't read lets the app
// run, saying so, as it did before there was one.
func takeLock(log *slog.Logger, signIn, relaunched bool) (*lifecycle.Lock, bool) {
	path, err := lifecycle.LockPath()
	var lock *lifecycle.Lock
	if err == nil {
		lock, err = lifecycle.TakeForApp(path, signIn, relaunched)
	}
	switch {
	case errors.Is(err, lifecycle.ErrTaken):
		log.Info("silkpool-tray: " + err.Error() + ", so this one quits")
		return nil, false
	case lock != nil && err != nil:
		log.Warn("silkpool-tray: " + err.Error())
	case err != nil:
		log.Warn("can't tell whether another tray app runs in this account, so this one runs: " + err.Error())
	}
	return lock, true
}

// errNoBinary fails a relaunch when the app couldn't tell where its
// binary is.
var errNoBinary = errors.New("the tray app doesn't know where its binary is")

// An app is what the tray app runs on: where it reads the agent and
// sends its commands, which may be a fake's fixtures that the menu picks,
// and when it quits or relaunches.
type app struct {
	src  source.Source
	send panel.Sender
	fake *source.Fake
	life *lifecycle.Lifecycle
	// byHand reports that the app was opened by hand, so it shows its
	// panel once its icon is made.
	byHand bool
	// asks receives each time an app opened by hand asks this one to
	// show its panel.
	asks <-chan struct{}
	// host is the machine's host name, which the panel shows until it
	// reads the agent's status.
	host string
	// relaunch starts the app again from its binary.
	relaunch func() error
	log      *slog.Logger
}

// A tray is the running app: the icon, its menu, and the panel's window.
type tray struct {
	app   *application.App
	icon  *application.SystemTray
	panel *panel.Panel
	log   *slog.Logger

	// pushing is held while a push renders the panel's changes and sends
	// them, so pushes reach the window in the order they're rendered.
	// listening reports that the window's script has said it listens:
	// until then nothing is pushed, since Wails holds what's sent before
	// the page's runtime loads and replays it after, which could land
	// after the full push that follows (#355).
	pushing   sync.Mutex
	listening bool

	// setting is held while the icon's image and tooltip are set, so
	// each tooltip follows its image, and shown is what they were set to.
	setting sync.Mutex
	shown   icon.Shown

	// showing is held while the panel shows or hides, but on macOS, so
	// a click and an ask don't race in Wails' window and its record of
	// it (ordered).
	showing sync.Mutex

	mu sync.Mutex
	// window is the panel's, made when the panel first shows.
	window *application.WebviewWindow
}

// run runs the tray app until it quits. The first reading decides
// whether it shows at all: started at sign-in in an account that isn't an
// administrator's, it quits before it shows anything.
func (a app) run() error {
	log, fake := a.log, a.fake
	ctx, stop := context.WithCancel(context.Background())
	readings := make(chan cli.Reading)
	watched := make(chan struct{})
	defer func() { stop(); <-watched }()
	go func() {
		defer close(watched)
		a.src.Watch(ctx, func(r cli.Reading) {
			select {
			case readings <- r:
			case <-ctx.Done():
			}
		})
	}()
	first := <-readings
	if a.life.Next(first) == lifecycle.Quit {
		return nil
	}
	p, err := panel.New(runtime.GOOS, a.host, time.Now, a.send, first)
	if err != nil {
		return err
	}

	t := &tray{panel: p, log: log}
	notes := newNotifier(log)
	t.app = application.New(application.Options{
		Name:        "Silkpool",
		Description: "Silkpool's tray app",
		Assets:      application.AssetOptions{Handler: p},
		Services:    notes.services(),
		// A menu-bar app: no Dock icon or app menu.
		Mac:    application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		Logger: log,
	})
	t.app.Event.On("panel:height", t.fit)
	t.app.Event.On("panel:shown", func(*application.CustomEvent) { t.resend() })
	// A click on a desktop job's notification opens the panel, where its
	// notice asks (ADR 0022).
	notes.onClick(func() { go t.show() })
	// Opened again from Finder, the running app is reopened, as no other
	// starts. The hook shows the panel at the icon in place of Wails' own
	// listener, which it cancels, and which would show it where it last
	// was, at once with this.
	if runtime.GOOS == "darwin" {
		t.app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
			e.Cancel()
			go t.show()
		})
	}

	// The icon is made once the app has started, and nothing touches it
	// or the window before: Wails starts an icon made earlier on a
	// goroutine of its own as the app starts, which raced the readings
	// that set the icon, as the race detector showed (#286). Made now,
	// it's running when New returns.
	ready := make(chan struct{})
	var once sync.Once
	t.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		once.Do(func() {
			t.start(fake)
			close(ready)
		})
	})

	go func() {
		select {
		case <-ready:
		case <-ctx.Done():
			return
		}
		if a.byHand {
			t.show()
		}
		// The first reading's notifications are posted now, before a
		// later reading can replace it: one that shows a turn-on from the
		// Hub as off again would otherwise pass it over (ADR 0026).
		for _, q := range p.Asked() {
			notes.post(q)
		}
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case r := <-readings:
				switch a.life.Next(r) {
				case lifecycle.Quit:
					t.app.Quit()
					return
				case lifecycle.Relaunch:
					log.Info("the agent is now " + r.Version + ", so the tray app relaunches from its new binary")
					if err := a.relaunch(); err != nil {
						log.Error("can't relaunch the tray app: " + err.Error())
					} else {
						t.app.Quit()
						return
					}
				}
				if err := p.Show(r); err != nil {
					log.Error("can't show the status: " + err.Error())
				}
			case <-a.asks:
				t.show()
				continue
			case <-tick.C:
			}
			for _, q := range p.Asked() {
				notes.post(q)
			}
			t.setIcon(false)
			t.push()
		}
	}()
	return t.app.Run()
}

// start makes the icon, with its menu, and sets its image, once the app
// has started.
func (t *tray) start(fake *source.Fake) {
	ti := t.app.SystemTray.New()
	// Kept before its click handler is set, which reads it.
	t.mu.Lock()
	t.icon = ti
	t.mu.Unlock()
	t.followTheme(ti)
	menu := t.menu(fake)
	ti.SetMenu(menu)
	ti.OnClick(func() {
		// On macOS the click comes on the main thread, where the panel
		// shows and hides in the order of the clicks and keys that ask
		// it to (ordered), so it toggles there and then.
		if runtime.GOOS == "darwin" {
			t.toggle()
		} else {
			go t.toggle()
		}
	})
	ti.OnRightClick(ti.ShowMenu)
	// Wails' Windows tray groups radio items only on an update, so until
	// then the one checked at start ignores clicks once another is picked.
	menu.Update()
	t.setIcon(true)
}

// menu is the icon's right-click menu: the fixture states, while the
// source is a fake, then Quit.
func (t *tray) menu(fake *source.Fake) *application.Menu {
	m := t.app.NewMenu()
	if fake != nil {
		states := m.AddSubmenu("Fixture state")
		for _, x := range source.Fixtures {
			states.AddRadio(x.Label, x.Name == fake.Showing()).OnClick(func(*application.Context) {
				if err := fake.Show(x.Name); err != nil {
					t.log.Error(err.Error())
				}
			})
		}
		m.AddSeparator()
	}
	m.Add("Quit Silkpool's tray").OnClick(func(*application.Context) { t.app.Quit() })
	return m
}

// ordered runs fn, which shows or hides the panel, in turn with the
// others. On macOS that's on the main thread, where Escape and the
// icon's clicks arrive, and are handled there and then, so the panel
// shows and hides in the order a person asked; Wails runs a window's
// key binding and tells of a lost focus later, on goroutines, which
// could hide a panel a click had shown again since (#389). Elsewhere
// it's under the showing lock.
func (t *tray) ordered(fn func()) {
	if runtime.GOOS == "darwin" {
		application.InvokeSync(fn)
		return
	}
	t.showing.Lock()
	defer t.showing.Unlock()
	fn()
}

// toggle shows the panel, or hides it if it's showing.
func (t *tray) toggle() {
	t.ordered(func() {
		w, ti := t.panelWindow()
		if w == nil {
			return
		}
		if runtime.GOOS != "darwin" {
			// Wails' toggle keeps a click on the icon from showing the
			// panel that the click has just hidden by taking its focus
			// on Windows.
			ti.ToggleWindow()
			return
		}
		// On macOS, whether the panel shows is read once, from the
		// window itself. Wails reads it, in its toggle too, from the
		// window's occlusion state, which changes only some time after a
		// hide: the panel just hidden could read as showing, so a click
		// on the icon hid it rather than show it (#389).
		if panelShowing(w) {
			w.Hide()
			return
		}
		ti.ShowWindow()
		focusPanel(w)
	})
}

// show shows the panel at the icon, as a click does, if it isn't
// showing, and gives it the keyboard: an app opened by hand shows it,
// and so does one that another opened by hand asks to.
func (t *tray) show() {
	t.ordered(func() {
		w, ti := t.panelWindow()
		if w == nil {
			return
		}
		ti.ShowWindow()
		focusPanel(w)
	})
}

// panelWindow returns the panel's window, which it makes the first time,
// and the icon, or no window before the icon is made.
func (t *tray) panelWindow() (*application.WebviewWindow, *application.SystemTray) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.icon == nil {
		return nil, nil
	}
	w := t.window
	if w == nil {
		w = t.app.Window.NewWithOptions(application.WebviewWindowOptions{
			Name:          "panel",
			Title:         "Silkpool",
			Width:         panel.Width,
			Height:        420,
			URL:           panel.Path,
			Frameless:     true,
			Hidden:        true,
			AlwaysOnTop:   true,
			DisableResize: true,
			// On macOS the app hides it on Escape and as it loses focus,
			// below.
			HideOnFocusLost:  runtime.GOOS != "darwin",
			HideOnEscape:     runtime.GOOS != "darwin",
			BackgroundType:   application.BackgroundTypeTranslucent,
			BackgroundColour: application.NewRGBA(0, 0, 0, 0),
			// A frameless tool window keeps its system menu, so Windows
			// draws a close button over the panel unless they're hidden.
			MinimiseButtonState: application.ButtonHidden,
			MaximiseButtonState: application.ButtonHidden,
			CloseButtonState:    application.ButtonHidden,
			// On macOS the panel is a non-activating panel, as menu-bar
			// panels are: it takes the keyboard and clicks while the app
			// stays inactive, so no click in it waits on the app's
			// activation, which macOS may refuse or settle late. A panel
			// shown in an app that hadn't become active lost the first
			// click in it to that activation, which also hid it (#389).
			Mac: application.MacWindow{
				Backdrop:     application.MacBackdropTranslucent,
				CornerRadius: 12,
				WindowClass:  application.MacWindowClassPanel,
				PanelPreferences: application.MacPanelPreferences{
					NonActivating: true,
				},
			},
			// Windows 11 rounds the Acrylic flyout's corners at 8 px.
			Windows: application.WindowsWindow{
				BackdropType:    application.Acrylic,
				HiddenOnTaskbar: true,
			},
		})
		// Closing hides it, as losing focus does.
		w.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
			w.Hide()
			e.Cancel()
		})
		// On macOS, Escape hides it on the main thread as the key comes,
		// as the app's key binding, which Wails runs there and then, not
		// as the window's, which it runs later on a goroutine. Losing
		// focus hides it unless it has the focus again by then, as Wails
		// tells of the loss later, on a goroutine (#389).
		if runtime.GOOS == "darwin" {
			t.app.KeyBinding.Add("ESCAPE", func(application.Window) {
				t.ordered(func() { w.Hide() })
			})
			w.OnWindowEvent(events.Common.WindowLostFocus, func(*application.WindowEvent) {
				t.ordered(func() {
					if !panelKey(w) {
						w.Hide()
					}
				})
			})
		}
		t.icon.AttachWindow(w).WindowOffset(offset())
		t.window = w
	}
	return w, t.icon
}

// fit makes the window as tall as the panel, which its script says it is,
// and keeps it at the icon.
func (t *tray) fit(e *application.CustomEvent) {
	h, ok := e.Data.(float64)
	if !ok || h < 1 || h > 4000 {
		return
	}
	t.mu.Lock()
	w := t.window
	t.mu.Unlock()
	if w == nil {
		return
	}
	w.SetSize(panel.Width, int(h))
	if w.IsVisible() {
		if err := t.icon.PositionWindow(w, offset()); err != nil {
			t.log.Warn("can't keep the panel at the icon: " + err.Error())
		}
	}
}

// setIcon sets the icon's image and tooltip to the state's, what of them
// has changed, or both if all. The tooltip goes after the image, which
// on Windows hides it otherwise (#364).
func (t *tray) setIcon(all bool) {
	t.mu.Lock()
	ti := t.icon
	t.mu.Unlock()
	t.setting.Lock()
	defer t.setting.Unlock()
	glyph, tooltip := t.panel.Icon()
	t.shown.Show(trayIcon{ti}, icon.Face{Glyph: glyph, Tooltip: tooltip}, all)
}

// trayIcon is the icon as package icon sets it.
type trayIcon struct{ *application.SystemTray }

func (ti trayIcon) SetImage(i icon.Icon) { setIcon(ti.SystemTray, i) }

// push sends the window the parts of the panel that changed, once its
// script listens.
func (t *tray) push() { t.send(false) }

// resend sends the window every part of the panel, once it says it has
// taken in a page the panel rendered, which may be older than a push it
// already has (#355).
func (t *tray) resend() { t.send(true) }

// send sends the window the parts of the panel that changed, or every
// part if all, which the window's script asks for once it listens.
func (t *tray) send(all bool) {
	t.pushing.Lock()
	defer t.pushing.Unlock()
	if all {
		t.listening = true
		t.panel.Resend()
	} else if !t.listening {
		return
	}
	html, err := t.panel.Changes()
	if err != nil {
		t.log.Error("can't render the panel: " + err.Error())
		return
	}
	if html != "" {
		t.app.Event.Emit("panel", html)
	}
}
