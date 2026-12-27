package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	syntax "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

var (
	wordMark   = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	pathMark   = regexp.MustCompile(`[A-Za-z0-9_@.~\-]*[./][A-Za-z0-9_@./\-]*[A-Za-z0-9_]`)
	importLine = regexp.MustCompile(`^\s*(?:import|from|use|using|require|require_relative|include|#include|source|load)\b|\brequire\(|\bimport\(`)
	declared   = regexp.MustCompile(`(?m)^(?:(?:export|default|pub|public|static|async|final|abstract|open|internal)\s+)*(?:func|def|class|function|const|let|var|type|interface|struct|enum|trait|fn|protocol|object)\s+(?:\([^)\n]*\)\s*)?([A-Za-z_][A-Za-z0-9_]{2,})`)
	// declaredIn is a declaration that may stand inside another one.
	declaredIn = regexp.MustCompile(`(?m)^[ \t]*(?:(?:export|default|pub|public|private|protected|static|async|final|abstract|open|internal|override|suspend)\s+)*(func|def|class|function|type|interface|struct|enum|trait|fn|protocol|object)\s+(?:\([^)\n]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)`)
)

// declaration is one thing a file declares, by line.
type declaration struct {
	Name, Kind string
	Line, End  int
	In         string // the declaration it stands in
	Text       string // its first line
}

// usage is a name the code of a file uses, once for each declaration it is in.
type usage struct {
	Name, In string
	Line     int
}

// outline is one file read from its syntax tree. Words in comments and in
// quotes are not code, so they are neither declared nor used.
type outline struct {
	stamp    fileStamp
	Declares []declaration
	Uses     []usage
	Broken   string // why the tree is not whole: then the patterns alone say what is declared
}

// fileStamp tells one state of a file from the next.
type fileStamp struct{ size, date, changed int64 }

func stampOf(info os.FileInfo) fileStamp {
	return fileStamp{info.Size(), info.ModTime().UnixNano(), changedAt(info)}
}

// outlines keeps each file's reading while the project is open, and only
// while the file stays as it was. It is never written down.
type outlines struct {
	mu     sync.Mutex
	of     map[string]*outline
	parts  map[string]fileParts
	behind atomic.Bool
}

// largestTree is the largest file read as a tree, slowestTree the longest one
// may take; past these the patterns say what it declares.
const (
	largestTree = 1 << 20
	slowestTree = 2 * time.Second
)

// eachFile runs do on every file that may be read, several at once, with its
// text. A private file is never opened.
func (p *Project) eachFile(ctx context.Context, root *os.Root, files []string, do func(name string, data []byte, stamp fileStamp)) error {
	var reading sync.WaitGroup
	turns := make(chan struct{}, runtime.GOMAXPROCS(0))
	for _, name := range files {
		if ctx.Err() != nil {
			break
		}
		if isSecret(name) || p.linksToPrivate(name) {
			continue
		}
		reading.Add(1)
		turns <- struct{}{}
		go func() {
			defer func() { <-turns; reading.Done() }()
			info, err := root.Stat(name)
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes() || ctx.Err() != nil {
				return
			}
			if data, err := root.ReadFile(name); err == nil && bytes.IndexByte(data, 0) < 0 {
				do(name, data, stampOf(info))
			}
		}()
	}
	reading.Wait()
	return ctx.Err()
}

// outline is the reading of a file in this state, kept or made now.
func (p *Project) outline(ctx context.Context, name string, data []byte, stamp fileStamp) *outline {
	p.outlines.mu.Lock()
	kept := p.outlines.of[name]
	p.outlines.mu.Unlock()
	if kept != nil && kept.stamp == stamp {
		return kept
	}
	made := readOutline(ctx, name, data)
	made.stamp = stamp
	if ctx.Err() != nil {
		return made // cut short, so not kept
	}
	p.outlines.mu.Lock()
	defer p.outlines.mu.Unlock()
	if p.outlines.of == nil {
		p.outlines.of = map[string]*outline{}
	}
	p.outlines.of[name] = made
	return made
}

// structure reads every file of the project that is code.
func (p *Project) structure(ctx context.Context, files []string) (map[string]*outline, error) {
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var mu sync.Mutex
	all := map[string]*outline{}
	err = p.eachFile(ctx, root, slices.DeleteFunc(slices.Clone(files), writtenDoc), func(name string, data []byte, stamp fileStamp) {
		read := p.outline(ctx, name, data, stamp)
		mu.Lock()
		defer mu.Unlock()
		all[name] = read
	})
	p.outlines.mu.Lock()
	defer p.outlines.mu.Unlock()
	there := make(map[string]bool, len(files))
	for _, name := range files {
		there[name] = true
	}
	for name := range p.outlines.of {
		if !there[name] {
			delete(p.outlines.of, name)
			delete(p.outlines.parts, name)
		}
	}
	return all, err
}

// taggers holds, for each language, readers of what a tree declares.
var taggers sync.Map

func readOutline(ctx context.Context, name string, data []byte) (o *outline) {
	o = &outline{}
	lines := strings.Split(string(data), "\n")
	text := func(line int) string {
		said := strings.TrimSpace(lines[min(max(line, 1), len(lines))-1])
		if len(said) > 160 {
			said = strings.ToValidUTF8(said[:160], "") + " …"
		}
		return said
	}
	told := map[string]bool{}
	declare := func(d declaration) {
		if key := fmt.Sprint(d.Line, d.Name); d.Name != "" && !told[key] {
			told[key] = true
			d.Text = text(d.Line)
			o.Declares = append(o.Declares, d)
		}
	}
	byPattern := func(place func(from, to int) (end int, code bool)) {
		for _, m := range declaredIn.FindAllSubmatchIndex(data, -1) {
			if end, code := place(m[4], m[5]); code {
				line := bytes.Count(data[:m[4]], []byte("\n")) + 1
				declare(declaration{Name: string(data[m[4]:m[5]]), Kind: string(data[m[2]:m[3]]), Line: line, End: max(end, line)})
			}
		}
		for _, m := range declared.FindAllSubmatchIndex(data, -1) {
			if end, code := place(m[2], m[3]); code {
				line := bytes.Count(data[:m[2]], []byte("\n")) + 1
				declare(declaration{Name: string(data[m[2]:m[3]]), Kind: "value", Line: line, End: max(end, line)})
			}
		}
	}
	patternsAlone := func(why string) {
		o.Broken, o.Declares, o.Uses = why, nil, nil
		clear(told)
		byPattern(func(int, int) (int, bool) { return 0, true })
	}
	defer func() {
		if failed := recover(); failed != nil {
			patternsAlone("its syntax tree could not be read")
		}
	}()
	entry := grammars.DetectLanguage(path.Base(name))
	switch {
	case entry == nil:
		patternsAlone("no syntax tree is known for it")
		return o
	case len(data) > largestTree:
		patternsAlone("it is too large for a syntax tree")
		return o
	}
	ctx, stop := context.WithTimeout(ctx, slowestTree)
	defer stop()
	tree, err := entry.ParseContext(ctx, data)
	if err != nil || tree == nil || ctx.Err() != nil {
		patternsAlone("its syntax tree could not be read")
		return o
	}
	defer tree.Release()
	language, top := entry.Language(), tree.RootNode()
	if top.HasError() {
		o.Broken = "its syntax tree has errors"
	}
	quoted := func(kind string) bool { return strings.Contains(kind, "comment") || strings.Contains(kind, "string") }
	held, _ := taggers.LoadOrStore(entry.Name, &sync.Pool{New: func() any {
		tagger, err := syntax.NewTagger(language, grammars.ResolveTagsQuery(*entry))
		if err != nil {
			return (*syntax.Tagger)(nil)
		}
		return tagger
	}})
	if tagger := held.(*sync.Pool).Get().(*syntax.Tagger); tagger != nil {
		for _, tag := range tagger.TagTree(tree) {
			if kind, ok := strings.CutPrefix(tag.Kind, "definition."); ok {
				declare(declaration{Name: tag.Name, Kind: kind, Line: int(tag.NameRange.StartPoint.Row) + 1, End: int(tag.Range.EndPoint.Row) + 1})
			}
		}
		held.(*sync.Pool).Put(tagger)
	}
	// What the language's own list leaves out, such as a type given another
	// name, the patterns still find; the tree says whether it is code.
	byPattern(func(from, to int) (int, bool) {
		at := top.NamedDescendantForByteRange(uint32(from), uint32(to))
		if at == nil || quoted(at.Type(language)) {
			return 0, false
		}
		row, whole := at.StartPoint().Row, at
		for up := at.Parent(); up != nil && up.Parent() != nil && up.StartPoint().Row == row; up = up.Parent() {
			whole = up
		}
		return int(whole.EndPoint().Row) + 1, true
	})
	slices.SortStableFunc(o.Declares, func(a, b declaration) int { return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(b.End, a.End)) })
	// One line is asked about many times, and its answer is the same unless
	// a declaration stands on it.
	known := map[int]string{}
	inside := func(line int, self string) string {
		if in, ok := known[line]; ok {
			return in
		}
		in, here := "", false
		for _, d := range o.Declares {
			if d.Line > line {
				break
			}
			here = here || d.Line == line
			if line <= d.End && (d.Line != line || d.Name != self) {
				in = d.Name
			}
		}
		if !here {
			known[line] = in
		}
		return in
	}
	for i := range o.Declares {
		d := &o.Declares[i]
		for _, over := range o.Declares[:i] {
			if over.Line < d.Line && d.Line <= over.End {
				d.In = over.Name
			}
		}
	}
	used := map[usage]bool{}
	syntax.Walk(top, func(node *syntax.Node, _ int) syntax.WalkAction {
		if node.ChildCount() > 0 || !node.IsNamed() {
			return syntax.WalkContinue
		}
		if kind := node.Type(language); !strings.Contains(kind, "identifier") && kind != "constant" && kind != "name" && kind != "word" {
			return syntax.WalkContinue
		}
		word, line := string(data[node.StartByte():node.EndByte()]), int(node.StartPoint().Row)+1
		if told[fmt.Sprint(line, word)] {
			return syntax.WalkContinue
		}
		u := usage{Name: word, In: inside(line, word)}
		if !used[u] {
			used[u] = true
			u.Line = line
			o.Uses = append(o.Uses, u)
		}
		return syntax.WalkContinue
	})
	return o
}

// Uses is who uses the changed files, found by reading the project's text and
// by asking the language server installed for them. Finding nobody is not
// proof that nobody uses them.
type Uses struct {
	Direct  []string
	Further []string // name one of those, or one that does
	Unread  []string // could not be read, so nothing is known of them
	Callers []Caller // seen by a language server, those of the changed files first
	Stands  []string // what the changed files use themselves
	Notes   []string // where a language server could not look
}

// UsedBy reads the project's files and reports which of them name the changed
// ones: by path, by an import, by a name declared beside them, or by a type
// called as its file, or by using a name in its code that no other file of the
// project declares. A changed file counts as a user of another one, so a
// longer list never finds fewer. skip leaves files out as users. A language
// server only adds to it: one that names nobody takes nobody away.
func (p *Project) UsedBy(ctx context.Context, changed []string, skip func(string) bool) (Uses, error) {
	files, err := p.projectFiles(ctx, "")
	if err != nil {
		return Uses{}, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return Uses{}, err
	}
	defer root.Close()
	bare := func(name string) string { return strings.TrimSuffix(name, path.Ext(name)) }
	names, folders, types := map[string][]string{}, map[string][]string{}, map[string][]string{}
	for _, f := range files {
		base := path.Base(f)
		names[base] = append(names[base], f)
		if stem := bare(base); stem != base && stem != "" {
			names[stem] = append(names[stem], f)
			if stem[0] >= 'A' && stem[0] <= 'Z' && len(stem) > 3 {
				types[stem] = append(types[stem], f)
			}
		}
		if dir := path.Dir(f); dir != "." {
			folders[path.Base(dir)] = append(folders[path.Base(dir)], f)
		}
	}
	var uses Uses
	texts, owners := map[string]string{}, map[string][]string{}
	limit := maxFileBytes()
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return Uses{}, err
		}
		if isSecret(f) || p.linksToPrivate(f) || writtenDoc(f) {
			continue
		}
		info, err := root.Stat(f)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > limit {
			if textFile(root, f) {
				uses.Unread = append(uses.Unread, f)
			}
			continue
		}
		data, err := root.ReadFile(f)
		if err != nil {
			uses.Unread = append(uses.Unread, f)
			continue
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue
		}
		texts[f] = string(data)
		for _, found := range declared.FindAllStringSubmatch(texts[f], -1) {
			if name := found[1]; name != "main" && name != "init" {
				owners[path.Dir(f)+"\x00"+path.Ext(f)+"\x00"+name] = append(owners[path.Dir(f)+"\x00"+path.Ext(f)+"\x00"+name], f)
			}
		}
	}
	users, stands := map[string]map[string]bool{}, map[string]bool{}
	link := func(target, user string) {
		if users[target] == nil {
			users[target] = map[string]bool{}
		}
		users[target][user] = true
		if slices.Contains(changed, user) && !slices.Contains(changed, target) {
			stands[target] = true
		}
	}
	named := func(user, text string) map[string]bool {
		targets := map[string]bool{}
		link := func(target string) {
			if target != user {
				targets[target] = true
			}
		}
		dir, ext := path.Dir(user), path.Ext(user)
		for _, token := range pathMark.FindAllString(text, -1) {
			plain := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(token, "@/")), "/")
			spots := []string{plain}
			if strings.HasPrefix(token, ".") {
				spots = append(spots, path.Join(dir, token))
			}
			for _, spot := range spots {
				last := path.Base(spot)
				for _, f := range names[last] {
					whole := ends(f, spot)
					// Without its ending a name counts only as a path.
					if whole || strings.Contains(token, "/") && ends(bare(f), spot) {
						link(f)
					}
				}
				if strings.Contains(token, "/") {
					for _, f := range folders[last] {
						if in := path.Dir(f); ends(spot, in) && (path.Ext(f) == ext || in == spot) && in != dir {
							link(f)
						}
					}
				}
			}
		}
		for _, line := range strings.Split(text, "\n") {
			if importLine.MatchString(line) {
				for _, word := range wordMark.FindAllString(line, -1) {
					for _, f := range names[word] {
						if path.Ext(f) == ext {
							link(f)
						}
					}
				}
			}
		}
		for _, word := range wordMark.FindAllString(text, -1) {
			for _, f := range types[word] {
				if path.Ext(f) == ext {
					link(f)
				}
			}
			if in := owners[dir+"\x00"+ext+"\x00"+word]; !slices.Contains(in, user) {
				for _, f := range in {
					link(f)
				}
			}
		}
		return targets
	}
	var reading sync.WaitGroup
	var hold sync.Mutex
	turns := make(chan struct{}, runtime.GOMAXPROCS(0))
	for user, text := range texts {
		reading.Add(1)
		turns <- struct{}{}
		go func() {
			defer func() { <-turns; reading.Done() }()
			if ctx.Err() != nil {
				return
			}
			targets := named(user, text)
			hold.Lock()
			defer hold.Unlock()
			for target := range targets {
				link(target, user)
			}
		}()
	}
	reading.Wait()
	if err := ctx.Err(); err != nil {
		return Uses{}, err
	}
	read, err := p.structure(ctx, files)
	if err != nil {
		return Uses{}, err
	}
	declares := declaredBy(read)
	for user, o := range read {
		for _, u := range o.Uses {
			if in := declares[path.Ext(user)+"\x00"+u.Name]; len(in) == 1 && in[0] != user && len(u.Name) > 3 && !importsByPath(user) {
				link(in[0], user)
			}
		}
	}
	// reached is everyone who names a changed file, then who names those.
	reached := func() (direct, further []string) {
		seen := map[string]bool{}
		next := slices.Clone(changed)
		for step := 0; len(next) > 0; step++ {
			var found []string
			for _, f := range next {
				for user := range users[f] {
					if !seen[user] && !skip(user) {
						seen[user] = true
						found = append(found, user)
					}
				}
			}
			slices.Sort(found)
			if step == 0 {
				direct = found
			} else {
				further = append(further, found...)
			}
			next = found
		}
		return direct, further
	}
	direct, further := reached()
	near := slices.Concat(direct, further)
	uses.Callers, uses.Notes = p.callers(ctx, changed, near, files, texts, skip)
	uses.Callers = append(uses.Callers, callersRead(changed, uses.Callers, read, users, declares, skip)...)
	if errors.Is(ctx.Err(), context.Canceled) {
		return Uses{}, ctx.Err()
	}
	for _, c := range uses.Callers {
		link(c.Of, c.File)
	}
	for f := range stands {
		uses.Stands = append(uses.Stands, f)
	}
	slices.Sort(uses.Stands)
	uses.Direct, uses.Further = reached()
	slices.Sort(uses.Further)
	return uses, nil
}

// importsByPath reports a language where using another file takes a line that
// names it, so the same name elsewhere is another thing.
func importsByPath(name string) bool {
	switch path.Ext(name) {
	case ".py", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts", ".dart", ".vue", ".svelte":
		return true
	}
	return false
}

// declaredBy is, for each kind of file and name, the files that declare it at
// their top.
func declaredBy(read map[string]*outline) map[string][]string {
	by := map[string][]string{}
	for name, o := range read {
		for _, d := range o.Declares {
			key := path.Ext(name) + "\x00" + d.Name
			if d.In == "" && !slices.Contains(by[key], name) {
				by[key] = append(by[key], name)
			}
		}
	}
	return by
}

// callersRead follows, in the syntax trees, who uses what the changed files
// declare and who uses those, for the files no language server answered for.
// A tree knows a name, not which of two things with that name is meant: one
// that many files declare is left to the list of files.
func callersRead(changed []string, seen []Caller, read map[string]*outline, users map[string]map[string]bool, declares map[string][]string, skip func(string) bool) (found []Caller) {
	// of is the type a member stands in: a member's name says little by
	// itself, so it counts only where that type is used too.
	type point struct{ file, name, of string }
	var next []point
	asked := map[point]bool{}
	add := func(at point) {
		if at.name != "" && !asked[at] {
			asked[at] = true
			next = append(next, at)
		}
	}
	for _, name := range changed {
		if o := read[name]; o != nil && !slices.ContainsFunc(seen, func(c Caller) bool { return c.Of == name }) {
			for _, d := range o.Declares {
				if d.In == "" {
					add(point{name, d.Name, ""})
				}
			}
			for _, d := range o.Declares {
				if d.In != "" && d.Kind != "value" {
					add(point{name, d.Name, d.In})
				}
			}
		}
	}
	first := len(next)
	told := map[string]bool{}
	for i := 0; i < len(next) && i < first+followed; i++ {
		at := next[i]
		if len(declares[path.Ext(at.file)+"\x00"+at.name]) > 2 {
			continue
		}
		for _, user := range append(sortedNames(users[at.file]), at.file) {
			o := read[user]
			if o == nil || skip(user) || user != at.file && slices.ContainsFunc(o.Declares, func(d declaration) bool { return d.In == "" && d.Name == at.name }) {
				continue
			}
			if at.of != "" && user != at.file && !slices.ContainsFunc(o.Uses, func(u usage) bool { return u.Name == at.of }) {
				continue
			}
			for _, u := range o.Uses {
				if u.Name != at.name || user == at.file && u.In == at.name {
					continue
				}
				add(point{user, u.In, ""})
				c := Caller{File: user, Line: u.Line, In: u.In, Uses: at.name, Of: at.file, Read: true}
				if key := fmt.Sprint(c.File, "\x00", c.In, "\x00", c.Uses, "\x00", c.Of); user != at.file && !told[key] {
					told[key] = true
					found = append(found, c)
				}
			}
		}
	}
	return withoutImports(found)
}

// projectMap says what is declared where, the files most others use first.
// For one name or file it says who uses it and what it uses itself.
func (p *Project) projectMap(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var args struct{ Filter string }
	if err := json.Unmarshal(raw, &args); err != nil {
		return agent.ToolResult{}, err
	}
	files, err := p.projectFiles(ctx, "")
	if errors.Is(err, ErrNoProject) {
		return agent.ToolResult{Content: err.Error(), IsError: true}, nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	read, err := p.structure(ctx, files)
	if err != nil {
		return agent.ToolResult{}, err
	}
	filter := strings.TrimSpace(args.Filter)
	declares := declaredBy(read)
	usedIn := map[string]map[string]bool{}
	for user, o := range read {
		for _, u := range o.Uses {
			in := declares[path.Ext(user)+"\x00"+u.Name]
			if len(in) > 2 {
				continue // a name many files declare says nothing of which is meant
			}
			for _, in := range in {
				if in != user {
					if usedIn[in] == nil {
						usedIn[in] = map[string]bool{}
					}
					usedIn[in][user] = true
				}
			}
		}
	}
	order := sortedNames(read)
	slices.SortStableFunc(order, func(a, b string) int { return cmp.Compare(len(usedIn[b]), len(usedIn[a])) })
	var out []string
	size, whole := 0, true
	say := func(line string) bool {
		if size += len(line) + 1; len(out) >= Limits.SearchMatches || size > Limits.SearchKB<<10 {
			whole = false
			return false
		}
		out = append(out, line)
		return true
	}
	low := strings.ToLower(filter)
	named := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(filter, "./")), "/")
	var asked []string
	for _, name := range order {
		if filter != "" && ends(name, named) {
			asked = append(asked, name)
		}
	}
	exact := 0 // the declarations with this very name
	for _, name := range order {
		o, headed := read[name], false
		for _, d := range o.Declares {
			if filter == "" && d.Kind == "value" || filter != "" && !slices.Contains(asked, name) && !strings.Contains(strings.ToLower(d.Text), low) {
				continue
			}
			if filter == "" && !headed && len(usedIn[name]) > 0 {
				headed = true
				if !say(fmt.Sprintf("%s: %d files use its names", name, len(usedIn[name]))) {
					break
				}
			}
			if d.Name == filter {
				exact++
			}
			if !say(fmt.Sprintf("%s:%d:%s", name, d.Line, d.Text)) {
				break
			}
		}
	}
	if len(out) == 0 {
		return agent.ToolResult{Content: "No declaration found. search_files finds any words."}, nil
	}
	if !whole {
		out = append(out, "[Size budget reached. Narrow the filter for more results.]")
	}
	if exact > 0 {
		var by []string
		for _, user := range order {
			for _, u := range read[user].Uses {
				if u.Name == filter {
					by = append(by, Caller{File: user, Line: u.Line, In: u.In, Uses: u.Name}.String())
				}
			}
		}
		head := "Used by, found by its name"
		if exact > 1 {
			head += fmt.Sprintf(" (%d things have it, and a name does not tell which)", exact)
		}
		out = append(out, listed(head, by))
	}
	if len(asked) == 1 {
		var stands []string
		for file, users := range usedIn {
			if users[asked[0]] {
				stands = append(stands, file)
			}
		}
		slices.Sort(stands)
		out = append(out, listed("Used by, found by the names it declares", sortedNames(usedIn[asked[0]])), listed("It uses", stands))
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
}

// listed is a heading with its lines. An empty list is said to be a search,
// never a proof.
func listed(head string, lines []string) string {
	if len(lines) == 0 {
		return head + ": none found. A use made by name while the program runs is not seen."
	}
	more := ""
	if len(lines) > 40 {
		lines, more = lines[:40], fmt.Sprintf("\n- and %d more", len(lines)-40)
	}
	return head + ":\n- " + strings.Join(lines, "\n- ") + more
}

// textFile reads the start of a file too large to read whole.
func textFile(root *os.Root, name string) bool {
	file, err := root.Open(name)
	if err != nil {
		return true
	}
	defer file.Close()
	start := make([]byte, 512)
	n, _ := file.Read(start)
	return bytes.IndexByte(start[:n], 0) < 0
}

// ends reports whether name is tail, or lies under some folder as tail.
func ends(name, tail string) bool { return name == tail || strings.HasSuffix(name, "/"+tail) }

// writtenDoc is a text for people: naming a file there does not use it.
func writtenDoc(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".rst", ".adoc", ".txt":
		return true
	}
	return false
}
