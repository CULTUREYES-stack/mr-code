package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// screenReader speaks to the apps the way Linux screen readers do (AT-SPI).
type screenReader struct {
	ctx context.Context
	bus *dbus.Conn
}

// readable is one thing an app shows: a window, a button, a text.
type readable struct {
	App  string
	Path dbus.ObjectPath
}

const readableName = "org.a11y.atspi.Accessible"

// The states asked about, by their place in AT-SPI's list.
const (
	stateActive    = 1
	stateChecked   = 4
	stateFocused   = 12
	stateManyLines = 17
	stateShowing   = 25
	stateCheckable = 41
)

func openReader(ctx context.Context) (*screenReader, error) {
	session, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, errors.New("this desktop has no channel for screen readers")
	}
	defer session.Close()
	asked, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	service := session.Object("org.a11y.Bus", "/org/a11y/bus")
	var address string
	if err := service.CallWithContext(asked, "org.a11y.Bus.GetAddress", 0).Store(&address); err != nil {
		return nil, errors.New("this desktop has no channel for screen readers (at-spi2-core)")
	}
	// Some apps speak only once a screen reader is said to be there.
	_ = service.CallWithContext(asked, "org.freedesktop.DBus.Properties.Set", 0, "org.a11y.Status", "IsEnabled", dbus.MakeVariant(true)).Err
	bus, err := dbus.Connect(address)
	if err != nil {
		return nil, err
	}
	return &screenReader{ctx: ctx, bus: bus}, nil
}

// ask calls one app; one that hangs is passed over.
func (r *screenReader) ask(of readable, method string, into any, args ...any) bool {
	ctx, cancel := context.WithTimeout(r.ctx, time.Second)
	defer cancel()
	call := r.bus.Object(of.App, of.Path).CallWithContext(ctx, method, 0, args...)
	return call.Err == nil && (into == nil || call.Store(into) == nil)
}

func (r *screenReader) inside(of readable) []readable {
	var all []readable
	r.ask(of, readableName+".GetChildren", &all)
	return all
}

func (r *screenReader) name(of readable) string {
	var name dbus.Variant
	if !r.ask(of, "org.freedesktop.DBus.Properties.Get", &name, readableName, "Name") {
		return ""
	}
	text, _ := name.Value().(string)
	return strings.Join(strings.Fields(text), " ")
}

func (r *screenReader) is(of readable, state int) bool {
	var states []uint32
	return r.ask(of, readableName+".GetState", &states) && len(states) > state/32 && states[state/32]&(1<<(state%32)) != 0
}

// box is where it lies in its own window.
func (r *screenReader) box(of readable) (x, y, width, height float64) {
	var at struct{ X, Y, Width, Height int32 }
	r.ask(of, "org.a11y.atspi.Component.GetExtents", &at, uint32(1))
	return float64(at.X), float64(at.Y), float64(at.Width), float64(at.Height)
}

type frontWindow struct {
	app, window readable
	name        string
	pid         int
}

// windows are the open windows, with the program each belongs to.
func (r *screenReader) windows() []frontWindow {
	var all []frontWindow
	for _, app := range r.inside(readable{"org.a11y.atspi.Registry", "/org/a11y/atspi/accessible/root"}) {
		var pid uint32
		ctx, cancel := context.WithTimeout(r.ctx, time.Second)
		err := r.bus.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixProcessID", 0, app.App).Store(&pid)
		cancel()
		if err != nil {
			continue
		}
		name := r.name(app)
		for _, window := range r.inside(app) {
			all = append(all, frontWindow{app, window, name, int(pid)})
		}
	}
	return all
}

func isShell(name string) bool { return oneOf(name, []string{"gnome-shell"}) }

// front is the window that has the keyboard. With a pid it is that program's.
func (r *screenReader) front(pid int) (frontWindow, error) {
	all := r.windows()
	for _, one := range all {
		// The desktop's own questions, a password among them, take the keyboard
		// while the app behind them still looks active.
		if isShell(one.name) && r.is(one.window, stateActive) {
			return one, errors.New("the desktop's own panel or question is in front; ask the owner to answer or close it, or bring an app to the front with open")
		}
	}
	var shown *frontWindow
	for i, one := range all {
		if isShell(one.name) || pid > 0 && one.pid != pid {
			continue
		}
		if r.is(one.window, stateActive) {
			return one, nil
		}
		if pid > 0 && shown == nil && r.is(one.window, stateShowing) {
			shown = &all[i]
		}
	}
	if shown != nil {
		return *shown, nil
	}
	return frontWindow{}, errors.New("the app in front does not say what it is, so nothing is done in it. Bring another app to the front with open")
}

var linuxKinds = map[string]string{
	"push button": "button", "button": "button", "toggle button": "button", "push button menu": "button", "check box": "checkbox", "switch": "checkbox", "radio button": "choice",
	"combo box": "list", "entry": "field", "text": "field", "text box": "field", "search box": "field", "editbar": "field", "password text": "password field", "spin button": "stepper", "slider": "slider",
	"label": "text", "static": "text", "heading": "text", "paragraph": "text", "link": "link", "image": "picture", "icon": "picture",
	"menu item": "menu item", "check menu item": "menu item", "radio menu item": "menu item", "menu": "menu", "page tab": "tab",
	"list item": "row", "tree item": "row", "table cell": "cell",
}

// words are what the window shows. What a password field holds is never read.
// They lie at x and y of the window's own corner, or nowhere without one.
func (r *screenReader) words(window readable, corner *[2]float64) []screenWord {
	var found []screenWord
	late, seen := time.Now().Add(6*time.Second), 0
	if corner != nil {
		// Some count from inside the window's shadow, others from its edge.
		x, y, _, _ := r.box(window)
		corner = &[2]float64{corner[0] - x, corner[1] - y}
	}
	var pages []readable // fields where Tab is a letter
	var walk func(one readable, deep int)
	walk = func(one readable, deep int) {
		if seen++; len(found) >= mostWords || deep > 60 || seen > 4000 || time.Now().After(late) || r.ctx.Err() != nil {
			return
		}
		if deep > 0 && !r.is(one, stateShowing) {
			return
		}
		var role string
		r.ask(one, readableName+".GetRoleName", &role)
		if kind := linuxKinds[role]; kind != "" {
			word := screenWord{Kind: kind, Name: r.name(one), NoPlace: corner == nil}
			if kind == "field" {
				r.ask(one, "org.a11y.atspi.Text.GetText", &word.Value, int32(0), int32(200))
				word.Value = strings.Join(strings.Fields(word.Value), " ")
				if r.is(one, stateManyLines) {
					pages = append(pages, one)
				}
			}
			x, y, width, height := r.box(one)
			if corner != nil {
				word.X, word.Y = corner[0]+x+width/2, corner[1]+y+height/2
			}
			word.use = func(do string) error {
				err := r.use(one, do)
				if err != nil && do == "type" && given != nil {
					return r.tabTo(one, window, pages)
				}
				return err
			}
			if width > 0 && height > 0 && (word.Name != "" || word.Value != "" || strings.Contains(kind, "field")) {
				found = append(found, word)
			}
			if kind == "button" && word.Name != "" {
				return // its own label says the same again
			}
		}
		for _, child := range r.inside(one) {
			walk(child, deep+1)
		}
	}
	walk(window, 0)
	if len(found) < mostWords && (seen > 4000 || time.Now().After(late)) {
		found = append(found, screenWord{Kind: "text", Name: "(there is more; the look stopped here)", NoPlace: true})
	}
	return found
}

// tabTo goes to a field with the Tab key, as a person without a mouse does:
// GNOME's newer apps let no program put the keyboard in one.
func (r *screenReader) tabTo(one, window readable, pages []readable) error {
	for range 60 {
		if r.is(one, stateFocused) {
			return nil
		}
		if !r.is(window, stateActive) {
			return errors.New("another app came to the front, so nothing was typed")
		}
		next := screenStep{Do: "press", Text: "tab"}
		if slices.ContainsFunc(pages, func(page readable) bool { return r.is(page, stateFocused) }) {
			next.Text = "ctrl+tab"
		}
		if err := given.do(r.ctx, next); err != nil {
			return err
		}
		time.Sleep(60 * time.Millisecond)
	}
	return errors.New("the Tab key does not lead to it")
}

// use presses a thing, or puts the keyboard in it, through the app itself.
func (r *screenReader) use(one readable, do string) error {
	done := false
	if do == "type" {
		if done = r.is(one, stateFocused); !done {
			r.ask(one, "org.a11y.atspi.Component.GrabFocus", &done)
		}
	}
	// A row is often pressed by what lies in it, such as its switch. Some rows
	// say they were pressed and stay as they were, so one that is off must turn.
	off := r.is(one, stateCheckable) && !r.is(one, stateChecked)
	for next := []readable{one}; !done && do == "click" && len(next) > 0 && len(next) < 60; next = next[1:] {
		r.ask(next[0], "org.a11y.atspi.Action.DoAction", &done, int32(0))
		if done && off {
			done = false
			for wait := 0; wait < 10 && !done; wait++ {
				time.Sleep(100 * time.Millisecond)
				// A window that closed on the press is gone, and that is a press taken.
				done = r.is(one, stateChecked) || !r.is(one, stateCheckable)
			}
		}
		next = append(next, r.inside(next[0])...)
	}
	if !done {
		return errors.New("the app did not take it there")
	}
	return nil
}

// programOfPID names a running program, and whether Mr. Code runs inside it.
func programOfPID(pid int, calls string) (string, bool) {
	link, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	name := filepath.Base(link)
	if link == "" {
		comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
		name = strings.TrimSpace(string(comm))
	}
	if calls != "" && (terminalName(calls) || strings.HasPrefix(name, "python") || name == "") {
		// A program written in a script language runs under its name.
		name = calls
	}
	for above, steps := os.Getpid(), 0; above > 1 && steps < 32; steps++ {
		if above == pid {
			return name, true
		}
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", above))
		at := strings.LastIndex(string(stat), ") ")
		if err != nil || at < 0 {
			break
		}
		fields := strings.Fields(string(stat)[at+2:])
		if len(fields) < 2 {
			break
		}
		if above, err = strconv.Atoi(fields[1]); err != nil {
			break
		}
	}
	return name, false
}

// near says whether two lengths are the same but for a rounding.
func near(a, b float64) bool { return math.Abs(a-b) <= 0.02*math.Max(a, b) }
