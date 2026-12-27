package tools

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestScreensAreReadFromXrandr(t *testing.T) {
	said := "Monitors: 2\n 0: +HDMI-1 1920/531x1080/299+0+120  HDMI-1\n 1: +*eDP-1 2560/344x1600/215+1920+0  eDP-1"
	areas := xMonitors(said)
	if len(areas) != 2 || areas[0] != (screenArea{1920, 0, 2560, 1600}) || areas[1] != (screenArea{0, 120, 1920, 1080}) {
		t.Fatal(areas)
	}
	for name, want := range map[string]int{"Return": 0xff0d, "F5": 0xffc2, "s": 's', "minus": '-'} {
		if keysym(name) != want {
			t.Errorf("%s: %x", name, keysym(name))
		}
	}
}

// ownerAnswers plays the owner in front of their desktop's own window, which
// asks which screen to share and whether to allow the mouse. It runs only on
// the test's own desktop.
func ownerAnswers(t *testing.T) {
	if desktop() == "sway" && os.Getenv("WLR_BACKENDS") == "headless" {
		plugMouse(t)
	}
	if os.Getenv("MRCODE_PORTAL_OWNER") != "" {
		plugKeyboard(t)
	}
	if os.Getenv("MRCODE_PORTAL_OWNER") == "" {
		return
	}
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	// The one question about pictures is answered beforehand.
	if err := bus.Object("org.freedesktop.impl.portal.PermissionStore", "/org/freedesktop/impl/portal/PermissionStore").Call("org.freedesktop.impl.portal.PermissionStore.SetPermission", 0, "screenshot", true, "screenshot", "", []string{"yes"}).Err; err != nil {
		t.Log("permission store:", err)
	}
	_ = bus.Close()
	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(stop)
	go func() {
		pressed := map[string]bool{}
		for ctx.Err() == nil {
			time.Sleep(time.Second)
			reader, err := openReader(ctx)
			if err != nil {
				continue
			}
			for _, window := range reader.windows() {
				if !strings.Contains(window.name, "portal") {
					continue
				}
				words := reader.words(window.window, nil)
				for _, word := range words {
					if key := word.Kind + " " + word.Name; !pressed[key] {
						pressed[key] = true
						t.Logf("the desktop's window: %s %q %q", word.Kind, word.Name, word.Value)
						if word.Kind == "checkbox" || word.Kind == "row" {
							t.Log("  pressed:", word.use("click"))
						}
					}
				}
				for _, word := range words {
					if word.Kind == "button" && (word.Name == "Share" || word.Name == "Allow") {
						t.Log("  answered:", word.use("click"))
					}
				}
			}
			_ = reader.bus.Close()
		}
	}()
}

// plugMouse gives a Sway without a monitor the mouse it has no hardware for:
// apps there are told of no pointer otherwise. It only exists; swaymsg moves it.
func plugMouse(t *testing.T) {
	socket, err := net.Dial("unix", filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("WAYLAND_DISPLAY")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	word := binary.NativeEndian
	send := func(object, call uint32, args ...any) {
		var body []byte
		for _, arg := range args {
			switch arg := arg.(type) {
			case int:
				body = word.AppendUint32(body, uint32(arg))
			case uint32:
				body = word.AppendUint32(body, arg)
			case string:
				body = append(word.AppendUint32(body, uint32(len(arg)+1)), arg...)
				body = append(body, make([]byte, 4-len(arg)%4)...)
			}
		}
		_, err := socket.Write(append(word.AppendUint32(word.AppendUint32(nil, object), uint32(len(body)+8)<<16|call), body...))
		if err != nil {
			t.Fatal(err)
		}
	}
	const maker = "zwlr_virtual_pointer_manager_v1"
	send(1, 1, 2) // the list of what Sway offers
	_ = socket.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		head := make([]byte, 8)
		if _, err := io.ReadFull(socket, head); err != nil {
			t.Fatal("Sway offers no mouse of its own making:", err)
		}
		body := make([]byte, word.Uint32(head[4:])>>16-8)
		if _, err := io.ReadFull(socket, body); err != nil {
			t.Fatal(err)
		}
		if word.Uint32(head) == 2 && bytes.Contains(body, []byte(maker+"\x00")) {
			send(2, 0, word.Uint32(body), maker, 1, 3)
			send(3, 0, 0, 4)
			time.Sleep(500 * time.Millisecond)
			return
		}
	}
}

// plugKeyboard gives a GNOME without a monitor the keyboard and mouse it has
// no hardware for: no app there is ever the active one otherwise.
func plugKeyboard(t *testing.T) {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	const name = "org.gnome.Mutter.RemoteDesktop"
	var session dbus.ObjectPath
	if err := bus.Object(name, "/org/gnome/Mutter/RemoteDesktop").Call(name+".CreateSession", 0).Store(&session); err != nil {
		t.Fatal(err)
	}
	call := func(what string, args ...any) {
		if err := bus.Object(name, session).Call(name+".Session."+what, 0, args...).Err; err != nil {
			t.Fatal(what, err)
		}
	}
	call("Start")
	call("NotifyKeyboardKeysym", uint32(0xffe1), true) // shift, alone
	call("NotifyKeyboardKeysym", uint32(0xffe1), false)
	call("NotifyPointerMotionRelative", 1.0, 1.0)
	time.Sleep(500 * time.Millisecond)
}

// showTree tells what the apps say of themselves, for a test that failed.
func showTree(t *testing.T) {
	reader, err := openReader(context.WithoutCancel(t.Context()))
	if err != nil {
		t.Log(err)
		return
	}
	defer reader.bus.Close()
	var show func(one readable, deep int)
	show = func(one readable, deep int) {
		var role string
		var states []uint32
		reader.ask(one, readableName+".GetRoleName", &role)
		reader.ask(one, readableName+".GetState", &states)
		x, y, width, height := reader.box(one)
		t.Logf("%s%s %q %x %v,%v %vx%v", strings.Repeat(" ", deep), role, reader.name(one), states, x, y, width, height)
		for _, child := range reader.inside(one) {
			if deep < 14 {
				show(child, deep+1)
			}
		}
	}
	for _, window := range reader.windows() {
		t.Log(window.name, window.pid)
		if !isShell(window.name) {
			show(window.window, 1)
		} else {
			t.Log("active:", reader.is(window.window, stateActive))
		}
	}
}

// A second screen is seen on its own, with its own size.
func TestTheSecondScreenIsSeen(t *testing.T) {
	_, p := realScreen(t)
	if os.Getenv("MRCODE_TWO_SCREENS") == "" {
		t.Skip("this desktop has one screen")
	}
	if desktop() == "x11" {
		for _, monitor := range [][]string{{"--setmonitor", "LEFT", "700/170x800/200+0+0", "screen"}, {"--setmonitor", "RIGHT", "580/170x800/200+700+0", "none"}} {
			if out, err := exec.Command("xrandr", monitor...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			defer exec.Command("xrandr", "--delmonitor", monitor[1]).Run()
		}
	}
	if said, _ := exec.Command("xrandr", "--listmonitors").CombinedOutput(); desktop() == "x11" {
		t.Logf("%s", said)
	}
	for _, want := range []string{`{"screen":2}`, `{"screen":1}`} {
		result, err := p.computer(t.Context(), []byte(want))
		if err != nil || result.IsError {
			t.Fatal(err, result.Content)
		}
		size := map[bool]string{true: "580 by 800", false: "700 by 800"}[want == `{"screen":2}`]
		if desktop() == "sway" {
			size = map[bool]string{true: "640 by 480", false: "1280 by 800"}[want == `{"screen":2}`]
		}
		if !strings.Contains(result.Content, "of 2, as a picture of "+size) {
			t.Fatal(result.Content)
		}
	}
}

// What is typed in a password field is not read back.
func TestAPasswordFieldIsNotRead(t *testing.T) {
	use, _ := realScreen(t)
	cmd := exec.CommandContext(t.Context(), "zenity", "--password", "--title=mrcode secret")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	time.Sleep(3 * time.Second)
	seen := use(map[string]any{"do": "type", "text": "hunter2"})
	if _, windows, found := strings.Cut(seen, "Open windows"); !found || strings.Contains(windows, "hunter2") || !strings.Contains(seen, "field") {
		showTree(t)
		t.Error(seen)
	}
	use(map[string]any{"do": "click", "on": "OK"})
	_ = cmd.Wait()
}

// On a desktop that does not say what lies under the mouse, a click waits for
// the app to fill the screen.
func TestAClickOnWaylandNeedsAFullWindow(t *testing.T) {
	use, p := realScreen(t)
	if desktop() != "portal" {
		t.Skip("this desktop says what lies under the mouse")
	}
	cmd := exec.CommandContext(t.Context(), "gjs", "-c", `imports.gi.versions.Gtk = '4.0'; const {Gtk, GLib} = imports.gi; Gtk.init();
const loop = new GLib.MainLoop(null, false), w = new Gtk.Window({title: 'mrcode page', default_width: 500, default_height: 400}), box = new Gtk.Box({orientation: Gtk.Orientation.VERTICAL});
const page = new Gtk.TextView({vexpand: true}), size = new Gtk.Entry(), ok = new Gtk.Button({label: 'OK'});
size.update_property([Gtk.AccessibleProperty.LABEL], ['Size']);
ok.connect('clicked', () => { print(page.buffer.text + '|' + size.text); loop.quit(); });
box.append(page); box.append(size); box.append(ok); w.set_child(box); w.present(); loop.run();`)
	cmd.Stderr = os.Stderr
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	time.Sleep(3 * time.Second)
	use()
	result, err := p.computer(t.Context(), []byte(`{"steps":[{"do":"click","x":640,"y":400}]}`))
	if err != nil || !result.IsError || !strings.Contains(result.Content, "does not say which window") {
		t.Fatal(err, result.Content)
	}
	use(map[string]any{"do": "press", "text": "cmd+arrowup"}, map[string]any{"do": "wait", "text": "1"})
	use(map[string]any{"do": "click", "x": 640, "y": 400}, map[string]any{"do": "type", "text": "Quince"},
		map[string]any{"do": "type", "on": "Size", "text": "Large"}, map[string]any{"do": "click", "on": "OK"})
	_ = cmd.Wait()
	if got := strings.TrimSpace(out.String()); got != "Quince|Large" {
		t.Fatalf("%q", got)
	}
}
