package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/x/ansi"
	"github.com/odvcencio/gotreesitter/grammars"
)

// lookupRaw returns the raw JSON value for a key from a JSON object.
func lookupRaw(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	v, ok := m[key]
	return v, ok
}

func (p *Project) findFilesTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "find_files",
			Description: "Find files by name: *.go, src/**/*.ts, or part of a path. path: one folder.",
			Parameters:  map[string]any{"type": "object", "required": []string{"pattern"}, "additionalProperties": false, "properties": map[string]any{"pattern": strSchema(), "path": strSchema()}},
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Pattern, Path string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Pattern) == "" {
				return agent.ToolResult{}, errors.New("pattern is missing: the name to find, such as *.go")
			}
			pattern := strings.TrimSpace(a.Pattern)
			for _, seg := range strings.Split(pattern, "/") {
				if seg == ".." {
					return agent.ToolResult{Content: "blocked: pattern cannot traverse outside the project", IsError: true}, nil
				}
			}
			under := ""
			if a.Path != "" && a.Path != "." {
				target, err := p.resolve(a.Path, false)
				if errors.Is(err, fs.ErrNotExist) {
					return agent.ToolResult{Content: p.missingPath(a.Path)}, nil
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				under, _ = filepath.Rel(p.Root, target)
				under = filepath.ToSlash(under)
			}
			files, err := p.projectFiles(ctx, under)
			if errors.Is(err, ErrNoProject) {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
			if err != nil {
				return agent.ToolResult{}, err
			}
			var result []string
			matched := 0
			like := p.filesLike(pattern)
			if !strings.ContainsAny(pattern, "*?[{,") {
				// Plain words are any part of the path.
				whole, part := like, strings.ToLower(filepath.ToSlash(pattern))
				like = func(name string) bool { return whole(name) || strings.Contains(strings.ToLower(name), part) }
			}
			for _, rel := range files {
				if !like(rel) && (under == "" || !like(strings.TrimPrefix(rel, under+"/"))) {
					continue
				}
				matched++
				if len(result) < 500 {
					result = append(result, rel)
				}
			}
			if len(result) == 0 {
				return agent.ToolResult{Content: "No files matched: " + pattern + p.notListed()}, nil
			}
			out := strings.Join(result, "\n")
			if matched > len(result) {
				out += fmt.Sprintf("\n[%d files match; the first %d are shown. Narrow the pattern.]", matched, len(result))
			}
			return agent.ToolResult{Content: out}, nil
		},
	}
}

// filesLike reads a file filter the way models write one: *.ts anywhere,
// {ts,go}, a list with commas, ./src, a folder, a full path, or a plain name.
func (p *Project) filesLike(filter string) func(string) bool {
	var patterns []string
	for _, one := range expandBraces(filter) {
		one = strings.TrimSpace(filepath.ToSlash(one))
		if rest, inside := strings.CutPrefix(one, filepath.ToSlash(p.Root)+"/"); inside {
			one = rest
		}
		for strings.HasPrefix(one, "./") {
			one = one[2:]
		}
		if one != "" {
			patterns = append(patterns, one)
		}
	}
	return func(name string) bool {
		return slices.ContainsFunc(patterns, func(one string) bool {
			folder := strings.TrimSuffix(one, "/")
			return name == one || one == "." || strings.HasPrefix(name, folder+"/") || globPath(one, name) || globPath(folder+"/**", name) && folder != one ||
				!strings.Contains(one, "/") && globPath(one, path.Base(name))
		})
	}
}

// expandBraces turns src/*.{ts,go},*.md into its three patterns.
func expandBraces(text string) []string {
	depth, open := 0, -1
	for i, r := range text {
		switch {
		case r == '{':
			if depth++; depth == 1 && open < 0 {
				open = i
			}
		case r == '}' && depth > 0:
			depth--
		case r == ',' && depth == 0:
			return append(expandBraces(text[:i]), expandBraces(text[i+1:])...)
		}
	}
	if open < 0 || depth != 0 {
		return []string{text}
	}
	end, start, level := open, open+1, 0
	var parts []string
	for i := open; i < len(text); i++ {
		switch {
		case text[i] == '{':
			level++
		case text[i] == ',' && level == 1:
			parts, start = append(parts, text[start:i]), i+1
		case text[i] == '}':
			if level--; level == 0 {
				parts, end = append(parts, text[start:i]), i
				i = len(text)
			}
		}
	}
	var out []string
	for _, part := range parts {
		out = append(out, expandBraces(text[:open]+part+text[end+1:])...)
	}
	return out
}

func (p *Project) webSearchTool() agent.Tool {
	search := tool("web_search", "Search the web: pages that answer the question, with their addresses. Read one with web_fetch.", map[string]any{"query": strSchema()}, func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
		var a struct{ Query string }
		if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Query) == "" {
			return agent.ToolResult{}, errors.New("query is required")
		}
		if p.Search == nil || p.ApproveCommand == nil {
			return agent.ToolResult{Content: "Web search needs a connected model provider.", IsError: true}, nil
		}
		// Said before the owner is asked: a yes to this would do nothing.
		if p.SearchReady != nil {
			if err := p.SearchReady(); err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
		}
		ok, err := p.ApproveCommand(ctx, "search the web", "Search: "+strings.TrimSpace(a.Query))
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: "Owner declined the web search", IsError: true}, nil
		}
		found, err := p.Search(ctx, strings.TrimSpace(a.Query))
		if err != nil {
			return agent.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		return agent.ToolResult{Content: found}, nil
	}).(agent.ToolFunc)
	search.Off = func() bool { return p.SearchReady != nil && p.SearchReady() != nil }
	return search
}

// blockedAddress is one destination policy for every web caller: this
// computer, a private network, or the place a cloud machine hands out its keys.
var blockedAddress = func(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip == netip.MustParseAddr("fd00:ec2::254") || ip == netip.MustParseAddr("100.100.100.200")
}

const blockedAddressWords = "this address is this computer, on a private network, or hands out a cloud machine's keys; it is never read"

// webTransport never reaches an address blockedAddress refuses, whatever name
// leads there or whatever redirect asks for it.
var webTransport = func() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		if ip, err := netip.ParseAddr(host); err == nil && blockedAddress(ip) {
			return errors.New(blockedAddressWords)
		}
		return nil
	}}).DialContext
	return transport
}()

// blockedHost is blockedAddress for a name, by where it leads now.
func blockedHost(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	found, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	return slices.ContainsFunc(found, blockedAddress)
}

// libraryKind is one way a language keeps its libraries: the files that name a
// version, where the installed copy stands, and the page for one version.
// NAME in a pattern is the library; a pattern that gives an exact version is
// under exact, one that gives a range under asked.
type libraryKind struct {
	bare         []string // how a file names it with no version
	files        []string
	exact, asked []string
	pins         bool // a bare number asked for is that very version
	installed    func(p *Project, dir, name, version string) []string
	page         string
}

func under(home string, parts ...string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(append([]string{home}, parts...)...)
}

// placeOf is a folder the system names in its settings, or its usual place.
func placeOf(setting string, usual ...string) string {
	if set := os.Getenv(setting); set != "" {
		return set
	}
	home, _ := os.UserHomeDir()
	return under(home, usual...)
}

// goSetting is a setting of Go, from the environment or as "go env -w" keeps it.
func goSetting(name string) string {
	if set := os.Getenv(name); set != "" {
		return set
	}
	home, _ := os.UserConfigDir()
	data, _ := os.ReadFile(cmp.Or(os.Getenv("GOENV"), under(home, "go", "env")))
	for line := range strings.Lines(string(data)) {
		if set, ok := strings.CutPrefix(strings.TrimSpace(line), name+"="); ok {
			return set
		}
	}
	return ""
}

func goCopies(p *Project, dir, name, version string) []string {
	places := []string{filepath.Join(p.Root, dir, "vendor", name)}
	if version == "" {
		return places
	}
	caches := []string{goSetting("GOMODCACHE")}
	if caches[0] == "" {
		caches = nil
		for _, path := range filepath.SplitList(cmp.Or(goSetting("GOPATH"), placeOf("", "go"))) {
			caches = append(caches, filepath.Join(path, "pkg", "mod"))
		}
	}
	// The cache writes a capital letter as ! and the small one.
	name = regexp.MustCompile(`[A-Z]`).ReplaceAllStringFunc(name, func(letter string) string { return "!" + strings.ToLower(letter) })
	for _, cache := range caches {
		places = append(places, filepath.Join(cache, name+"@"+version))
	}
	return places
}

// upwards is a folder beside dir or beside any folder above it.
func upwards(p *Project, dir string, parts ...string) (places []string) {
	for ; ; dir = path.Dir(dir) {
		places = append(places, filepath.Join(append([]string{p.Root, dir}, parts...)...))
		if dir == "." || dir == "/" {
			return places
		}
	}
}

func pythonCopies(p *Project, dir, name, _ string) (places []string) {
	name = pythonName(name)
	for _, env := range append(slices.Concat(upwards(p, dir, ".venv"), upwards(p, dir, "venv"), upwards(p, dir, "env")), os.Getenv("VIRTUAL_ENV")) {
		if env == "" {
			continue
		}
		for _, info := range globbed(env, "lib/python*/site-packages/*.dist-info", "Lib/site-packages/*.dist-info") {
			if own, _, _ := strings.Cut(filepath.Base(info), "-"); pythonName(own) == name {
				places = append(places, info)
			}
		}
	}
	return places
}

func pythonName(name string) string {
	return strings.ToLower(regexp.MustCompile(`[-_.]+`).ReplaceAllString(name, "_"))
}

// globbed are the places in a folder that fit a pattern; the folder's own
// name is no pattern.
func globbed(folder string, patterns ...string) (places []string) {
	for _, pattern := range patterns {
		found, _ := fs.Glob(os.DirFS(folder), pattern)
		for _, name := range found {
			places = append(places, filepath.Join(folder, filepath.FromSlash(name)))
		}
	}
	return places
}

var libraryKinds = []libraryKind{
	{files: []string{"go.mod"}, exact: []string{`(?m)^\s*(?:require\s+)?NAME\s+(v[^\s/]\S*)`}, installed: goCopies, page: "https://pkg.go.dev/NAME@VERSION"},
	{pins: true, files: []string{"package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock"},
		exact: []string{`"node_modules/NAME":\s*\{\s*"version":\s*"([^"]+)"`, `(?m)^\s+['"]?NAME['"]?:\n\s+specifier:[^\n]*\n\s+version:\s*['"]?([^('"\s]+)`, `(?m)^"?NAME@[^\n]*:\n\s+version:?\s+"?([^"\s]+)`, `(?m)^\s+['"]?/?NAME@(\d[^:('"\s]*)`, `"NAME":\s*\["NAME@([^"]+)"`},
		asked: []string{`"NAME":\s*"([~^<>=*]{0,2}\s*v?[\dx*][^"]*|latest|next|(?:workspace|npm|file|link|portal|github|git[+\w]*|https?):[^"]*)"`},
		installed: func(p *Project, dir, name, _ string) []string {
			typed := "@types/" + strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "__")
			return append(upwards(p, dir, "node_modules", name), upwards(p, dir, "node_modules", typed)...)
		}, page: "https://www.npmjs.com/package/NAME/v/VERSION"},
	{files: []string{"uv.lock", "poetry.lock", "pdm.lock", "Pipfile.lock", "requirements.txt", "requirements-dev.txt", "constraints.txt", "pyproject.toml", "Pipfile", "setup.py", "setup.cfg"},
		bare:      []string{`(?im)^\s*(NAME)(?:\[[^\]\n]*\])?\s*(?:[;#@][^\n]*)?$`, `(?i)["'](NAME)(?:\[[^\]\n]*\])?["']\s*[,\]]`},
		exact:     []string{`(?i)name = "NAME"\nversion = "([^"]+)"`, `(?i)"NAME":\s*\{[^{}]*"version":\s*"==([^"]+)"`, `(?im)^\s*["']?NAME(?:\[[^\]]*\])?\s*==\s*([^\s;"',#]+)`},
		asked:     []string{`(?im)^(?:[^\n#]*?[^\w.\-\n#])?NAME(?:\[[^\]]*\])?\s*((?:[<>~!]=?|=)[^\n;"'#]+)`, `(?im)^\s*NAME\s*=\s*"([^"]+)"`},
		installed: pythonCopies, page: "https://pypi.org/project/NAME/VERSION/"},
	{files: []string{"Cargo.lock", "Cargo.toml"}, bare: []string{`(?m)^(NAME)(?:\.workspace)?\s*=`}, exact: []string{`name = "NAME"\nversion = "([^"]+)"`}, asked: []string{`(?m)^NAME\s*=\s*(?:\{[^}\n]*version\s*=\s*)?"([^"]+)"`},
		installed: func(p *Project, dir, name, version string) []string {
			return append(upwards(p, dir, "vendor", name), globbed(placeOf("CARGO_HOME", ".cargo"), "registry/src/*/"+name+"-"+version)...)
		}, page: "https://docs.rs/NAME/VERSION"},
	{pins: true, files: []string{"Gemfile.lock", "Gemfile"}, bare: []string{`(?m)^\s*gem ["'](NAME)["']`}, exact: []string{`(?m)^    NAME \(([^)]+)\)$`}, asked: []string{`(?m)^\s*gem ["']NAME["'],\s*["']([^"']+)["']`},
		installed: func(p *Project, dir, name, version string) []string {
			return append(globbed(filepath.Join(p.Root, dir), "vendor/bundle/ruby/*/gems/"+name+"-"+version), globbed(placeOf("GEM_HOME", ".gem"), "gems/"+name+"-"+version, "ruby/*/gems/"+name+"-"+version)...)
		}, page: "https://rubygems.org/gems/NAME/versions/VERSION"},
	{pins: true, files: []string{"composer.lock", "composer.json"}, exact: []string{`"name":\s*"NAME",\s*"version":\s*"([^"]+)"`}, asked: []string{`"NAME":\s*"([^"]+)"`},
		installed: func(p *Project, dir, name, _ string) []string { return upwards(p, dir, "vendor", name) }, page: "https://packagist.org/packages/NAME#VERSION"},
	{pins: true, files: []string{"pubspec.lock", "pubspec.yaml"}, bare: []string{`(?m)^  (NAME):`}, exact: []string{`(?m)^  NAME:\n(?:    [^\n]*\n)*?    version: "([^"]+)"`}, asked: []string{`(?m)^  NAME:\s*([\^<>\d][^\n]*)`},
		installed: func(_ *Project, _, name, version string) []string {
			return []string{under(placeOf("PUB_CACHE", ".pub-cache"), "hosted", "pub.dev", name+"-"+version)}
		}, page: "https://pub.dev/packages/NAME/versions/VERSION"},
	{files: []string{"mix.lock"}, exact: []string{`"NAME":\s*\{:hex,\s*:\w+,\s*"([^"]+)"`},
		installed: func(p *Project, dir, name, _ string) []string { return upwards(p, dir, "deps", name) }, page: "https://hexdocs.pm/NAME/VERSION"},
	{files: []string{"Package.resolved"}, exact: []string{`(?is)"(?:identity|package)"\s*:\s*"NAME".{0,400}?"version"\s*:\s*"([^"]+)"`},
		installed: func(p *Project, dir, name, _ string) []string {
			return upwards(p, dir, ".build", "checkouts", name)
		}},
	{files: []string{"*.csproj", "*.fsproj", "Directory.Packages.props"}, bare: []string{`(?i)<PackageReference\s[^>]*Include="(NAME)"`}, exact: []string{`(?i)Include="NAME"\s+Version="([^"]+)"`},
		installed: func(_ *Project, _, name, version string) []string {
			return []string{under(placeOf("NUGET_PACKAGES", ".nuget", "packages"), strings.ToLower(name), strings.ToLower(version))}
		}, page: "https://www.nuget.org/packages/NAME/VERSION"},
	{files: []string{"build.gradle", "build.gradle.kts", "pom.xml", "gradle.lockfile"}, bare: []string{`["'][\w.\-]+:(NAME)["']`, `<artifactId>(NAME)</artifactId>`}, exact: []string{`(?m)["']?(?:^|["'])(?:[\w.\-]+:)?NAME:([0-9][\w.\-]*)`, `<artifactId>NAME</artifactId>\s*<version>([^<$]+)</version>`}, page: "https://central.sonatype.com/search?q=NAME"},
}

// libraryTool answers how a library behaves in the version this project has.
func (p *Project) libraryTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "library_docs",
			Description: "What a library says of itself, in the version this project has.\n- name: as the project's own files write it.\n- about: what to find; empty shows its overview.",
			Parameters:  map[string]any{"type": "object", "required": []string{"name"}, "additionalProperties": false, "properties": map[string]any{"name": strSchema(), "about": strSchema()}},
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Name, About string }
			if err := json.Unmarshal(raw, &a); err != nil || strings.TrimSpace(a.Name) == "" {
				return agent.ToolResult{}, errors.New("name is missing: the library, as the project's own files write it")
			}
			return p.library(ctx, strings.TrimSpace(a.Name), strings.TrimSpace(a.About))
		},
	}
}

// foundLibrary is one version of a library a project names.
type foundLibrary struct {
	kind                     libraryKind
	name, version, file, dir string
	asked, askedIn           string
	bare                     string   // the file that names it, when none says a version
	split                    bool     // its files disagree
	several                  []string // versions a lock file holds, when which one is used is not known
	instead                  string   // what the project puts in its place
	copy                     string   // its installed copy
}

func (p *Project) library(ctx context.Context, name, about string) (agent.ToolResult, error) {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, `\`) {
		return agent.ToolResult{Content: name + " is no library's name. Give it as the project's own files write it.", IsError: true}, nil
	}
	files, err := p.projectFiles(ctx, "")
	if errors.Is(err, ErrNoProject) {
		return agent.ToolResult{Content: err.Error(), IsError: true}, nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	found, looked := p.findLibrary(ctx, files, name)
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	if len(found) == 0 {
		if len(looked) == 0 {
			return agent.ToolResult{Content: "No file here says which libraries the project has, so the version of " + name + " is not known."}, nil
		}
		return agent.ToolResult{Content: name + " is not named in " + fewOf(looked) + ". It can be written another way there, or come in through another library. web_search finds its documentation; say which version you read."}, nil
	}
	var out []string
	for i, lib := range found {
		if i > 2 {
			var rest []string
			for _, lib := range found[i:] {
				rest = append(rest, cmp.Or(lib.version, strings.Join(lib.several, " or "), strings.TrimSuffix("asked for as "+lib.asked, "asked for as "), "no version said")+" in "+lib.dir)
			}
			out = append(out, "Other folders have it too: "+strings.Join(rest[:min(len(rest), 20)], ", ")+".")
			break
		}
		said, err := p.librarySays(ctx, lib, about)
		if err != nil {
			return agent.ToolResult{}, err
		}
		out = append(out, said)
	}
	return agent.ToolResult{Content: strings.Join(out, "\n\n")}, nil
}

var (
	goLeftOut  = regexp.MustCompile(`(?ms)^(?:exclude|retract|replace)\s*\(.*?^\)|^(?:exclude|retract|replace)\s[^\n]*`)
	goReplaces = `(?m)^\s*(?:replace\s+)?NAME(?:\s+v\S+)?\s+=>\s+(\S+(?:[ \t]+v\S+)?)`
	goLanguage = regexp.MustCompile(`(?m)^go (\S+)`)
	pinned     = regexp.MustCompile(`^(?:==?=?\s*)?v?(\d+(?:\.\d+)+[\w.+\-]*)$`)
	numbers    = regexp.MustCompile(`^[\^~\s=v]*(\d+)(?:\.(\d+))?(?:\.(\d*)[\w.+\-*]*)?$`)
)

// fits reports a version a range such as ^7.5.0, 2 or >=3.0,<4 can mean: the
// same first number, and the second too while the first is 0 or after ~7.5.0;
// ^ and ~ mean nothing older. A range said in another way is not judged.
func fits(asked, version string) (yes, judged bool) {
	a, v := numbers.FindStringSubmatch(asked), numbers.FindStringSubmatch(version)
	if a == nil {
		return between(asked, version)
	}
	if v == nil {
		return false, false
	}
	near := strings.HasPrefix(asked, "~") && a[3] != ""
	if a[1] != v[1] || (a[1] == "0" || near) && a[2] != "" && a[2] != v[2] {
		return false, true
	}
	if strings.HasPrefix(asked, "^") || strings.HasPrefix(asked, "~") {
		for i := 2; i <= 3; i++ {
			least, _ := strconv.Atoi(a[i])
			if has, _ := strconv.Atoi(v[i]); has != least {
				return has > least, true
			}
		}
	}
	return true, true
}

var (
	bounds    = regexp.MustCompile(`^(?:\s*,?\s*(?:[<>!]=?|==|~=|~>)\s*v?\d+(?:\.\d+)*)+\s*$`)
	bound     = regexp.MustCompile(`([<>!=~]+)\s*v?([\d.]+)`)
	digitsDot = regexp.MustCompile(`^v?(\d+(?:\.\d+)*)`)
)

// between reports a version every bound of a range allows.
func between(asked, version string) (yes, judged bool) {
	has := digitsDot.FindStringSubmatch(version)
	if has == nil || !bounds.MatchString(asked) {
		return false, false
	}
	order := func(a, b []string) int {
		for i := range max(len(a), len(b)) {
			var x, y int
			if i < len(a) {
				x, _ = strconv.Atoi(a[i])
			}
			if i < len(b) {
				y, _ = strconv.Atoi(b[i])
			}
			if x != y {
				return cmp.Compare(x, y)
			}
		}
		return 0
	}
	own := strings.Split(has[1], ".")
	for _, m := range bound.FindAllStringSubmatch(asked, -1) {
		than := strings.Split(m[2], ".")
		at, ok := order(own, than), false
		switch m[1] {
		case ">=":
			ok = at >= 0
		case "<=":
			ok = at <= 0
		case ">":
			ok = at > 0
		case "<":
			ok = at < 0
		case "!=":
			ok = at != 0
		case "==":
			ok = at == 0
		case "~=", "~>":
			ok = at >= 0 && order(own[:min(len(own), len(than)-1)], than[:len(than)-1]) == 0
		default:
			return false, false
		}
		if !ok {
			return false, true
		}
	}
	return true, true
}

// findLibrary reads the project's own files for a library: the exact version
// first, then the range it asks for.
func (p *Project) findLibrary(ctx context.Context, files []string, name string) (found []foundLibrary, looked []string) {
	type key struct {
		kind int
		dir  string
	}
	by := map[key]*foundLibrary{}
	var order []key
	for i, kind := range libraryKinds {
		for _, pattern := range kind.files {
			for _, file := range files {
				if ok, _ := path.Match(pattern, path.Base(file)); !ok || ctx.Err() != nil || p.Private(file) || p.linksToPrivate(file) {
					continue
				}
				full, err := p.resolve(file, false)
				if err != nil {
					continue
				}
				data, err := os.ReadFile(full)
				if err != nil {
					continue
				}
				looked = append(looked, file)
				text := strings.ReplaceAll(string(data), "\r\n", "\n")
				own := name
				// all is every value the first pattern that fits finds.
				all := func(text string, patterns ...string) (values []string) {
					word := regexp.QuoteMeta(own)
					if slices.Contains(kind.files, "uv.lock") {
						word = regexp.MustCompile(`[-_.]+`).ReplaceAllString(own, "[-_.]+")
					}
					for _, pattern := range patterns {
						re, err := regexp.Compile(strings.ReplaceAll(pattern, "NAME", word))
						if err != nil {
							return nil
						}
						for _, m := range re.FindAllStringSubmatch(text, -1) {
							if value := strings.TrimSpace(m[1]); !slices.Contains(values, value) {
								values = append(values, value)
							}
						}
						if values != nil {
							return values
						}
					}
					return nil
				}
				exact, instead := []string(nil), []string(nil)
				if path.Base(file) == "go.mod" {
					required := goLeftOut.ReplaceAllString(text, "")
					// A package inside a module is asked for by its own path.
					for up := name; ; up = path.Dir(up) {
						own = up
						if exact, instead = all(required, kind.exact...), all(text, goReplaces); exact != nil || !strings.Contains(up, "/") {
							break
						}
					}
					if exact == nil {
						own, instead = name, nil
						if m := goLanguage.FindStringSubmatch(text); m != nil && goSource(name) != "" {
							exact = m[1:] // the language's own packages come with it
						}
					}
				} else {
					exact = all(text, kind.exact...)
				}
				asked := all(text, kind.asked...)
				bare := exact == nil && asked == nil
				if bare && all(text, kind.bare...) == nil {
					continue
				}
				at := key{i, path.Dir(file)}
				lib := by[at]
				if lib == nil {
					lib = &foundLibrary{kind: kind, name: own, dir: at.dir}
					by[at] = lib
					order = append(order, at)
				}
				if exact != nil && lib.file == "" {
					lib.file, lib.several = file, exact
				} else if exact != nil && !strings.Contains(strings.ToLower(lib.file), "lock") && !slices.Equal(lib.several, exact) {
					// Files a person writes say different things; a lock file would decide.
					lib.file, lib.split = lib.file+" and "+file, true
					for _, version := range exact {
						if !slices.Contains(lib.several, version) {
							lib.several = append(lib.several, version)
						}
					}
				}
				if bare && lib.bare == "" {
					lib.bare = file
				}
				if asked != nil && lib.asked == "" {
					lib.asked, lib.askedIn = asked[0], file
				}
				if instead != nil {
					lib.instead = instead[0]
				}
			}
		}
	}
	slices.SortStableFunc(order, func(a, b key) int {
		deep := func(dir string) int {
			return strings.Count(strings.TrimPrefix(dir, "."), "/") + min(len(strings.TrimPrefix(dir, ".")), 1)
		}
		return cmp.Compare(deep(a.dir), deep(b.dir))
	})
	for _, at := range order {
		lib := *by[at]
		// A part of a workspace leaves the version to a folder above.
		for up := at.dir; lib.bare != "" && lib.asked == "" && lib.file == "" && up != "." && up != "/"; {
			up = path.Dir(up)
			if above := by[key{at.kind, up}]; above != nil {
				lib.asked, lib.askedIn = above.asked, above.askedIn
			}
		}
		pin := ""
		if m := pinned.FindStringSubmatch(lib.asked); m != nil && (lib.kind.pins || strings.HasPrefix(lib.asked, "==")) {
			pin = m[1]
		}
		// can leaves the versions this folder can mean.
		can := func(versions []string) []string {
			return slices.DeleteFunc(slices.Clone(versions), func(version string) bool {
				yes, _ := fits(lib.asked, version)
				return pin != "" && version != pin || pin == "" && !yes
			})
		}
		// A workspace keeps one lock file, in a folder above. It speaks for this
		// folder only with a version that fits.
		for up := at.dir; lib.file == "" && up != "." && up != "/"; {
			up = path.Dir(up)
			if above := by[key{at.kind, up}]; above != nil && len(can(above.several)) == 1 {
				lib.file, lib.several = above.file, can(above.several)
			}
		}
		if len(lib.several) > 1 && !lib.split && len(can(lib.several)) == 1 {
			lib.several = can(lib.several)
		}
		if lib.file == "" && pin != "" {
			lib.several, lib.file, lib.asked = []string{pin}, lib.askedIn, ""
		}
		// One version that does not fit what is asked: the lock file is behind.
		odd := false
		if len(lib.several) == 1 && lib.asked != "" {
			yes, judged := fits(lib.asked, lib.several[0])
			odd = judged && !yes || pin != "" && lib.several[0] != pin
		}
		if len(lib.several) == 1 && !odd {
			lib.version, lib.several = lib.several[0], nil
		}
		if folder, version, _ := strings.Cut(lib.instead, " "); lib.instead != "" && strings.TrimSpace(version) != "" {
			lib.name, lib.version = folder, strings.TrimSpace(version)
		} else if lib.instead != "" {
			lib.version, lib.copy = "", folder
			if !filepath.IsAbs(folder) {
				lib.copy = filepath.Join(p.Root, at.dir, folder)
			}
		}
		if lib.kind.installed != nil && lib.copy == "" {
			for _, place := range lib.kind.installed(p, at.dir, lib.name, lib.version) {
				if place != "" && isDir(place) && !p.hides(place) {
					lib.copy = place
					break
				}
			}
		}
		if path.Base(lib.file) == "go.mod" && lib.copy == "" {
			lib.copy = goSource(lib.name)
		}
		if !slices.ContainsFunc(found, func(other foundLibrary) bool {
			return other.name == lib.name && other.version == lib.version && other.copy == lib.copy && (lib.version != "" || other.asked == lib.asked)
		}) {
			found = append(found, lib)
		}
	}
	return found, looked
}

// hides reports a place in the project the owner keeps private.
func (p *Project) hides(place string) bool {
	for _, at := range []string{place, realPath(place)} {
		for _, root := range []string{p.Root, realPath(p.Root)} {
			if rel, err := filepath.Rel(root, at); err == nil && rel != "." && within(root, at) && (p.Private(filepath.ToSlash(rel)) || p.Private(filepath.ToSlash(rel)+"/x")) {
				return true
			}
		}
	}
	return false
}

// goSource is where a package of the language itself stands, "" for others.
func goSource(name string) string {
	if goRoot() == "" {
		return ""
	}
	if place := filepath.Join(goRoot(), "src", filepath.FromSlash(name)); isDir(place) {
		return place
	}
	return ""
}

// goRoot is where Go itself is installed, "" when it is not.
var goRoot = sync.OnceValue(func() string {
	if set := os.Getenv("GOROOT"); set != "" {
		return set
	}
	program, err := exec.LookPath("go")
	if err != nil {
		return ""
	}
	return filepath.Dir(filepath.Dir(realPath(program)))
})

// errPrivatePlace is a copy that stands where keys and logins are kept.
var errPrivatePlace = errors.New("private place")

// mayRead asks the owner before a library outside the project is read.
func (p *Project) mayRead(ctx context.Context, place string) error {
	if within(p.Root, place) || p.Added(place) {
		return nil
	}
	if secretPlace(place) {
		return errPrivatePlace
	}
	if p.ApproveCommand == nil {
		return errors.New("reading another folder needs the owner's approval")
	}
	if ok, err := p.ApproveCommand(ctx, ReadFolderAction, "Folder: "+place); err != nil {
		return err
	} else if !ok {
		return errOwnerDeclined
	}
	return nil
}

// librarySays is what the installed copy says about a thing, with its version.
func (p *Project) librarySays(ctx context.Context, lib foundLibrary, about string) (string, error) {
	// A Python library stands beside its description: one folder holds both.
	place, only, closed := lib.copy, []string{"."}, ""
	if strings.HasSuffix(place, ".dist-info") {
		place, only = filepath.Dir(place), nil
	}
	if place != "" {
		place = realPath(place)
		err := p.mayRead(ctx, place)
		if p.hides(place) {
			err = errPrivatePlace
		}
		switch {
		case errors.Is(err, errOwnerDeclined):
			lib.copy, closed = "", "The owner said no to reading its copy."
		case errors.Is(err, errPrivatePlace):
			lib.copy, closed = "", "Its copy is private, so it is not read."
		case err != nil:
			return "", err
		}
	}
	version, installed := lib.version, ""
	if lib.copy != "" {
		installed = installedVersion(lib.copy)
	}
	// Type declarations have versions of their own.
	types := strings.Contains(filepath.ToSlash(lib.copy), "/node_modules/@types/")
	if installed != "" && !types {
		version = installed // what is installed is what runs, whatever a file asks for
	}
	head := lib.name + " " + version
	switch {
	case lib.instead != "" && lib.version == "":
		head = strings.TrimSpace(head) + ": the project uses " + lib.instead + " in its place, says " + lib.file
	case version == "" && len(lib.several) > 0:
		says, which := " holds ", ". Which one this code uses is not known."
		if lib.split {
			says = " say "
		} else if len(lib.several) == 1 {
			which = ", which does not fit. The version this code uses is not known."
		}
		more := strings.Count(lib.file, " and ") - 1
		head = lib.name + ": " + strings.Replace(lib.file, " and ", ", ", max(0, more)) + says + strings.Join(lib.several, " and ") + which
	case version == "" && lib.asked == "" && lib.bare != "":
		head = lib.name + ": " + lib.bare + " names it and says no version."
	case version == "" && lib.asked == "":
		head = lib.name + ": its version is not known."
	case version == "":
		head = lib.name + ": asked for as " + lib.asked + " in " + lib.askedIn + ". No file read here says which version that is."
	case installed != "" && !types && version != lib.version:
		head += ", installed"
		if lib.version != "" {
			head += "; " + lib.file + " says " + lib.version
		}
	default:
		head += ", from " + lib.file
	}
	if lib.asked != "" && (version != "" || len(lib.several) > 0) {
		head += " (asked for as " + lib.asked + " in " + lib.askedIn + ")"
	}
	if types {
		head += "\nOnly its type declarations are installed, version " + installed + "."
	}
	page := ""
	if lib.kind.page != "" && version != "" {
		page = "\nIts page for this version: " + strings.NewReplacer("NAME", lib.name, "VERSION", version).Replace(lib.kind.page)
		if goSource(lib.name) != "" && path.Base(lib.file) == "go.mod" {
			page = "\nIts page for this version: https://pkg.go.dev/" + lib.name + "@go" + version
		}
	}
	if lib.copy == "" {
		return head + "\n" + cmp.Or(closed, "No installed copy was found here.") + page, nil
	}
	if only == nil {
		only = pythonParts(lib.copy)
	}
	said, err := p.readLibrary(ctx, place, only, about)
	if err != nil {
		return "", err
	}
	if said == "" && about != "" {
		said = fmt.Sprintf("\nNothing in its copy is close to %q. Its code is in %s.", about, place)
	}
	return head + said + page, nil
}

var writtenVersion = regexp.MustCompile(`"version"\s*:\s*"([^"]+)"`)

func installedVersion(place string) string {
	if name, ok := strings.CutSuffix(filepath.Base(place), ".dist-info"); ok {
		_, version, _ := strings.Cut(name, "-")
		return version
	}
	if goRoot() != "" && within(realPath(filepath.Join(goRoot(), "src")), realPath(place)) {
		data, _ := os.ReadFile(filepath.Join(goRoot(), "VERSION"))
		line, _, _ := strings.Cut(string(data), "\n")
		return strings.TrimPrefix(strings.TrimSpace(line), "go")
	}
	if data, err := os.ReadFile(filepath.Join(place, "package.json")); err == nil {
		if m := writtenVersion.FindSubmatch(data); m != nil {
			return string(m[1])
		}
	}
	return ""
}

// pythonParts are what a Python library put in place, beside its description.
func pythonParts(info string) []string {
	parts := []string{filepath.Base(info) + "/METADATA"}
	data, _ := os.ReadFile(filepath.Join(info, "RECORD"))
	for line := range strings.SplitSeq(string(data), "\n") {
		name, _, _ := strings.Cut(line, ",")
		top, _, folder := strings.Cut(name, "/")
		if !folder && !strings.HasSuffix(top, ".py") || top == ".." || strings.HasSuffix(top, ".dist-info") || strings.HasPrefix(top, "__") {
			continue
		}
		if !slices.Contains(parts, top) {
			parts = append(parts, top)
		}
	}
	return parts
}

// libraryAt keeps what was read of a library, so the next question about it
// begins from there.
func (p *Project) libraryAt(place string) *Project {
	p.outlines.mu.Lock()
	defer p.outlines.mu.Unlock()
	if other := p.outlines.libraries[place]; other != nil {
		return other
	}
	other, err := NewProject(place, nil)
	if err != nil {
		return nil
	}
	if p.outlines.libraries == nil || len(p.outlines.libraries) > 8 {
		p.outlines.libraries = map[string]*Project{}
	}
	p.outlines.libraries[place] = other
	return other
}

// largestLibrary is how many files of one library are read.
const largestLibrary = 3000

// readLibrary finds what a library's own files say about a thing: the parts
// of place that are its own. What the owner hides in the project stays hidden.
func (p *Project) readLibrary(ctx context.Context, place string, parts []string, about string) (string, error) {
	root, err := os.OpenRoot(place)
	if err != nil {
		return "\nIts copy could not be read: " + err.Error(), nil
	}
	defer root.Close()
	var written, code []string
	cut := false
	other := p.libraryAt(place)
	if other == nil {
		return "\nIts copy could not be read.", nil
	}
	ours := within(realPath(p.Root), place) || within(p.Root, place)
	private := secretsUnder(place)
	collect := func(name string, entry fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return fs.SkipDir
		}
		if name != "." && (isSecret(name) || private(name) || other.linksToPrivate(name) || ours && p.hides(filepath.Join(place, name))) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "node_modules", ".git", "test", "tests", "testdata", "__pycache__", "__tests__":
				return fs.SkipDir
			}
			return nil
		}
		if len(written)+len(code) >= largestLibrary {
			cut = true
			return fs.SkipAll
		}
		switch base := strings.ToLower(path.Base(name)); {
		case strings.HasPrefix(base, "license"), strings.HasPrefix(base, "changelog"), strings.Contains(base, "notice"), strings.Contains(base, ".min."), strings.HasSuffix(base, "_test.go"),
			strings.Contains(base, "agent") && writtenDoc(name), strings.HasPrefix(base, "claude"), base == "skill.md": // orders for other agents
		case writtenDoc(name) || base == "metadata":
			written = append(written, name)
		case grammars.DetectLanguage(base) != nil && !strings.HasSuffix(base, ".json") && !strings.HasSuffix(base, ".map"):
			code = append(code, name)
		}
		return nil
	}
	for _, part := range parts {
		_ = fs.WalkDir(root.FS(), part, collect)
	}
	full := func(name string) string {
		if within(p.Root, place) {
			if rel, err := filepath.Rel(p.Root, filepath.Join(place, name)); err == nil {
				return filepath.ToSlash(rel)
			}
		}
		return filepath.Join(place, filepath.FromSlash(name))
	}
	passage := func(name string, from, to int) string {
		data, err := root.ReadFile(name)
		if err != nil {
			return ""
		}
		lines := strings.Split(string(data), "\n")
		if path.Base(name) == "METADATA" {
			// Its first lines are for installers; the words for people follow.
			if begins := slices.Index(lines, ""); from <= begins {
				from, to = begins+2, max(to, begins+30)
			}
		}
		text := strings.TrimSpace(strings.Join(lines[min(from-1, len(lines)):min(to, len(lines))], "\n"))
		if text == "" {
			return ""
		}
		if len(text) > 3<<10 {
			text = strings.ToValidUTF8(text[:3<<10], "") + " …"
		}
		return fmt.Sprintf("\n\n%s, lines %d to %d:\n%s", full(name), from, min(to, len(lines)), text)
	}
	said := ""
	if about == "" {
		slices.SortStableFunc(written, func(a, b string) int { return cmp.Compare(readmeFirst(a), readmeFirst(b)) })
		if len(written) > 0 {
			said = passage(written[0], 1, 80)
		}
		if len(code) > 0 {
			said += "\n\nIts code is in " + full(parts[len(parts)-1]) + fmt.Sprintf(" (%d files)", len(code))
		}
		return said, ctx.Err()
	}
	read := map[string]*outline{}
	var mu sync.Mutex
	_, _ = other.eachFile(ctx, root, code, runtime.GOMAXPROCS(0), nil, func(name string, data []byte, stamp fileStamp) {
		if len(data) > largestTree || len(data) > 300*(1+bytes.Count(data, []byte("\n"))) {
			return // squeezed for a browser: nobody reads it
		}
		made := other.outline(ctx, name, data, stamp)
		mu.Lock()
		defer mu.Unlock()
		read[name] = made
	})
	var lines []string
	for _, name := range sortedNames(read) {
		for _, d := range read[name].Declares {
			if slices.Contains(strings.FieldsFunc(about, func(r rune) bool { return r == '.' || r == ' ' || r == '(' || r == ')' }), d.Name) && len(lines) < 12 {
				lines = append(lines, fmt.Sprintf("%s:%d:%s", full(name), d.Line, d.Text))
			}
		}
	}
	if len(lines) > 0 {
		said += "\n\nDeclared with that name:\n- " + strings.Join(lines, "\n- ")
	}
	found, _ := other.nearest(ctx, root, append(sortedNames(read), written...), about, 4, true)
	for _, at := range found {
		said += passage(at.name, at.from, at.to)
	}
	if cut {
		said += fmt.Sprintf("\n[Only its first %d files were read.]", largestLibrary)
	}
	return said, ctx.Err()
}

func readmeFirst(name string) int {
	if strings.HasPrefix(strings.ToLower(path.Base(name)), "readme") || path.Base(name) == "METADATA" {
		return strings.Count(name, "/")
	}
	return 100 + strings.Count(name, "/")
}

func (p *Project) webFetchTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "web_fetch",
			Description: "Read a web page as text. A move to another site comes back as its address.",
			Parameters:  obj(map[string]any{"url": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ URL string }
			if err := json.Unmarshal(args, &a); err != nil || a.URL == "" {
				return agent.ToolResult{}, errors.New("url is required")
			}
			if p.ApproveCommand == nil {
				return agent.ToolResult{}, errors.New("web requests require owner approval")
			}
			a.URL = strings.TrimSpace(a.URL)
			if !strings.Contains(a.URL, "://") {
				a.URL = "https://" + a.URL
			}
			target, err := url.Parse(a.URL)
			if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Hostname() == "" || target.User != nil {
				return agent.ToolResult{}, errors.New("provide an HTTP or HTTPS URL without credentials")
			}
			// Redirects within the approved site are followed; a move to
			// another site needs its own approval.
			client := &http.Client{
				Transport: webTransport,
				Timeout:   time.Duration(Limits.WebSeconds) * time.Second,
				CheckRedirect: func(next *http.Request, via []*http.Request) error {
					if len(via) >= 5 || !sameSite(target, next.URL) || next.URL.Scheme != "https" && next.URL.Scheme != "http" {
						return http.ErrUseLastResponse
					}
					return nil
				},
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
			if err != nil {
				return agent.ToolResult{}, err
			}
			allowed, err := p.ApproveCommand(ctx, "fetch web page", target.Redacted())
			if err != nil {
				return agent.ToolResult{}, err
			}
			if !allowed {
				return agent.ToolResult{Content: "Owner declined the web request", IsError: true}, nil
			}
			resp, err := client.Do(req)
			if err != nil {
				return agent.ToolResult{}, fmt.Errorf("fetch failed: %w", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				if moved, err := resp.Location(); err == nil && sameSite(target, moved) {
					return agent.ToolResult{Content: "The page sends on again and again inside its own site, last to " + moved.Redacted() + ". It was not read.", IsError: true}, nil
				} else if err == nil {
					return agent.ToolResult{Content: "The page moved to another site: " + moved.Redacted() + "\nFetch that address to continue; the owner approves it first."}, nil
				}
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return agent.ToolResult{Content: "The web request returned " + resp.Status, IsError: true}, nil
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, int64(Limits.WebKB<<10)+1))
			if err != nil {
				return agent.ToolResult{}, err
			}
			text := string(body)
			if len(body) > Limits.WebKB<<10 {
				text = string(body[:Limits.WebKB<<10])
			}
			if strings.Contains(resp.Header.Get("Content-Type"), "html") {
				text = htmlText(text)
			}
			if len(body) > Limits.WebKB<<10 {
				text += "\n[The page is longer than " + kbText(Limits.WebKB) + "; the rest was not read.]"
			}
			return agent.ToolResult{Content: "Fetched " + resp.Request.URL.Redacted() + "\n\n" + text}, nil
		},
	}
}

func (p *Project) askOwnerTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "ask_owner",
			Description: "Ask the owner a question the work waits for.\n- options: 2 to 4 short answers, the one you advise first.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"}}},"required":["question"]}`),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Question string
				Options  []string
			}
			if err := json.Unmarshal(args, &a); err != nil || a.Question == "" {
				return agent.ToolResult{}, errors.New("question is required")
			}
			if p.AskOwner == nil {
				return agent.ToolResult{Content: "Nobody is here to answer. Put the question in your reply and end there."}, nil
			}
			answer, err := p.AskOwner(ctx, a.Question, a.Options)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if answer == "" {
				return agent.ToolResult{Content: "The owner closed the question without answering. Everything waits for them: end your reply now and say in one or two plain sentences what you need, what it is for, and what they can choose.", AwaitOwner: true}, nil
			}
			return agent.ToolResult{Content: "Owner answer: " + answer, Owner: true}, nil
		},
	}
}

var filePart = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)

// partOf reads "path:first-last". A file that really has such a name is itself.
func (p *Project) partOf(path string) pathArgs {
	part := filePart.FindStringSubmatch(path)
	if part == nil {
		return pathArgs{Path: path}
	}
	if real, err := p.resolve(path, false); err == nil {
		if _, err := os.Stat(real); err == nil {
			return pathArgs{Path: path}
		}
	}
	first, _ := strconv.Atoi(part[2])
	last, _ := strconv.Atoi(part[3])
	a := pathArgs{Path: part[1], Offset: max(1, first)}
	if last >= a.Offset {
		a.Limit = last - a.Offset + 1
	}
	return a
}

func (p *Project) batchReadTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "batch_read",
			Description: "Read several files, or parts of files, at once. For a part: path:first-last, such as src/app.js:120-260.",
			Parameters:  obj(map[string]any{"paths": map[string]any{"type": "array", "items": strSchema()}}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Paths []string }
			if err := json.Unmarshal(args, &a); err != nil || len(a.Paths) == 0 {
				return agent.ToolResult{}, errors.New("paths are required")
			}
			left, room := "", agent.ResultRoom(ctx, 0)
			var result strings.Builder
			var pictures []string
			read := false
			for i, path := range a.Paths {
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				// They share one result's room.
				over := room - result.Len()
				if over < 1<<10 {
					left = "[Not read, no room left in this result: " + strings.Join(a.Paths[i:], ", ") + "]\n"
					break
				}
				// The same reader as read_file: secrets, links, size and the
				// help for a missing path are handled the same way.
				raw, _ := json.Marshal(p.partOf(path))
				file, err := p.read(agent.WithRoom(ctx, over), raw)
				if err != nil {
					fmt.Fprintf(&result, "--- %s ---\nTool error: %v\n", path, err)
					continue
				}
				fmt.Fprintf(&result, "--- %s ---\n%s\n", path, file.Content)
				read = read || file.ReadFile
				pictures = append(pictures, file.Images...)
			}
			return agent.ToolResult{Content: result.String() + left, Images: pictures, ReadFile: read}, nil
		},
	}
}

// splitWords splits a line as a shell does, with quotes kept together.
func splitWords(line string) []string {
	var words []string
	var word strings.Builder
	quote, open := rune(0), false
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, open = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if open {
				words, open = append(words, word.String()), false
				word.Reset()
			}
		default:
			open = true
			word.WriteRune(r)
		}
	}
	if open {
		words = append(words, word.String())
	}
	return words
}

// asWords reads a list whose items are text or numbers.
func asWords(raw json.RawMessage) ([]string, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	var words []string
	for _, item := range items {
		var text string
		var number json.Number
		if json.Unmarshal(item, &text) != nil {
			if err := json.Unmarshal(item, &number); err != nil {
				return nil, err
			}
			text = number.String()
		}
		words = append(words, text)
	}
	return words, nil
}

// gitReadOnly lists subcommands that never change state, so they run free.
// Every other subcommand — including branch/tag/remote/stash/config, which can
// mutate — requires owner approval. Safety over convenience.
var gitReadOnly = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "rev-parse": true,
	"describe": true, "shortlog": true, "whatchanged": true, "blame": true,
	"ls-files": true, "ls-tree": true, "cat-file": true, "diff-tree": true,
	"name-rev": true, "rev-list": true, "grep": true,
}

// GitReads reports a call to the git tool that changes nothing.
func GitReads(raw json.RawMessage) bool {
	var a struct{ Action string }
	_ = json.Unmarshal(raw, &a)
	words := splitWords(strings.TrimPrefix(strings.TrimSpace(a.Action), "git "))
	return len(words) > 0 && gitReadOnly[words[0]]
}

func (p *Project) gitTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "git",
			Description: "Run a git command. args is a list, such as [\"-m\", \"message\"]. What changes something asks first.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"action": strSchema(), "args": map[string]any{"type": "array", "items": strSchema()}},
				"required":   []string{"action"}, "additionalProperties": false,
			},
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(raw, &a); err != nil || strings.TrimSpace(a.Action) == "" {
				return agent.ToolResult{}, errors.New("action is required")
			}
			// args: prefer an array; tolerate a string from the model
			var args []string
			if rawArgs, ok := lookupRaw(raw, "args"); ok {
				if err := json.Unmarshal(rawArgs, &args); err != nil {
					var s string
					if json.Unmarshal(rawArgs, &s) == nil {
						args = splitWords(s)
					} else if args, err = asWords(rawArgs); err != nil {
						return agent.ToolResult{}, errors.New("args is a list of words, such as [\"-n\", \"5\"]")
					}
				}
			}
			action := strings.TrimPrefix(strings.TrimSpace(a.Action), "git ")
			if words := splitWords(action); len(words) > 1 {
				action, args = words[0], append(words[1:], args...)
			}
			if !validGitAction(action) {
				return agent.ToolResult{}, fmt.Errorf("git %s does not go through this tool; run_command runs it", action)
			}
			if p.Launch {
				return agent.ToolResult{Content: ErrNoProject.Error(), IsError: true}, nil
			}
			if refusal := gitRefusal(p.Root, action, args); refusal != "" {
				return agent.ToolResult{Content: refusal, IsError: true}, nil
			}
			if action == "show" || action == "cat-file" || action == "diff" {
				if refusal := p.blobRefusal(ctx, args); refusal != "" {
					return agent.ToolResult{Content: refusal, IsError: true}, nil
				}
			}
			display := "git " + action
			for _, arg := range args {
				display += " " + shellQuote(arg)
			}
			if p.Never != nil && p.Never(display) {
				return agent.ToolResult{Content: OwnerDenied + display, IsError: true}, nil
			}
			if refused := p.commitRefusal(display); refused != "" {
				return agent.ToolResult{Content: refused, IsError: true}, nil
			}
			readOnly := gitReadOnly[action]
			if !readOnly {
				// The same approval and rules as every other command, so a saved
				// rule (allow or deny) means the same here.
				if p.ApproveCommand == nil {
					return agent.ToolResult{Content: display + " requires approval but no approval handler is configured", IsError: true}, nil
				}
				detail := "Working directory: " + p.Root + "\nCommand: " + display
				if gitNetwork[action] {
					// Git that talks to a remote runs outside the sandbox: the card
					// says so, and below trusted the first yes is the owner's.
					detail += "\n" + OutsideSandboxLine
				}
				ok, err := p.ApproveCommand(ctx, "run command", detail)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return agent.ToolResult{Content: p.Denied(display), IsError: true}, nil
				}
			}
			if p.BeforeHook != nil {
				if allowed, output := p.BeforeHook(ctx, display); !allowed {
					return agent.ToolResult{Content: "blocked by before hook: " + output, IsError: true}, nil
				}
			}
			// Settings in the repository can make even "git status" start a
			// program (an fsmonitor hook, an external diff); a read never uses
			// them.
			full := []string{"-c", "core.fsmonitor=false", "-c", "diff.external=", "-c", "core.pager=cat", "-c", "stash.showPatch=false", action}
			if readOnly && gitDiffs[action] {
				full = append(full, "--no-ext-diff", "--no-textconv")
			}
			cmd := exec.CommandContext(ctx, "git", append(full, p.withIgnoredExcluded(withSecretsExcluded(action, args))...)...)
			cmd.Dir = p.Root
			cmd.Env = append(CommandEnv(os.Environ()), "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0")
			// Protected like every command. The repository may be outside the project (a
			// sub-folder, a worktree), so it is writable too. Git that needs the network
			// runs unprotected after the owner's yes, and the result says so.
			mode := SandboxNone
			if !gitNetwork[action] {
				mode = sandboxGit(cmd, p.Root, !readOnly, p.gitDirs(ctx)...)
			}
			limit := agent.ResultRoom(ctx, Limits.CommandKB)
			var buf limitedBuffer
			buf.max = limit
			cmd.Stdout = &buf
			cmd.Stderr = &buf
			var err, lost error
			if readOnly {
				err = cmd.Run()
			} else {
				err, lost = p.recordStep(ctx, display, cmd.Run)
			}
			out := ansi.Truncate(buf.String(), limit, "\n[output truncated]")
			if !readOnly {
				out += "\n[" + sandboxNote(mode, gitNetwork[action]) + "]"
			}
			if lost != nil {
				out += "\n" + undoLost(lost)
			}
			if err != nil {
				return agent.ToolResult{Content: out, IsError: true}, fmt.Errorf("git %s failed: %w", action, err)
			}
			if p.AfterHook != nil {
				p.AfterHook(ctx, display, p.secrets.hide(out))
			}
			return agent.ToolResult{Content: out, IsError: lost != nil}, nil
		},
	}
}

// gitNetwork lists the subcommands that reach a remote. They always need the
// owner's approval first.
var gitNetwork = map[string]bool{"push": true, "pull": true, "fetch": true, "clone": true, "submodule": true, "remote": true}

// gitDiffs are the read-only subcommands that print file changes.
var gitDiffs = map[string]bool{"diff": true, "log": true, "show": true, "whatchanged": true, "diff-tree": true}

// gitRunsOrWrites are the flags that make a read-only subcommand write a file,
// start a program or read outside the project. Git accepts any unambiguous
// start of a long flag, so a shortened form is refused too.
var gitRunsOrWrites = []string{"--output", "--open-files-in-pager", "--ext-diff", "--textconv", "--exec", "--no-index", "--upload-pack", "--receive-pack"}

// outsidePath reports an argument naming an existing file outside the
// project. A search pattern such as "/api/users" names no file, so it passes.
func outsidePath(root, path string) bool {
	if path == "" || strings.HasPrefix(path, "-") {
		return false
	}
	if strings.HasPrefix(path, "~") {
		home, _ := os.UserHomeDir()
		path = home + path[1:]
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	if _, err := os.Stat(path); err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedPath(root), resolvedPath(path))
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

var patternOptions = map[string]bool{"-e": true, "--grep": true, "--author": true, "--committer": true, "-S": true, "-G": true, "--format": true, "--pretty": true}

// gitRefusal says why a git call is refused, or "" when it may run.
func gitRefusal(root, action string, args []string) string {
	for _, arg := range args {
		target := arg
		if at := strings.LastIndex(arg, ":"); at >= 0 {
			target = arg[at+1:]
		}
		if _, after, ok := strings.Cut(target, "="); ok && strings.HasPrefix(arg, "-") {
			target = after
		}
		if isSecret(target) || isSecret(arg) {
			return "blocked: git " + action + " names a protected file (" + strings.ToLower(filepath.Base(target)) + ")"
		}
		if rules := ignoreRules(root); len(rules) > 0 && target != "" && !strings.HasPrefix(target, "-") && (ignoredBy(rules, target) || ignoredBy(rules, filepath.Join(target, "x"))) {
			return "blocked: git " + action + " names a file the owner keeps private (" + IgnoreFile + ")"
		}
	}
	if action == "stash" && len(args) > 0 && args[0] == "show" && slices.ContainsFunc(args[1:], printsContents) {
		return "git stash show cannot leave protected files out of its patch; use git diff stash@{0}^1 stash@{0} instead"
	}
	if action == "submodule" && slices.Contains(args, "foreach") {
		return "git submodule foreach runs a command in every submodule; use run_command for it, which asks the owner and runs in the sandbox"
	}
	if !gitReadOnly[action] {
		return ""
	}
	patternNext := action == "grep"
	for i, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		// A search pattern names no file: git grep's first word, -e's
		// value, --grep= and the like.
		if patternOptions[name] && hasValue || i > 0 && patternOptions[args[i-1]] {
			continue
		}
		if patternNext && !strings.HasPrefix(arg, "-") {
			patternNext = false
			continue
		}
		for _, path := range []string{arg, value} {
			if (path == arg || hasValue) && outsidePath(root, path) {
				return "git " + action + " " + arg + " names a file outside the project. Use run_command for it, which asks the owner."
			}
		}
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if name, _, _ := strings.Cut(arg, "="); strings.HasPrefix(name, "--") && len(name) > 3 {
			for _, flag := range gitRunsOrWrites {
				if strings.HasPrefix(flag, name) {
					return "git " + action + " " + arg + " writes a file, runs a program or reads outside the project, so it is not a read-only git command. Use run_command for it, which asks the owner."
				}
			}
		} else if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsRune(arg, 'O') {
			return "git " + action + " " + arg + " can start another program, so it is not a read-only git command. Use run_command for it, which asks the owner."
		}
	}
	return ""
}

// blobRefusal stops "git show" and "git cat-file" from printing a file's
// contents by object id, from any commit, or a protected file by path: a
// file's contents are shown only when named by an unprotected path.
func (p *Project) blobRefusal(ctx context.Context, args []string) string {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--batch") {
			return "git cat-file " + arg + " reads every object at once, protected files included; name one object instead"
		}
		if strings.HasPrefix(arg, "-") || strings.Contains(arg, ":") {
			continue
		}
		cmd := exec.CommandContext(ctx, "git", "cat-file", "-t", arg)
		cmd.Dir = p.Root
		if out, err := cmd.Output(); err == nil && strings.TrimSpace(string(out)) == "blob" {
			return "blocked: " + arg + " is a file's contents by id; name it by path instead, as <commit>:<path>"
		}
	}
	return ""
}

// withIgnoredExcluded adds the owner's private paths to git's exclusions,
// once withSecretsExcluded has opened the pathspec list.
func (p *Project) withIgnoredExcluded(args []string) []string {
	if !slices.Contains(args, "--") {
		return args
	}
	return append(args, IgnorePathspecs(p.Root)...)
}

// withSecretsExcluded tells git to leave protected files out wherever it
// prints file contents: grep, and diffs from diff, show, log -p and the like.
func withSecretsExcluded(action string, args []string) []string {
	switch action {
	case "grep", "diff", "show", "diff-tree":
	case "log", "whatchanged":
		// Their own listing stays as it is; when they print file contents
		// (patches, word diffs, content searches) the protected files go.
		if !slices.ContainsFunc(args, printsContents) {
			return args
		}
	default:
		return args
	}
	out := append([]string(nil), args...)
	if !slices.Contains(out, "--") {
		out = append(out, "--")
		// Only exclusions after "--" would select nothing in old Git; "." keeps
		// everything else.
		out = append(out, ".")
	}
	return append(out, secretPathspecs()...)
}

// SecretPathspecs are git exclusions for every kind of protected file.
func SecretPathspecs() []string { return secretPathspecs() }

// IsSecret reports a protected file: env files, keys and credentials.
func IsSecret(name string) bool { return isSecret(name) }

// printsContents reports a log option that prints or searches file contents,
// in any spelling git accepts: -p, -U3, -G, -S, --cc, and long options
// shortened to any prefix (--pat for --patch).
func printsContents(arg string) bool {
	if name, ok := strings.CutPrefix(arg, "--"); ok {
		name, _, _ = strings.Cut(name, "=")
		if name == "" {
			return false
		}
		for _, option := range []string{"patch", "patch-with-stat", "patch-with-raw", "unified", "cc", "dd", "remerge-diff", "word-diff", "word-diff-regex", "color-words", "function-context", "diff-merges", "pickaxe-all", "pickaxe-regex", "full-diff"} {
			if strings.HasPrefix(option, name) {
				return true
			}
		}
		return false
	}
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	return strings.ContainsAny(arg[1:2], "puUcmGSW")
}

// secretPathspecs are git exclusions for every kind of protected file.
// shortcut: a git exclusion takes no exception, so .env.example is left out too.
func secretPathspecs() []string {
	specs := []string{":(exclude,glob,icase)**/.env", ":(exclude,glob,icase)**/.env.*"}
	for name := range secretExact {
		specs = append(specs, ":(exclude,glob,icase)**/"+name)
	}
	for ext := range secretExt {
		specs = append(specs, ":(exclude,glob,icase)**/*"+ext)
	}
	for stem := range secretStem {
		// On files that hold data, as isSecret says; never on source code.
		for ext := range secretDataExt {
			specs = append(specs, ":(exclude,glob,icase)**/"+stem+ext)
		}
	}
	sort.Strings(specs)
	return specs
}

// shellQuote writes an argument the way a shell would read it back as one.
func shellQuote(arg string) string {
	if arg != "" && strings.Trim(arg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@,+%^") == "" {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// ProtectGit runs one of Mr. Code's own git calls the way commands run: a
// program the repository's settings name (a filter, a diff driver, a hook)
// runs in the sandbox, unless the owner set the project to trusted. Git's
// own folder stays writable, its settings and hooks do not.
func ProtectGit(ctx context.Context, p *Project, root string, cmd *exec.Cmd) {
	if p == nil {
		sandboxGit(cmd, root, false)
		return
	}
	if p.opened() {
		return
	}
	sandboxGit(cmd, root, false, p.gitDirs(ctx)...)
}

// gitDirs is the repository's own folders, when they are outside the project.
func (p *Project) gitDirs(ctx context.Context) []string {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	cmd.Dir = p.Root
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var dirs []string
	for _, dir := range strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if rel, err := filepath.Rel(p.Root, dir); err != nil || !filepath.IsLocal(rel) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func validGitAction(action string) bool {
	if gitReadOnly[action] {
		return true
	}
	mutating := map[string]bool{
		"add": true, "commit": true, "checkout": true, "switch": true, "push": true,
		"pull": true, "fetch": true, "merge": true, "rebase": true, "reset": true,
		"clean": true, "branch": true, "tag": true, "remote": true, "stash": true,
		"config": true, "cherry-pick": true, "revert": true, "rm": true, "mv": true,
		"apply": true, "am": true, "bisect": true, "restore": true, "clone": true,
		"init": true, "worktree": true, "submodule": true, "notes": true, "gc": true,
	}
	return mutating[action]
}

func (p *Project) freshStartTool() agent.ToolFunc {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "fresh_start",
			Description: "Ask for a fresh context when this one is too full. The owner sees your note and decides with /fresh.",
			Parameters:  obj(map[string]any{"note": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Note string }
			if err := json.Unmarshal(args, &a); err != nil {
				return agent.ToolResult{}, err
			}
			if strings.TrimSpace(a.Note) == "" {
				return agent.ToolResult{Content: "Send the note: what the fresh context must know.", IsError: true}, nil
			}
			if p.AskOwner == nil {
				return agent.ToolResult{Content: "Nobody is here to decide. The work goes on in this context.", IsError: true}, nil
			}
			return agent.ToolResult{Content: "The owner sees your note. The work goes on here until they decide."}, nil
		},
	}
}

// sameSite reports whether a redirect stays on the approved site: the same
// host, or the same host with or without "www.".
func sameSite(approved, next *url.URL) bool {
	trim := func(h string) string { return strings.TrimPrefix(strings.ToLower(h), "www.") }
	return trim(approved.Hostname()) == trim(next.Hostname()) && OwnPort(approved) == OwnPort(next)
}

// OwnPort is ":8080" for an address with a port of its own, and nothing for
// the web's usual ones. Another port is another program.
func OwnPort(u *url.URL) string {
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return ":" + port
	}
	return ""
}

// htmlText turns a web page into readable text: scripts, styles and markup
// are dropped, blocks become lines, and links keep their address.
func htmlText(page string) string {
	var out strings.Builder
	skip := 0
	tokens := html.NewTokenizer(strings.NewReader(page))
	var href string
	for {
		kind := tokens.Next()
		switch kind {
		case html.ErrorToken:
			lines := strings.Split(out.String(), "\n")
			var kept []string
			for _, line := range lines {
				line = strings.Join(strings.Fields(line), " ")
				if line != "" || len(kept) > 0 && kept[len(kept)-1] != "" {
					kept = append(kept, line)
				}
			}
			return strings.TrimSpace(strings.Join(kept, "\n"))
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := tokens.TagName()
			switch string(name) {
			case "script", "style", "noscript", "svg", "template":
				if kind == html.SelfClosingTagToken && (string(name) == "svg" || string(name) == "template") {
					continue // nothing is in it, and no end follows
				}
				skip++
			case "br", "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "section", "article", "header", "footer", "table", "ul", "ol":
				out.WriteString("\n")
				if string(name) == "li" {
					out.WriteString("- ")
				}
			case "a":
				href = ""
				for hasAttr {
					var key, value []byte
					key, value, hasAttr = tokens.TagAttr()
					if string(key) == "href" && strings.HasPrefix(string(value), "http") {
						href = string(value)
					}
				}
			}
		case html.EndTagToken:
			name, _ := tokens.TagName()
			switch string(name) {
			case "script", "style", "noscript", "svg", "template":
				if skip > 0 {
					skip--
				}
			case "a":
				if href != "" && skip == 0 {
					out.WriteString(" (" + href + ")")
				}
				href = ""
			case "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "section", "article", "table":
				out.WriteString("\n")
			}
		case html.TextToken:
			if skip == 0 {
				out.Write(tokens.Text())
			}
		}
	}
}
