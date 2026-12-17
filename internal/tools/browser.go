package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"
)

var errBrowserGone = errors.New("the browser was closed")

// wire carries the messages between Mr. Code and one browser. It listens all
// the time, so a step the owner stops leaves the browser as it is.
type wire struct {
	heard chan devtools
	put   func([]byte) error
	close func()
	last  atomic.Int64
	lock  sync.Mutex
}

func newWire(get func() ([]byte, error), put func([]byte) error, shut func() error) *wire {
	over := make(chan struct{})
	w := &wire{heard: make(chan devtools, 64), put: put}
	w.close = sync.OnceFunc(func() { close(over); _ = shut() })
	go func() {
		defer close(w.heard)
		for {
			data, err := get()
			if err != nil {
				return
			}
			var message devtools
			if json.Unmarshal(data, &message) != nil {
				continue
			}
			select {
			case w.heard <- message:
			case <-over:
				return
			}
		}
	}()
	return w
}

func (w *wire) number() int { return int(w.last.Add(1)) }

func (w *wire) send(message devtools) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	w.lock.Lock()
	defer w.lock.Unlock()
	if w.put(data) != nil {
		return errBrowserGone
	}
	return nil
}

// runningBrowser is a browser Mr. Code started.
type runningBrowser struct {
	wire   *wire
	exited chan struct{}
	stop   func()
}

func (b *runningBrowser) kill() {
	b.wire.close()
	b.stop()
	<-b.exited
}

func (b *runningBrowser) gone() bool {
	select {
	case <-b.exited:
		return true
	default:
		return false
	}
}

// startBrowser starts a browser on its own profile. Where the system allows
// it, they speak through a pipe only Mr. Code holds: a port would be open to
// every program on this computer, and this browser may hold sign-ins.
func startBrowser(ctx context.Context, browser, profile string, args ...string) (*runningBrowser, error) {
	life, stop := context.WithCancel(context.Background())
	args = append(args, "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check")
	pipe := runtime.GOOS != "windows"
	if pipe {
		args = append(args, "--remote-debugging-pipe")
	} else {
		// shortcut: on Windows another program here could reach this port; use
		// --remote-debugging-io-pipes once a sandbox there makes it matter.
		args = append(args, "--remote-debugging-port=0")
		_ = os.Remove(filepath.Join(profile, portFile))
	}
	cmd := exec.CommandContext(life, browser, append(args, "about:blank")...)
	cmd.Env = CommandEnv(os.Environ())
	if pass := os.Getenv("XAUTHORITY"); pass != "" {
		// The way to an X11 screen. Commands go without: it opens every window.
		cmd.Env = append(cmd.Env, "XAUTHORITY="+pass)
	}
	stopWhole(cmd)
	cmd.WaitDelay = time.Second
	var in, out, theirIn, theirOut *os.File
	if pipe {
		var err, outErr error
		theirIn, in, err = os.Pipe()
		out, theirOut, outErr = os.Pipe()
		if err != nil || outErr != nil {
			stop()
			return nil, errors.Join(err, outErr)
		}
		cmd.ExtraFiles = []*os.File{theirIn, theirOut}
	}
	err := cmd.Start()
	if pipe {
		_, _ = theirIn.Close(), theirOut.Close()
	}
	if err != nil {
		stop()
		if pipe {
			_, _ = in.Close(), out.Close()
		}
		return nil, fmt.Errorf("the browser did not start: %w", err)
	}
	b := &runningBrowser{exited: make(chan struct{}), stop: stop}
	go func() { _ = cmd.Wait(); close(b.exited) }()
	if pipe {
		read := bufio.NewReaderSize(out, 1<<20)
		b.wire = newWire(func() ([]byte, error) {
			data, err := read.ReadBytes(0)
			return bytes.TrimSuffix(data, []byte{0}), err
		}, func(data []byte) error {
			_, err := in.Write(append(data, 0))
			return err
		}, func() error { return errors.Join(in.Close(), out.Close()) })
		return b, nil
	}
	for b.wire == nil {
		if port, path := openPort(profile); path != "" {
			if b.wire, err = dialBrowser(ctx, port, path); err != nil {
				stop()
				<-b.exited
				return nil, fmt.Errorf("the browser did not answer: %w", err)
			}
			break
		}
		select {
		case <-b.exited:
			stop()
			return nil, errBrowserGone
		case <-ctx.Done():
			stop()
			<-b.exited
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return b, nil
}

// portFile is where a browser that takes connections says how to reach it.
const portFile = "DevToolsActivePort"

func openPort(profile string) (port, path string) {
	data, err := os.ReadFile(filepath.Join(profile, portFile))
	if err != nil {
		return "", ""
	}
	port, path, _ = strings.Cut(strings.TrimSpace(string(data)), "\n")
	return strings.TrimSpace(port), strings.TrimSpace(path)
}

// dialBrowser speaks to a browser on this computer. It names no origin: the
// browser refuses every connection that does, since web pages always name one.
func dialBrowser(ctx context.Context, port, path string) (*wire, error) {
	config, err := websocket.NewConfig("ws://127.0.0.1:"+port+path, "http://mrcode.invalid")
	if err != nil {
		return nil, err
	}
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, err
	}
	held := context.AfterFunc(ctx, func() { _ = raw.Close() })
	conn, err := websocket.NewClient(config, &noOrigin{ReadWriteCloser: raw})
	held()
	if err != nil {
		_ = raw.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", errBrowserRefused, err)
	}
	conn.MaxPayloadBytes = 64 << 20
	return newWire(func() ([]byte, error) {
		var data []byte
		err := websocket.Message.Receive(conn, &data)
		return data, err
	}, func(data []byte) error { return websocket.Message.Send(conn, string(data)) }, conn.Close), nil
}

var errBrowserRefused = errors.New("the browser refused the connection")

// noOrigin leaves the Origin line out of the first message, the handshake.
type noOrigin struct {
	io.ReadWriteCloser
	greeted bool
}

func (c *noOrigin) Write(data []byte) (int, error) {
	if c.greeted {
		return c.ReadWriteCloser.Write(data)
	}
	c.greeted = true
	before, rest, found := bytes.Cut(data, []byte("\r\nOrigin: "))
	if !found {
		return c.ReadWriteCloser.Write(data)
	}
	_, after, _ := bytes.Cut(rest, []byte("\r\n"))
	if _, err := c.ReadWriteCloser.Write(append(append(bytes.Clone(before), "\r\n"...), after...)); err != nil {
		return 0, err
	}
	return len(data), nil
}
