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

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/daemon"
)

// runNodDaemon runs the hidden nod-daemon mode and returns nil when it did
// its work (the version line, --ensure finding a healthy daemon, or a clean
// stop after a signal).
func runNodDaemon(args []string) error {
	fs := flag.NewFlagSet("mrcode nod-daemon", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "state folder (default ~/.agent-phone)")
	port := fs.Int("port", 0, "loopback port (default from config.json, 8790)")
	ensure := fs.Bool("ensure", false, "exit 0 if a healthy daemon already listens, else serve")
	version := fs.Bool("version", false, "print version and exit")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage:\n"+
			"  mrcode nod-daemon [--dir DIR] [--port PORT] [--ensure] [--version]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version {
		fmt.Printf("mrcode nod %s\n", daemon.Version)
		return nil
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "mrcode nod-daemon: unexpected argument %q\n", fs.Arg(0))
		fs.Usage()
		return fmt.Errorf("mrcode nod-daemon: unexpected argument %q", fs.Arg(0))
	}

	stateDir := *dir
	if stateDir == "" {
		stateDir = daemon.DefaultDir()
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
		// A window still open starts the link again; with none left, the
		// address on the internet is not left standing over an empty port.
		time.Sleep(500 * time.Millisecond)
		d.CloseIdleAddress()
	case <-d.Quit(): // a newer Mr. Code takes over
	}
	if err := d.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "mrcode nod: close: %v\n", err)
		return err
	}
	return nil
}

// nodSockPath is the socket path the daemon listens on for a state folder.
// On Windows without AF_UNIX the transport is loopback TCP (bridge.json)
// and this path is only the name the bridge probes.
func nodSockPath(dir string) string {
	return filepath.Join(dir, "nod.sock")
}
