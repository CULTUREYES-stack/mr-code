package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestRepositoryHoldsOnlyTheProduct: the repository holds the code and its
// user-facing files; notes and plans stay outside it.
func TestRepositoryHoldsOnlyTheProduct(t *testing.T) {
	out, err := exec.Command("git", "-C", "../..", "ls-files").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	allowed := map[string]bool{".gitignore": true, ".goreleaser.yaml": true, "LICENSE": true, "Makefile": true, "README.md": true, "CONTRIBUTING.md": true, "SECURITY.md": true, "CODE_OF_CONDUCT.md": true, ".github/CODEOWNERS": true, ".github/dependabot.yml": true, ".github/pull_request_template.md": true, "CHANGELOG.md": true, "THIRD_PARTY_NOTICES.txt": true, "legal.go": true, "docs/usage.md": true, "Formula/mrcode.rb": true,
		// Built into the program: how it uses the screen on macOS and Windows.
		"internal/tools/computer_darwin.js": true, "internal/tools/computer_windows.ps1": true,
		// Built into the program: the small model that finds code by its meaning.
		"internal/tools/meaning.bin": true}
	for _, name := range strings.Fields(string(out)) {
		switch {
		case allowed[name], strings.HasSuffix(name, ".go"), name == "go.mod", name == "go.sum",
			strings.HasPrefix(name, ".github/workflows/"), strings.HasPrefix(name, ".github/ISSUE_TEMPLATE/"), strings.HasPrefix(name, "scripts/"), strings.HasPrefix(name, "npm/"), strings.HasPrefix(name, "extension/"),
			// The embedded phone remote app (Nod): HTML, CSS, JS, manifest, icons and fonts.
			strings.HasPrefix(name, "internal/nod/web/"),
			// His own skills, built into the program.
			strings.HasPrefix(name, "ownskills/"),
			// The animated README demos: light and dark SVG.
			strings.HasPrefix(name, "docs/demos/"),
			// The README's brand lockups, hero and real screen captures.
			strings.HasPrefix(name, "docs/assets/"):
		default:
			t.Errorf("%s is not part of the product", name)
		}
	}
}

// What a build or a system leaves, and two documents that described work long
// done, are never committed.
func TestNothingLeftOverIsCommitted(t *testing.T) {
	out, err := exec.Command("git", "-C", "../..", "ls-files").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	for _, name := range strings.Split(string(out), "\n") {
		top, _, _ := strings.Cut(name, "/")
		if slices.Contains([]string{"mrcode", "dist", "bin", ".mrcode-test", "PHASES.md", "REMARKS.md"}, top) || strings.Contains(name, "__pycache__/") || strings.HasSuffix(name, ".DS_Store") {
			t.Errorf("%s is committed; it must never be", name)
		}
	}
}

// TestGitignoreCoversBuildOutput covers the guard that stops a mistake reaching
// a push: the binary and the release output are ignored.
func TestGitignoreCoversBuildOutput(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("../..", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	ignored := string(data)
	for _, want := range []string{"/mrcode", "/dist/"} {
		if !slices.Contains(strings.Fields(ignored), want) {
			t.Errorf(".gitignore does not cover %s", want)
		}
	}
}

// Every Go file is gofmt-formatted, so a change is never mixed with layout.
func TestEveryGoFileIsFormatted(t *testing.T) {
	err := filepath.WalkDir("../..", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
		if formatted, err := format.Source(source); err != nil || !bytes.Equal(formatted, source) {
			t.Errorf("%s is not gofmt-formatted", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The release fills the one formula and the one npm package from its own
// checksums: no placeholder is left, and both carry the release's version.
func TestReleasePackagesAreFilledFromChecksums(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the release runs on Linux")
	}
	dist := t.TempDir()
	var sums strings.Builder
	for i, plat := range []string{"darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64", "windows_amd64"} {
		ext := ".tar.gz"
		if strings.HasPrefix(plat, "windows") {
			ext = ".zip"
		}
		fmt.Fprintf(&sums, "%064d  mrcode_%s%s\n", i+1, plat, ext)
	}
	if err := os.WriteFile(filepath.Join(dist, "checksums.txt"), []byte(sums.String()), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "../../scripts/package.sh", "v1.2.3", dist).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	formula, _ := os.ReadFile(filepath.Join(dist, "mrcode.rb"))
	pkg, _ := os.ReadFile(filepath.Join(dist, "npm", "package.json"))
	if !strings.Contains(string(formula), `version "1.2.3"`) || strings.Contains(string(formula), "SHA_") || strings.Contains(string(formula), "VERSION") ||
		!strings.Contains(string(formula), fmt.Sprintf("%064d", 1)) || !strings.Contains(string(formula), fmt.Sprintf("%064d", 4)) {
		t.Fatalf("the formula was not filled:\n%s", formula)
	}
	if !strings.Contains(string(pkg), `"version": "1.2.3"`) {
		t.Fatalf("the npm package does not carry the version:\n%s", pkg)
	}
	for _, name := range []string{"bin/install.js", "bin/mrcode.js", "README.md", "LICENSE"} {
		if _, err := os.Stat(filepath.Join(dist, "npm", name)); err != nil {
			t.Errorf("the npm package lacks %s", name)
		}
	}
}

// /update hands over to Homebrew or npm when one of them installed Mr. Code.
func TestUpdateDefersToThePackageManager(t *testing.T) {
	for path, want := range map[string]string{
		"/opt/homebrew/Cellar/mrcode/1.2.3/bin/mrcode":  "brew upgrade mrcode",
		"/usr/local/lib/node_modules/mrcode/bin/mrcode": "npm install -g mrcode@latest",
		"/Users/someone/.local/bin/mrcode":              "",
	} {
		if got := packageManager(path); !strings.Contains(got, want) || (want == "" && got != "") {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// An install says it worked only when the program at its final place starts;
// otherwise the folder is as it was.
func TestInstallerFinalLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this installer is for macOS and Linux")
	}
	installer, err := filepath.Abs("../../scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	// The fake programs answer the installer's two probes like the real
	// mrcode: --version (mrcode x.y.z) and nod-daemon --version (mrcode nod x.y.z).
	const works = "#!/bin/sh\nif [ \"$1\" = nod-daemon ] && [ \"$2\" = --version ]; then echo 'mrcode nod 0.1.0'; exit 0; fi\necho 'mrcode 9.9.9'\n"
	const fails = "#!/bin/sh\ncase \"$0\" in */mrcode) exit 137;; esac\nif [ \"$1\" = nod-daemon ] && [ \"$2\" = --version ]; then echo 'mrcode nod 0.1.0'; exit 0; fi\necho 'mrcode 9.9.9'\n"
	// A build without the phone remote: --version answers, nod-daemon --version does not.
	const noNod = "#!/bin/sh\necho 'mrcode 9.9.9'\n"
	const old = "#!/bin/sh\necho 'mrcode 1.0.0'\n# the version before\n"
	for _, c := range []struct {
		name, program, before string
		stuck                 bool
		want                  string
	}{
		{"a new install", works, "", false, "Installed Mr. Code"},
		{"an update", works, old, false, "Updated Mr. Code"},
		{"a new install that cannot start", fails, "", false, "nothing was installed"},
		{"an update that cannot start", fails, old, false, "rolled back to previous version"},
		{"an update that cannot start or go back", fails, old, true, "is kept at"},
		{"a build without the phone remote", noNod, "", false, "has no phone remote built in"},
		{"an update to a build without the phone remote", noNod, old, false, "has no phone remote built in"},
	} {
		t.Run(c.name, func(t *testing.T) {
			served, bin, dir := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "in stall")
			write := func(path, text string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(path, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			system := fmt.Sprintf("mrcode_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
			write(filepath.Join(served, "mrcode"), c.program, 0o755)
			if out, err := exec.Command("tar", "-czf", filepath.Join(served, system), "-C", served, "mrcode").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			archive, err := os.ReadFile(filepath.Join(served, system))
			if err != nil {
				t.Fatal(err)
			}
			checksums := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), system))
			write(filepath.Join(served, "checksums.txt"), string(checksums), 0o644)
			write(filepath.Join(served, "checksums.pin"), fmt.Sprintf("# pins\nv9.9.9 %x\n", sha256.Sum256(checksums)), 0o644)
			write(filepath.Join(bin, "curl"), "#!/bin/sh\nfor a; do case \"$a\" in https://*) from=${a##*/};; esac; to=$a; done\nexec cp '"+served+"'/\"$from\" \"$to\"\n", 0o755)
			if c.stuck {
				mv, err := exec.LookPath("mv")
				if err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(bin, "mv"), "#!/bin/sh\n[ -e '"+bin+"/moved' ] && exit 1\n: > '"+bin+"/moved'\nexec "+mv+" \"$@\"\n", 0o755)
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(dir, "mrcode.old"), "someone else's file", 0o600)
			if c.before != "" {
				write(filepath.Join(dir, "mrcode"), c.before, 0o755)
			}

			cmd := exec.Command("sh", installer)
			cmd.Env = append(cmd.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "MRCODE_INSTALL_DIR="+dir, "MRCODE_VERSION=", "MRCODE_REPOSITORY=", "MRCODE_UPDATE=")
			out, err := cmd.CombinedOutput()
			good := c.program == works
			if (err == nil) != good || !strings.Contains(string(out), c.want) || strings.Contains(string(out), "Mr. Code at") != good {
				t.Errorf("%v, said:\n%s", err, out)
			}

			want := map[string]string{"mrcode.old": "someone else's file"}
			if good {
				want["mrcode"] = works
			} else if c.before != "" && !c.stuck {
				want["mrcode"] = old
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			kept := ""
			for _, entry := range entries {
				path := filepath.Join(dir, entry.Name())
				data, _ := os.ReadFile(path)
				switch text, known := want[entry.Name()]; {
				case known && text == string(data):
					delete(want, entry.Name())
				case c.stuck && string(data) == old:
					kept = path
				case c.stuck && entry.Name() == "mrcode":
				default:
					t.Errorf("%s was left or changed", entry.Name())
				}
			}
			if len(want) != 0 || c.stuck && (kept == "" || !strings.Contains(string(out), kept)) {
				t.Errorf("missing %v, kept %q, said:\n%s", want, kept, out)
			}
			if info, err := os.Stat(filepath.Join(dir, "mrcode")); c.before != "" && (err != nil || info.Mode().Perm() != 0o755) {
				t.Errorf("the program's permissions: %v %v", info, err)
			}
		})
	}
}

// A release whose checksums or archive do not match the trust anchor is
// refused before anything is unpacked.
func TestInstallerRefusesTamperedReleases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this installer is for macOS and Linux")
	}
	installer, err := filepath.Abs("../../scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	program := "#!/bin/sh\nif [ \"$1\" = nod-daemon ] && [ \"$2\" = --version ]; then echo 'mrcode nod 0.1.0'; exit 0; fi\necho 'mrcode 9.9.9'\n"
	fixture := t.TempDir()
	key, cert := filepath.Join(fixture, "key.pem"), filepath.Join(fixture, "release-cert.pem")
	haveKey := exec.Command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", key, "-out", cert, "-subj", "/CN=mrcode test", "-days", "1").Run() == nil
	system := fmt.Sprintf("mrcode_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	for _, c := range []struct {
		name, want              string
		signed, badSums, badZip bool
	}{
		{"tampered checksums with a pin", "checksums pin verification failed", false, true, false},
		{"tampered archive with a pin", "checksum verification failed", false, false, true},
		{"tampered checksums with a signature", "checksums signature verification failed", true, true, false},
		{"a signed release", "Installed Mr. Code", true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.signed && !haveKey {
				t.Skip("openssl is needed to make a test signing key")
			}
			served, bin, inst := t.TempDir(), t.TempDir(), t.TempDir()
			write := func(path, text string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(path, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(served, "mrcode"), program, 0o755)
			if out, err := exec.Command("tar", "-czf", filepath.Join(served, system), "-C", served, "mrcode").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			archive, err := os.ReadFile(filepath.Join(served, system))
			if err != nil {
				t.Fatal(err)
			}
			sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), system)
			write(filepath.Join(served, "checksums.txt"), sums, 0o644)
			if c.signed {
				certBytes, err := os.ReadFile(cert)
				if err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(served, "release-cert.pem"), string(certBytes), 0o644)
				if out, err := exec.Command("openssl", "dgst", "-sha256", "-sign", key, "-out", filepath.Join(served, "checksums.txt.sig"), filepath.Join(served, "checksums.txt")).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			} else {
				write(filepath.Join(served, "checksums.pin"), fmt.Sprintf("# pins\nv9.9.9 %x\n", sha256.Sum256([]byte(sums))), 0o644)
			}
			if c.badSums {
				write(filepath.Join(served, "checksums.txt"), fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("another release")), system), 0o644)
			}
			if c.badZip {
				write(filepath.Join(served, system), string(archive)+"tampered", 0o644)
			}
			write(filepath.Join(bin, "curl"), "#!/bin/sh\nfor a; do case \"$a\" in https://*) from=${a##*/};; esac; to=$a; done\nexec cp '"+served+"'/\"$from\" \"$to\"\n", 0o755)
			cmd := exec.Command("sh", installer)
			cmd.Env = append(cmd.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "MRCODE_INSTALL_DIR="+inst, "MRCODE_VERSION=", "MRCODE_REPOSITORY=", "MRCODE_UPDATE=")
			out, err := cmd.CombinedOutput()
			good := strings.HasPrefix(c.want, "Installed")
			if (err == nil) != good || !strings.Contains(string(out), c.want) {
				t.Errorf("%v, said:\n%s", err, out)
			}
			_, statErr := os.Stat(filepath.Join(inst, "mrcode"))
			if (statErr == nil) != good {
				t.Errorf("installed=%v after %q", statErr == nil, c.want)
			}
		})
	}
}

// The npm installer checks the release against the same trust anchor before
// unpacking.
func TestNpmInstallerRefusesTamperedReleases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the npm installer test uses the Unix archive")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	source, err := filepath.Abs("../../npm/bin/install.js")
	if err != nil {
		t.Fatal(err)
	}
	installer, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	program := "#!/bin/sh\nif [ \"$1\" = nod-daemon ] && [ \"$2\" = --version ]; then echo 'mrcode nod 0.1.0'; exit 0; fi\necho 'mrcode 9.9.9'\n"
	fixture := t.TempDir()
	key, cert := filepath.Join(fixture, "key.pem"), filepath.Join(fixture, "release-cert.pem")
	haveKey := exec.Command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", key, "-out", cert, "-subj", "/CN=mrcode test", "-days", "1").Run() == nil
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	name := fmt.Sprintf("mrcode_%s_%s.tar.gz", runtime.GOOS, arch)
	for _, c := range []struct {
		name, want              string
		signed, badSums, badZip bool
	}{
		{"tampered checksums with a pin", "Release checksums pin verification failed", false, true, false},
		{"tampered archive with a pin", "Release checksum verification failed", false, false, true},
		{"tampered checksums with a signature", "Release checksums signature verification failed", true, true, false},
		{"a signed release", "Installed mrcode", true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.signed && !haveKey {
				t.Skip("openssl is needed to make a test signing key")
			}
			served, pkg, bin := t.TempDir(), t.TempDir(), t.TempDir()
			write := func(path, text string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(pkg, "package.json"), `{"version":"9.9.9"}`, 0o644)
			write(filepath.Join(pkg, "bin", "install.js"), string(installer), 0o644)
			write(filepath.Join(bin, "preload.js"), `
const https = require("https"), fs = require("fs"), path = require("path");
const { EventEmitter } = require("events");
https.get = function (url, options, cb) {
  if (typeof options === "function") { cb = options; }
  const req = new EventEmitter();
  req.setTimeout = () => req;
  req.destroy = () => {};
  const file = path.join(process.env.MRCODE_TEST_SERVED, new URL(String(url)).pathname.split("/").pop());
  process.nextTick(() => {
    const res = new EventEmitter();
    res.headers = {};
    res.resume = () => {};
    res.statusCode = fs.existsSync(file) ? 200 : 404;
    cb(res);
    if (res.statusCode === 200) process.nextTick(() => { res.emit("data", fs.readFileSync(file)); res.emit("end"); });
  });
  return req;
};
`, 0o644)
			write(filepath.Join(served, "mrcode"), program, 0o755)
			if out, err := exec.Command("tar", "-czf", filepath.Join(served, name), "-C", served, "mrcode").CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			archive, err := os.ReadFile(filepath.Join(served, name))
			if err != nil {
				t.Fatal(err)
			}
			sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(archive), name)
			write(filepath.Join(served, "checksums.txt"), sums, 0o644)
			if c.signed {
				certBytes, err := os.ReadFile(cert)
				if err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(served, "release-cert.pem"), string(certBytes), 0o644)
				if out, err := exec.Command("openssl", "dgst", "-sha256", "-sign", key, "-out", filepath.Join(served, "checksums.txt.sig"), filepath.Join(served, "checksums.txt")).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			} else {
				write(filepath.Join(served, "checksums.pin"), fmt.Sprintf("# pins\nv9.9.9 %x\n", sha256.Sum256([]byte(sums))), 0o644)
			}
			if c.badSums {
				write(filepath.Join(served, "checksums.txt"), fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("another release")), name), 0o644)
			}
			if c.badZip {
				write(filepath.Join(served, name), string(archive)+"tampered", 0o644)
			}
			cmd := exec.Command(node, filepath.Join(pkg, "bin", "install.js"))
			cmd.Env = append(os.Environ(), "NODE_OPTIONS=--require="+filepath.Join(bin, "preload.js"), "MRCODE_TEST_SERVED="+served)
			out, err := cmd.CombinedOutput()
			good := strings.HasPrefix(c.want, "Installed")
			if (err == nil) != good || !strings.Contains(string(out), c.want) {
				t.Errorf("%v, said:\n%s", err, out)
			}
			_, statErr := os.Stat(filepath.Join(pkg, "bin", "mrcode"))
			if (statErr == nil) != good {
				t.Errorf("installed=%v after %q", statErr == nil, c.want)
			}
		})
	}
}

// The Windows installer checks the release against the trust anchor before it
// downloads the archive and unpacks it.
func TestWindowsInstallerChecksTrustBeforeUnpacking(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("../../scripts", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	ps := string(data)
	sig := strings.Index(ps, "Release checksums signature verification failed.")
	pin := strings.Index(ps, "Release checksums pin verification failed.")
	archive := strings.Index(ps, "Invoke-WebRequest $Asset.browser_download_url -OutFile $Archive")
	expand := strings.Index(ps, "Expand-Archive $Archive")
	if sig < 0 || pin < 0 || archive < 0 || expand < 0 || sig > archive || pin > archive || archive > expand {
		t.Fatalf("the Windows installer does not verify the checksums before unpacking")
	}
}

// Nothing is published until the same tests passed on every system, and only
// the publishing job holds what publishing needs.
func TestReleaseWaitsForEverySystem(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("../../.github/workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	ci, release := read("ci.yml"), read("release.yml")
	for _, want := range []string{"\n  workflow_call:\n", "os: [ubuntu-latest, macos-latest, windows-latest]", "go vet ./...", "--packages=./... -- -race -count=1 -timeout 50m || code=$?", "exit $code", "go build ./...", "mrcode verify", "mrcode.exe\" verify"} {
		if !strings.Contains(ci, want) {
			t.Errorf("the tests lack %q", want)
		}
	}
	before, publish, found := strings.Cut(release, "\n  release:\n")
	if !found || !strings.HasPrefix(publish, "    needs: [version, test]\n") || !strings.Contains(before, "\n  test:\n    uses: ./.github/workflows/ci.yml\n") {
		t.Error("the release does not wait for the tests")
	}
	for name, text := range map[string]string{"the tests": ci, "the release before its last job": before} {
		for _, never := range []string{"secrets", "contents: write", "continue-on-error", "always()"} {
			if strings.Contains(text, never) {
				t.Errorf("%s has %q", name, never)
			}
		}
	}
	if strings.Contains(publish, "always()") || strings.Contains(publish, "continue-on-error") {
		t.Error("the release can publish after a failed test")
	}
}
