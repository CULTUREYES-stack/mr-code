package tools

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // some desktops answer with a JPEG
	"image/png"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// portal is the owner's leave to see and use the screen on a Wayland desktop.
// Their desktop asks them in its own window, and the leave ends with Mr. Code.
type portal struct {
	bus     *dbus.Conn
	heard   chan *dbus.Signal
	session dbus.ObjectPath
	stream  uint32
	area    screenArea
	asked   int
	// many says there are more screens than the one the owner chose.
	many bool
}

// given is kept while Mr. Code runs; p.browsing holds it to one step at a time.
var given *portal

const portalPath = "/org/freedesktop/portal/desktop"

func (d *portal) object() dbus.BusObject {
	return d.bus.Object("org.freedesktop.portal.Desktop", portalPath)
}

// ask puts one request to the desktop and waits for its answer, which may be
// the owner's. Options come last in every request.
func (d *portal) ask(ctx context.Context, method string, options map[string]dbus.Variant, args ...any) (map[string]dbus.Variant, error) {
	d.asked++
	options["handle_token"] = dbus.MakeVariant(fmt.Sprintf("mrcode%d", d.asked))
	var handle dbus.ObjectPath
	if err := d.object().CallWithContext(ctx, "org.freedesktop.portal."+method, 0, append(args, options)...).Store(&handle); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			d.bus.Object("org.freedesktop.portal.Desktop", handle).Call("org.freedesktop.portal.Request.Close", dbus.FlagNoReplyExpected)
			return nil, ctx.Err()
		case signal, open := <-d.heard:
			if !open {
				return nil, errors.New("the desktop closed the connection")
			}
			if signal.Path != handle || signal.Name != "org.freedesktop.portal.Request.Response" {
				continue
			}
			var code uint32
			answer := map[string]dbus.Variant{}
			if err := dbus.Store(signal.Body, &code, &answer); err != nil {
				return nil, err
			}
			if code != 0 {
				return nil, errNotGiven
			}
			return answer, nil
		}
	}
}

var errNotGiven = errors.New("the owner, or their desktop, did not allow it")

// askPortal asks the owner, through their desktop, for one screen, its mouse
// and its keyboard.
func askPortal(ctx context.Context) (*portal, error) {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	d := &portal{bus: bus, heard: make(chan *dbus.Signal, 64)}
	good := false
	defer func() {
		if !good {
			_ = bus.Close()
		}
	}()
	if err := bus.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")); err != nil {
		return nil, err
	}
	if err := bus.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.portal.Session"), dbus.WithMatchMember("Closed")); err != nil {
		return nil, err
	}
	bus.Signal(d.heard)
	answer, err := d.ask(ctx, "RemoteDesktop.CreateSession", map[string]dbus.Variant{"session_handle_token": dbus.MakeVariant("mrcode")})
	if err != nil {
		return nil, err
	}
	session, _ := answer["session_handle"].Value().(string)
	d.session = dbus.ObjectPath(session)
	if _, err := d.ask(ctx, "RemoteDesktop.SelectDevices", map[string]dbus.Variant{"types": dbus.MakeVariant(uint32(3))}, d.session); err != nil {
		return nil, err
	}
	if _, err := d.ask(ctx, "ScreenCast.SelectSources", map[string]dbus.Variant{"types": dbus.MakeVariant(uint32(1)), "multiple": dbus.MakeVariant(false)}, d.session); err != nil {
		return nil, err
	}
	if answer, err = d.ask(ctx, "RemoteDesktop.Start", map[string]dbus.Variant{}, d.session, ""); err != nil {
		return nil, err
	}
	if devices, _ := answer["devices"].Value().(uint32); devices&3 != 3 {
		return nil, fmt.Errorf("the owner allowed seeing the screen but not using both the mouse and the keyboard (%v)", answer["devices"])
	}
	var streams []struct {
		ID    uint32
		About map[string]dbus.Variant
	}
	if err := answer["streams"].Store(&streams); err != nil || len(streams) == 0 {
		return nil, errors.New("the owner chose no screen")
	}
	var place, size struct{ A, B int32 }
	_ = streams[0].About["position"].Store(&place)
	if err := streams[0].About["size"].Store(&size); err != nil {
		return nil, errors.New("the desktop did not say how large the screen is")
	}
	d.stream, d.area = streams[0].ID, screenArea{float64(place.A), float64(place.B), float64(size.A), float64(size.B)}
	good = true
	return d, nil
}

// alive says the owner has not taken their leave back.
func (d *portal) alive() bool {
	for {
		select {
		case signal, open := <-d.heard:
			if !open || signal.Name == "org.freedesktop.portal.Session.Closed" {
				return false
			}
		default:
			return d.bus.Connected()
		}
	}
}

func (d *portal) notify(ctx context.Context, what string, args ...any) error {
	err := d.object().CallWithContext(ctx, "org.freedesktop.portal.RemoteDesktop.Notify"+what, 0, append([]any{d.session, map[string]dbus.Variant{}}, args...)...).Err
	time.Sleep(15 * time.Millisecond)
	return err
}

func (d *portal) key(ctx context.Context, code int, down bool) error {
	state := uint32(0)
	if down {
		state = 1
	}
	return d.notify(ctx, "KeyboardKeysym", int32(code), state)
}

// do takes one step. What it reaches was checked before.
func (d *portal) do(ctx context.Context, step screenStep) error {
	var failed error
	try := func(err error) {
		if failed == nil {
			failed = err
		}
	}
	move := func(x, y float64) { try(d.notify(ctx, "PointerMotionAbsolute", d.stream, x-d.area.X, y-d.area.Y)) }
	button := func(which int32, states ...uint32) {
		for _, state := range states {
			try(d.notify(ctx, "PointerButton", which, state))
		}
	}
	tap := func(code int) { try(d.key(ctx, code, true)); try(d.key(ctx, code, false)) }
	if step.X != nil {
		move(*step.X, *step.Y)
	}
	const left, right = 272, 273
	switch step.Do {
	case "click":
		button(left, 1, 0)
	case "right_click":
		button(right, 1, 0)
	case "double_click":
		button(left, 1, 0, 1, 0)
	case "drag":
		button(left, 1)
		for i := 1.0; i <= 10; i++ {
			move(*step.X+(*step.ToX-*step.X)*i/10, *step.Y+(*step.ToY-*step.Y)*i/10)
		}
		button(left, 0)
	case "scroll":
		for i := 0; i < 8; i++ {
			try(d.notify(ctx, "PointerAxisDiscrete", uint32(0), map[string]int32{"up": -1, "down": 1}[step.Text]))
		}
	case "press":
		held, key, err := keyCombo(step.Text)
		if err != nil {
			return err
		}
		mods := map[string]int{"cmd": 0xffeb, "ctrl": 0xffe3, "alt": 0xffe9, "shift": 0xffe1}
		for _, name := range held {
			try(d.key(ctx, mods[name], true))
		}
		tap(keysym(pressable[key].x11))
		for _, name := range held {
			try(d.key(ctx, mods[name], false))
		}
	case "type":
		if onGNOME() && strings.ContainsFunc(step.Text, func(r rune) bool { return r > 126 }) {
			// A GNOME with an English keyboard dropped Arabic without a word. One
			// with that layout was not tried.
			return errors.New("nothing was typed: GNOME can drop Arabic, accents and emoji without a word, so they are not typed there yet. Ask the owner to type or paste this text")
		}
		for _, letter := range strings.ReplaceAll(step.Text, "\r\n", "\n") {
			switch {
			case letter == '\n':
				tap(0xff0d)
			case letter == '\t':
				tap(0xff09)
			case letter < 0x100:
				tap(int(letter))
			default:
				tap(0x01000000 + int(letter))
			}
		}
	}
	return failed
}

func onGNOME() bool { return strings.Contains(os.Getenv("XDG_CURRENT_DESKTOP"), "GNOME") }

// keysym is the number behind a key's X11 name.
func keysym(name string) int {
	known := map[string]int{"Return": 0xff0d, "Tab": 0xff09, "Escape": 0xff1b, "space": 0x20, "BackSpace": 0xff08, "Delete": 0xffff, "Home": 0xff50, "End": 0xff57, "Prior": 0xff55, "Next": 0xff56,
		"Left": 0xff51, "Up": 0xff52, "Right": 0xff53, "Down": 0xff54, "minus": '-', "equal": '=', "comma": ',', "period": '.', "slash": '/'}
	if code, ok := known[name]; ok {
		return code
	}
	if len(name) > 1 && name[0] == 'F' {
		number := 0
		_, _ = fmt.Sscan(name[1:], &number)
		return 0xffbd + number
	}
	return int(name[0])
}

// picture saves the owner's chosen screen in file.
func (d *portal) picture(ctx context.Context, file string) error {
	answer, err := d.ask(ctx, "Screenshot.Screenshot", map[string]dbus.Variant{"interactive": dbus.MakeVariant(false)}, "")
	if err != nil {
		return err
	}
	uri, _ := answer["uri"].Value().(string)
	from, err := url.Parse(uri)
	if err != nil || from.Scheme != "file" {
		return errors.New("the desktop gave no picture")
	}
	// The desktop keeps a copy among the owner's pictures; it was only for this.
	defer os.Remove(from.Path)
	in, err := os.Open(from.Path)
	if err != nil {
		return err
	}
	defer in.Close()
	full, _, err := image.Decode(in)
	if err != nil {
		return err
	}
	size := full.Bounds().Size()
	d.many = !near(float64(size.X)/float64(size.Y), d.area.Width/d.area.Height)
	cut := full.Bounds()
	if d.many {
		// The whole picture would show screens the owner did not choose.
		if cut = d.area.rectangle(); !cut.In(full.Bounds()) {
			return errors.New("this desktop gave a picture of every screen, and the one the owner chose could not be cut out of it. With one screen, or in an X11 or Sway session, it works")
		}
	}
	return savePart(full, cut, file)
}

func (s screenArea) rectangle() image.Rectangle {
	return image.Rect(int(s.X), int(s.Y), int(s.X+s.Width), int(s.Y+s.Height))
}

// savePart writes one screen's part of a picture that holds them all.
func savePart(full image.Image, part image.Rectangle, file string) error {
	if one, ok := full.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok && part.In(full.Bounds()) {
		full = one.SubImage(part)
	}
	out, err := os.Create(file)
	if err != nil {
		return err
	}
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(out, full); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
