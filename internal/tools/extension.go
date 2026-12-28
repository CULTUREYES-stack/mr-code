package tools

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/extension"
)

// The Mr. Code extension lets Mr. Code into the owner's own browser under his
// own name, in a tab group of his own. The browser starts this program as the
// extension's helper ("native messaging host"); a Mr. Code session reaches
// that helper through a socket only the owner's account can open.
const extensionHost = "ae.cultureyes.mrcode"

// extensionIDs are the extensions the helper answers.
// The first is the ID the key in extension/manifest.json gives, for the copy
// the owner loads from Mr. Code's folder.
// shortcut: add the Chrome Web Store's ID once the store lists it.
var extensionIDs = []string{"fdfinneodamghafbkjohjklmmebiaocc"}

// hostsFolder holds one socket per running helper. A variable for tests.
// It is inside browserHome, which no sandboxed command reaches.
var hostsFolder = func() string {
	if home := browserHome(); home != "" {
		return filepath.Join(home, "hosts")
	}
	return ""
}

// hostProgram is the program the browser starts as the helper. A variable for
// tests.
var hostProgram = os.Executable

// errOwnerCanceled is the owner pressing Cancel on the browser's bar.
var errOwnerCanceled = errors.New("the owner pressed Cancel on the Mr. Code bar in their browser")

type mustAsk struct{}

// AskingAgain marks a step the owner is asked about whatever their saved
// rules allow; a rule that says no still holds.
func AskingAgain(ctx context.Context) context.Context { return context.WithValue(ctx, mustAsk{}, true) }

// MustAsk reports a step marked by AskingAgain.
func MustAsk(ctx context.Context) bool { return ctx.Value(mustAsk{}) != nil }

// The browser frames each message with its length, in this machine's order.
// The same frames go through the socket.
func readFrame(r io.Reader) ([]byte, error) {
	var size uint32
	if err := binary.Read(r, binary.NativeEndian, &size); err != nil {
		return nil, err
	}
	// Chrome sends at most 64 MB to its helper; a larger length is not a frame.
	if size > 64<<20 {
		return nil, fmt.Errorf("a frame of %d bytes is larger than the browser sends", size)
	}
	data := make([]byte, size)
	_, err := io.ReadFull(r, data)
	return data, err
}

func writeFrame(w io.Writer, data []byte) error {
	frame := binary.NativeEndian.AppendUint32(make([]byte, 0, 4+len(data)), uint32(len(data)))
	_, err := w.Write(append(frame, data...))
	return err
}

// frameLimit is the most the browser takes in one message from its helper.
const frameLimit = 1 << 20

// RunBrowserHost is the helper the browser starts for the extension. origin
// is the extension that asked; the helper lives as long as the browser keeps
// it, and serves one Mr. Code session at a time.
func RunBrowserHost(origin string) error {
	return serveHost(origin, os.Stdin, os.Stdout, hostsFolder())
}

func serveHost(origin string, in io.Reader, out io.Writer, folder string) error {
	if !slices.ContainsFunc(extensionIDs, func(id string) bool { return origin == "chrome-extension://"+id+"/" }) {
		return fmt.Errorf("%s is not the Mr. Code extension", origin)
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	// A folder made before keeps the mode it had: it is this user's alone.
	if err := os.Chmod(folder, 0o700); err != nil {
		return err
	}
	place := filepath.Join(folder, fmt.Sprintf("%d.sock", os.Getpid()))
	_ = os.Remove(place)
	listener, err := net.Listen("unix", place)
	if err != nil {
		return err
	}
	defer os.Remove(place)
	defer listener.Close()

	var lock sync.Mutex
	var session net.Conn
	toBrowser := func(data []byte) error {
		lock.Lock()
		defer lock.Unlock()
		return writeFrame(out, data)
	}
	ended := make(chan error, 1)
	go func() {
		for {
			data, err := readFrame(in)
			if err != nil {
				ended <- nil // the browser let the helper go
				return
			}
			lock.Lock()
			if session != nil {
				_ = writeFrame(session, data)
			}
			lock.Unlock()
		}
	}()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				ended <- err
				return
			}
			lock.Lock()
			busy := session != nil
			if !busy {
				session = conn
				_ = writeFrame(conn, []byte(`{"method":"MrCode.hello"}`))
			}
			lock.Unlock()
			if busy {
				_ = writeFrame(conn, []byte(`{"method":"MrCode.busy"}`))
				conn.Close()
				continue
			}
			go func() {
				for {
					data, err := readFrame(conn)
					if err != nil {
						break
					}
					if len(data) > frameLimit {
						var message devtools
						_ = json.Unmarshal(data, &message)
						reply, _ := json.Marshal(devtools{ID: message.ID, ErrorInfo: &struct {
							Message string `json:"message"`
						}{"the message is too large for the browser"}})
						lock.Lock()
						_ = writeFrame(conn, reply)
						lock.Unlock()
						continue
					}
					if toBrowser(data) != nil {
						break
					}
				}
				lock.Lock()
				session = nil
				lock.Unlock()
				conn.Close()
				// What Mr. Code held is let go, and the browser's bar goes.
				_ = toBrowser([]byte(`{"method":"MrCode.bye"}`))
			}()
		}
	}()
	return <-ended
}

// extensionInstalled reports whether one of the owner's browsers has Mr.
// Code's extension. One from the store has its folder; one added from a
// folder is only named in the profile's settings.
func extensionInstalled(browsers []ownerBrowser) bool {
	return slices.ContainsFunc(browsers, func(b ownerBrowser) bool {
		return slices.ContainsFunc(extensionIDs, func(id string) bool {
			found, _ := filepath.Glob(filepath.Join(b.folder, "*", "Extensions", id))
			settings, _ := filepath.Glob(filepath.Join(b.folder, "*", "*Preferences"))
			return len(found) > 0 || slices.ContainsFunc(settings, func(file string) bool {
				data, _ := os.ReadFile(file)
				return strings.Contains(string(data), id)
			})
		})
	})
}

// reachExtension connects to the extension's helper. One the browser has not
// started yet is waited for: the extension looks for it every minute.
func reachExtension(ctx context.Context) *wire {
	late := time.Now().Add(75 * time.Second)
	for {
		places, _ := filepath.Glob(filepath.Join(hostsFolder(), "*.sock"))
		for _, place := range places {
			if w := dialHost(place); w != nil {
				return w
			}
		}
		if time.Now().After(late) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}

// unpackExtension puts the extension in a folder the owner's browser loads it
// from, as this Mr. Code has it.
func unpackExtension() (string, error) {
	folder := filepath.Join(browserHome(), "extension")
	err := fs.WalkDir(extension.Files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := extension.Files.ReadFile(name)
		if err != nil {
			return err
		}
		file := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		return os.WriteFile(file, data, 0o600)
	})
	return folder, err
}

func dialHost(place string) *wire {
	conn, err := net.DialTimeout("unix", place, 2*time.Second)
	if err != nil {
		return nil
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	first, err := readFrame(conn)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil || string(first) != `{"method":"MrCode.hello"}` {
		conn.Close()
		return nil
	}
	return newWire(func() ([]byte, error) { return readFrame(conn) }, func(data []byte) error { return writeFrame(conn, data) }, conn.Close)
}

// installHosts tells each of the owner's browsers where the helper is. It
// runs only after the owner allowed Mr. Code into their browser.
func installHosts(browsers []ownerBrowser) {
	program, err := hostProgram()
	if err != nil {
		return
	}
	if real, err := filepath.EvalSymlinks(program); err == nil {
		program = real
	}
	origins := make([]string, len(extensionIDs))
	for i, id := range extensionIDs {
		origins[i] = "chrome-extension://" + id + "/"
	}
	manifest, _ := json.MarshalIndent(map[string]any{
		"name": extensionHost, "description": "Mr. Code", "path": program, "type": "stdio", "allowed_origins": origins,
	}, "", "  ")
	write := func(file string) bool {
		if old, err := os.ReadFile(file); err == nil && string(old) == string(manifest) {
			return true
		}
		return os.MkdirAll(filepath.Dir(file), 0o700) == nil && os.WriteFile(file, manifest, 0o600) == nil
	}
	if runtime.GOOS != "windows" {
		for _, b := range browsers {
			write(filepath.Join(b.folder, "NativeMessagingHosts", extensionHost+".json"))
		}
		return
	}
	// On Windows the browser finds the file through the registry.
	file := filepath.Join(filepath.Dir(hostsFolder()), extensionHost+".json")
	if !write(file) {
		return
	}
	keys := map[string]string{"Google Chrome": `Google\Chrome`, "Microsoft Edge": `Microsoft\Edge`, "Brave Browser": `BraveSoftware\Brave-Browser`, "Chromium": `Chromium`}
	for _, b := range browsers {
		register(`HKCU\Software\`+keys[b.name]+`\NativeMessagingHosts\`+extensionHost, file)
	}
}

// register writes one place in Windows' registry; tests replace it.
var register = func(key, file string) {
	_ = exec.Command("reg", "add", key, "/ve", "/t", "REG_SZ", "/d", file, "/f").Run()
}
