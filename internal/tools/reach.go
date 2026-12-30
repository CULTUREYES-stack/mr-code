package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

// Caller is one place that uses a declaration, as a language server sees it or
// as the syntax tree reads it.
type Caller struct {
	File string
	Line int
	In   string // the declaration it stands in, "" at the top of the file
	Uses string // the declaration it uses
	Of   string // the file that one is in
	Read bool   // read from the syntax tree, by its name
}

func (c Caller) String() string {
	in := ""
	if c.In != "" {
		in = " " + c.In
	}
	return fmt.Sprintf("%s:%d%s uses %s", c.File, c.Line, in, c.Uses)
}

type lspRange struct {
	Start, End struct{ Line, Character int }
}

type lspSymbol struct {
	Name           string
	Kind           int
	Range          lspRange
	SelectionRange lspRange
	Location       *struct{ Range lspRange }
	Children       []lspSymbol
}

// holdsOthers are the kinds whose members others use: module, namespace,
// package, class, enum, interface, object and struct.
var holdsOthers = []int{2, 3, 4, 5, 10, 11, 19, 23}

// A server is asked only so much, so a large change is judged in seconds: past
// these the reading by name goes on alone, and the card says so.
var (
	openedFirst   = 100 // files found by name it is shown at once
	declaredFirst = 200 // names the changed files declare
	followed      = 100 // callers followed to their own callers
)

// bounded is an answer that stopped at one of those.
type bounded string

func (b bounded) Error() string { return string(b) }

// declarations are the names of a file others can use: those at its top and
// the members of its types, not what a function keeps for itself.
func declarations(symbols []lspSymbol) []lspSymbol {
	var out []lspSymbol
	for _, s := range symbols {
		if s.Location != nil {
			s.Range, s.SelectionRange = s.Location.Range, s.Location.Range
		}
		out = append(out, s)
		if slices.Contains(holdsOthers, s.Kind) {
			out = append(out, declarations(s.Children)...)
		}
	}
	return out
}

// callers asks the language servers installed here who uses what the changed
// files declare, and who uses those, until nobody new is found or the time is
// over. near are opened first, so a server that reads only open files sees
// them. What it does not find is not known: notes say where it could not look.
func (p *Project) callers(ctx context.Context, changed, near, files []string, texts map[string]string, skip func(string) bool) (found []Caller, notes []string) {
	inProject := map[string]bool{}
	for _, f := range files {
		// A private file is never named, whatever a server read.
		inProject[f] = !isSecret(f) && !p.linksToPrivate(f)
	}
	type server struct {
		args  []string
		files []string
	}
	servers, missing := map[string]*server{}, map[string][]string{}
	var order []string
	for _, f := range changed {
		if len(onLines(declared, "", texts[f])) == 0 {
			continue // data and pages are found by name
		}
		args, _, ok := lspServerFor(strings.ToLower(path.Ext(f)))
		why := "no language server is known for it"
		if ok {
			if _, err := exec.LookPath(args[0]); err != nil {
				ok, why = false, args[0]+" is not installed"
			}
		}
		if !ok {
			missing[why] = append(missing[why], f)
			continue
		}
		if servers[args[0]] == nil {
			servers[args[0]] = &server{args: args}
			order = append(order, args[0])
		}
		servers[args[0]].files = append(servers[args[0]].files, f)
	}
	for _, why := range sortedNames(missing) {
		notes = append(notes, "Users of "+fewOf(missing[why])+" are found by name, in the syntax tree and the text: "+why+".")
	}
	for _, name := range order {
		s := servers[name]
		seen, err := p.callersFrom(ctx, s.args, s.files, near, files, inProject, skip)
		found = append(found, seen...)
		program := filepath.Base(name)
		switch {
		case errors.As(err, new(bounded)):
			notes = append(notes, program+" "+err.Error()+".")
		case errors.Is(err, context.DeadlineExceeded):
			notes = append(notes, program+" did not finish in time, so there can be more users than these.")
		case err != nil:
			notes = append(notes, "Users of "+fewOf(s.files)+" are found by name, in the syntax tree and the text: "+program+" could not answer ("+lspReason(err)+").")
		case len(seen) == 0:
			notes = append(notes, program+" named no user of "+fewOf(s.files)+". That is not proof: it can still be reading, and it does not see a use made by name while the program runs.")
		}
	}
	return found, notes
}

func (p *Project) callersFrom(ctx context.Context, args, changed, near, files []string, inProject map[string]bool, skip func(string) bool) ([]Caller, error) {
	if err := p.mayServe(ctx, args, false); err != nil {
		return nil, err
	}
	client, err := p.languageServer(ctx, args, true)
	if err != nil {
		return nil, cmp.Or(ctx.Err(), err)
	}
	if err := client.hold(ctx); err != nil {
		return nil, err
	}
	defer client.letGo()
	p.refresh(client, args[0], files)
	lines := map[string][]string{}
	open := func(name string) bool {
		if _, done := lines[name]; done {
			return true
		}
		served, language, ok := lspServerFor(strings.ToLower(path.Ext(name)))
		if !ok || served[0] != args[0] || isSecret(name) || p.linksToPrivate(name) {
			return false
		}
		full, err := p.resolve(name, false)
		if err != nil {
			return false
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return false
		}
		client.show(full, language, data)
		lines[name] = strings.Split(string(data), "\n")
		return true
	}
	for _, name := range near[:min(len(near), openedFirst)] {
		open(name)
	}
	kept := map[string][]lspSymbol{}
	symbols := func(name string) ([]lspSymbol, error) {
		if known, ok := kept[name]; ok || !open(name) {
			return known, nil
		}
		raw, err := client.ask(ctx, "textDocument/documentSymbol", map[string]any{"textDocument": map[string]any{"uri": fileURI(filepath.Join(p.Root, name))}})
		if err != nil {
			return nil, err
		}
		var said []lspSymbol
		_ = json.Unmarshal(raw, &said)
		kept[name] = declarations(said)
		return kept[name], nil
	}
	type point struct {
		file   string
		symbol lspSymbol
	}
	var next []point
	asked := map[string]bool{}
	add := func(file string, s lspSymbol) {
		key := fmt.Sprintf("%s\x00%d\x00%s", file, s.SelectionRange.Start.Line, s.Name)
		if !asked[key] {
			asked[key] = true
			next = append(next, point{file, s})
		}
	}
	limit := ""
	for i, name := range changed {
		if len(next) >= declaredFirst {
			limit = fmt.Sprintf("was asked about the first %d of the %d files that change; users of the others are found by name", i, len(changed))
			break
		}
		declares, err := symbols(name)
		if err != nil {
			return nil, err
		}
		for _, s := range declares {
			add(name, s)
		}
	}
	var found []Caller
	told := map[string]bool{}
	declares := len(next)
	for i := 0; i < len(next); i++ {
		if i >= declares+followed {
			if limit == "" {
				limit = fmt.Sprintf("followed the first %d callers; who uses the others is found by name", followed)
			}
			break
		}
		at := next[i]
		line, column := namePlace(lines[at.file], at.symbol)
		raw, err := client.ask(ctx, "textDocument/references", map[string]any{
			"textDocument": map[string]any{"uri": fileURI(filepath.Join(p.Root, at.file))},
			"position":     map[string]any{"line": line, "character": column},
			"context":      map[string]any{"includeDeclaration": false}})
		if err != nil {
			return withoutImports(found), err
		}
		for _, place := range parseLocations(raw) {
			user := p.locationFile(place)
			if !inProject[user] || skip(user) {
				continue
			}
			around, err := symbols(user)
			if err != nil {
				return withoutImports(found), err
			}
			caller := Caller{File: user, Line: place.Range.Start.Line + 1, Uses: at.symbol.Name, Of: at.file}
			// The smallest declaration the use stands in is what uses it.
			var inside *lspSymbol
			for j := range around {
				s := &around[j]
				if s.Range.Start.Line <= place.Range.Start.Line && place.Range.Start.Line <= s.Range.End.Line &&
					(inside == nil || s.Range.End.Line-s.Range.Start.Line <= inside.Range.End.Line-inside.Range.Start.Line) {
					inside = s
				}
			}
			if inside != nil {
				caller.In = inside.Name
				add(user, *inside)
			}
			if user == at.file {
				continue // inside one file it is followed, not told
			}
			if key := user + "\x00" + caller.In + "\x00" + caller.Uses + "\x00" + caller.Of; !told[key] {
				told[key] = true
				found = append(found, caller)
			}
		}
	}
	if limit != "" {
		return withoutImports(found), bounded(limit)
	}
	return withoutImports(found), nil
}

// withoutImports drops a use at the top of a file where a declaration of that
// file uses the same name: that line only brings the name in.
func withoutImports(found []Caller) []Caller {
	inside := map[string]bool{}
	for _, c := range found {
		if c.In != "" {
			inside[c.File+"\x00"+c.Of+"\x00"+c.Uses] = true
		}
	}
	return slices.DeleteFunc(found, func(c Caller) bool { return c.In == "" && inside[c.File+"\x00"+c.Of+"\x00"+c.Uses] })
}

// namePlace is where the declaration's name stands, counted as the protocol
// counts: some servers give the start of the whole declaration.
func namePlace(lines []string, s lspSymbol) (line, column int) {
	line, column = s.SelectionRange.Start.Line, s.SelectionRange.Start.Character
	if line >= len(lines) {
		return line, column
	}
	units := utf16.Encode([]rune(lines[line]))
	if column > len(units) {
		return line, column
	}
	if before, _, ok := strings.Cut(string(utf16.Decode(units[column:])), s.Name); ok {
		column += len(utf16.Encode([]rune(before)))
	}
	return line, column
}

// locationFile is the project path of a place a server named, or the whole
// path when it is outside.
func (p *Project) locationFile(place lspLocation) string {
	file := strings.TrimPrefix(place.URI, "file://")
	if u, err := url.PathUnescape(file); err == nil {
		file = u
	}
	if filepath.Separator == '\\' {
		file = strings.TrimPrefix(file, "/") // file:///C:/…
	}
	if resolved, err := filepath.EvalSymlinks(file); err == nil {
		file = resolved
	}
	if rel, err := filepath.Rel(p.Root, file); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return file
}

// refresh tells a running server what changed on disk since it was last
// asked: edits, new files and files that are gone.
func (p *Project) refresh(c *lspClient, program string, files []string) {
	changes := []any{}
	tell := func(name string, kind int) {
		changes = append(changes, map[string]any{"uri": fileURI(filepath.Join(p.Root, name)), "type": kind})
	}
	now := map[string]time.Time{}
	for _, name := range files {
		args, language, ok := lspServerFor(strings.ToLower(path.Ext(name)))
		if !ok || args[0] != program {
			continue
		}
		full := filepath.Join(p.Root, name)
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		now[name] = info.ModTime()
		was, known := c.onDisk[name]
		switch {
		case !known && info.ModTime().Before(c.started), known && was.Equal(info.ModTime()):
			continue
		case !known:
			tell(name, 1)
		default:
			tell(name, 2)
		}
		if c.opened[full] > 0 {
			if data, err := os.ReadFile(full); err == nil {
				c.show(full, language, data)
			}
		}
	}
	for name := range c.onDisk {
		if _, there := now[name]; !there {
			tell(name, 3)
			if full := filepath.Join(p.Root, name); c.opened[full] > 0 {
				delete(c.opened, full)
				_ = c.notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": fileURI(full)}})
			}
		}
	}
	c.onDisk = now
	if len(changes) > 0 {
		_ = c.notify("workspace/didChangeWatchedFiles", map[string]any{"changes": changes})
	}
}

// lspReason is the first sentence of what a server said went wrong.
func lspReason(err error) string {
	said := struct{ Message string }{err.Error()}
	if _, body, ok := strings.Cut(said.Message, "lsp error: "); ok {
		_ = json.Unmarshal([]byte(body), &said)
	}
	first, _, _ := strings.Cut(strings.Join(strings.Fields(said.Message), " "), ". ")
	return strings.TrimSuffix(first, ".")
}

func fewOf(files []string) string {
	if len(files) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(files[:3], ", "), len(files)-3)
	}
	return strings.Join(files, ", ")
}
