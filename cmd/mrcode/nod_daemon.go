package main

// The hidden nod-daemon mode: Nod (the phone remote's daemon, phone web app
// and bridge) is built into mrcode, so /remote-control starts this same
// binary with the subcommand nod-daemon instead of a separate nod program.
// The mode is deliberately not listed in mrcode --help; the owner types
// /remote-control in a session.
//
// Usage:
//
//	mrcode nod-daemon [--dir DIR] [--port PORT] [--ensure] [--version]
//	mrcode nod-daemon setup [--dir DIR] [--port PORT]

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/daemon"
	"github.com/CULTUREYES-stack/mr-code/internal/nod/tailscale"
)

// runNodDaemon runs the hidden nod-daemon mode and returns nil when it did
// its work (the version line, --ensure finding a healthy daemon, setup, or
// a clean stop after a signal).
func runNodDaemon(args []string) error {
	fs := flag.NewFlagSet("mrcode nod-daemon", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "state folder (default ~/.agent-phone)")
	port := fs.Int("port", 0, "loopback port (default from config.json, 8790)")
	ensure := fs.Bool("ensure", false, "exit 0 if a healthy daemon already listens, else serve")
	version := fs.Bool("version", false, "print version and exit")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage:\n"+
			"  mrcode nod-daemon [--dir DIR] [--port PORT] [--ensure] [--version]\n"+
			"  mrcode nod-daemon setup [--dir DIR] [--port PORT]   turn on the internet link (Tailscale Funnel)\n")
		fs.PrintDefaults()
	}
	sub := ""
	if len(args) > 0 && args[0] == "setup" {
		// `nod-daemon setup --dir DIR --port PORT`: the subcommand comes
		// before its flags, so parse them without it.
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		sub = "setup"
	} else if err := fs.Parse(args); err != nil {
		return err
	}
	if *version {
		fmt.Printf("mrcode nod %s\n", daemon.Version)
		return nil
	}
	if sub == "" {
		if fs.NArg() == 1 {
			sub = fs.Arg(0)
			if sub != "setup" {
				fmt.Fprintf(os.Stderr, "mrcode nod-daemon: unknown subcommand %q\n", sub)
				fs.Usage()
				return fmt.Errorf("mrcode nod-daemon: unknown subcommand %q", sub)
			}
		} else if fs.NArg() > 1 {
			fmt.Fprintf(os.Stderr, "mrcode nod-daemon: unexpected argument %q\n", fs.Arg(1))
			fs.Usage()
			return fmt.Errorf("mrcode nod-daemon: unexpected argument %q", fs.Arg(1))
		}
	} else if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "mrcode nod-daemon: unexpected argument %q\n", fs.Arg(0))
		fs.Usage()
		return fmt.Errorf("mrcode nod-daemon: unexpected argument %q", fs.Arg(0))
	}

	stateDir := *dir
	if stateDir == "" {
		stateDir = daemon.DefaultDir()
	}

	if sub == "setup" {
		return runNodSetup(stateDir, *port)
	}

	// A healthy daemon already answering on the socket means nothing to do:
	// --ensure exits 0, a plain start says so instead of clobbering it.
	// A phone link left by an older Mr. Code makes way for this one.
	if err := daemon.ReplaceOld(stateDir); err != nil {
		fmt.Fprintf(os.Stderr, "mrcode nod: %v\n", err)
		return err
	}
	if daemon.PingSocket(nodSockPath(stateDir)) {
		if !*ensure {
			fmt.Printf("mrcode nod %s is already running\n", daemon.Version)
		}
		return nil
	}

	d, err := daemon.Start(daemon.Options{Dir: stateDir, Port: *port})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mrcode nod: %v\n", err)
		return err
	}
	fmt.Printf("mrcode nod %s listening on http://127.0.0.1:%d (state %s, socket %s)\n",
		daemon.Version, d.Port(), d.Dir(), d.SocketPath())

	// Serve until the owner presses Ctrl+C or the process is asked to stop;
	// Close stops both servers and removes the socket.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, daemon.StopSignals()...)
	select {
	case <-sig:
	case <-d.Quit(): // a newer Mr. Code takes over
	}
	if err := d.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "mrcode nod: close: %v\n", err)
		return err
	}
	return nil
}

// runNodSetup turns on the internet link: it ensures the daemon is running,
// finds Tailscale and turns Funnel on for the daemon's port, saves the
// https address in config.json, and prints either
// "Nod is ready at https://machine.tailnet.ts.net" or the plain install
// hint with the local address. A missing Tailscale is not an error: setup
// exits 0 and Nod keeps working on the loopback address.
func runNodSetup(stateDir string, port int) error {
	// Ensure the daemon: start `nod-daemon --ensure` in the background
	// unless one already answers on the socket.
	if !daemon.PingSocket(nodSockPath(stateDir)) {
		spawnErr := startNodDaemon(stateDir, port)
		deadline := time.Now().Add(10 * time.Second)
		for !daemon.PingSocket(nodSockPath(stateDir)) && time.Now().Before(deadline) {
			if spawnErr != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	store, err := daemon.OpenStore(stateDir)
	if err != nil {
		return err
	}
	if port > 0 {
		if err := store.SetPort(port); err != nil {
			return err
		}
	}
	// The daemon may have been started with a bound port already; otherwise
	// the configured port is the one Funnel publishes.
	usePort := store.Port()
	if port > 0 {
		usePort = port
	}

	ctx, cancel := context.WithTimeout(context.Background(), tailscale.FunnelTimeout+tailscale.StatusTimeout)
	defer cancel()
	url, err := tailscale.Setup(ctx, usePort)
	if err != nil {
		if !errors.Is(err, tailscale.ErrMissing) {
			// Tailscale is there but Funnel could not be turned on (off,
			// logged out, not allowed on this tailnet): say it plainly, keep
			// the local address, and keep any earlier saved public address.
			fmt.Printf("Not reachable from the internet right now (%v).\n", err)
			if saved := store.PublicURL(); saved != "" {
				fmt.Printf("Last known address: %s\n", saved)
			}
		}
		fmt.Println(tailscale.InstallHint)
		fmt.Printf("On this computer: %s\n", tailscale.LocalURL(usePort))
		return nil
	}
	url = strings.TrimRight(url, "/")
	if err := store.SetPublicURL(url); err != nil {
		return err
	}
	fmt.Printf("Nod is ready at %s\n", url)
	fmt.Printf("On this computer: %s\n", tailscale.LocalURL(usePort))
	return nil
}

// startNodDaemon launches `mrcode nod-daemon --ensure --dir DIR [--port N]`
// in the background, detached from this terminal. A nil error means it was
// started; the caller waits for the socket to answer.
func startNodDaemon(stateDir string, port int) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	// In tests (go test binary), never spawn anything.
	if len(os.Args) > 0 && (strings.HasSuffix(os.Args[0], ".test") || strings.HasSuffix(os.Args[0], ".test.exe")) {
		return errors.New("test binary")
	}
	args := []string{"nod-daemon", "--ensure", "--dir", stateDir}
	if port > 0 {
		args = append(args, "--port", fmt.Sprint(port))
	}
	return daemon.SpawnDetached(self, args, append(os.Environ(), "NOD_DIR="+stateDir))
}

// nodSockPath is the socket path the daemon listens on for a state folder.
// On Windows without AF_UNIX the transport is loopback TCP (bridge.json)
// and this path is only the name the bridge probes.
func nodSockPath(dir string) string {
	return filepath.Join(dir, "nod.sock")
}
