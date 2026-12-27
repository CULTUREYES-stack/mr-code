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
	Local    map[string]bool // names that are only this file's own local ones
	Plain    bool            // no tree could be read: patterns say what it declares, and any word in it counts as used
}

// fileStamp tells one state of a file from the next.
type fileStamp struct{ size, date, changed int64 }

func stampOf(info os.FileInfo) fileStamp {
	return fileStamp{info.Size(), info.ModTime().UnixNano(), changedAt(info)}
}

// outlines keeps each file's reading while the project is open, and only
// while the file stays as it was. It is never written down.
type outlines struct {
	mu        sync.Mutex
	of        map[string]*outline
	parts     map[string]fileParts
	libraries map[string]*Project // installed libraries read in this session, by folder
	behind    atomic.Bool
}

// largestTree is the largest file read as a tree, slowestTree the longest one
// may take; past these the patterns say what it declares.
const (
	largestTree = 1 << 20
	slowestTree = 2 * time.Second
	widestError = 1000
)

// binder is a node that gives a name its value: a parameter or a local one.
var binder = regexp.MustCompile(`parameter|declarator|variable_def|variable_decl|property_decl|let_decl|short_var_decl|^declaration$`)

// blockKind is a node a local name lives in.
var blockKind = regexp.MustCompile(`block|body|compound|^statements$|^statement_list$`)

// HasCopyleft reports a build that kept the grammars a release leaves out.
func HasCopyleft() bool { return grammars.DetectLanguage("a.nim") != nil }

// eachFile runs do on every file that may be read, several at once, with its
// text. A private file is never opened. left is how many it had no time for.
func (p *Project) eachFile(ctx context.Context, root *os.Root, files []string, do func(name string, data []byte, stamp fileStamp)) (left int, err error) {
	var reading sync.WaitGroup
	var short atomic.Int64
	turns := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i, name := range files {
		if ctx.Err() != nil {
			left = len(files) - i
			break
		}
		if isSecret(name) || p.linksToPrivate(name) {
			continue
		}
		reading.Add(1)
		turns <- struct{}{}
		go func() {
			defer func() { <-turns; reading.Done() }()
			if ctx.Err() != nil {
				short.Add(1)
				return
			}
			info, err := root.Stat(name)
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes() {
				return
			}
			if data, err := root.ReadFile(name); err == nil && bytes.IndexByte(data, 0) < 0 {
				do(name, data, stampOf(info))
			}
			if ctx.Err() != nil {
				short.Add(1) // it may have been cut short
			}
		}()
	}
	reading.Wait()
	return left + int(short.Load()), ctx.Err()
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
	_, err = p.eachFile(ctx, root, slices.DeleteFunc(slices.Clone(files), notCode), func(name string, data []byte, stamp fileStamp) {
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
	told := map[string]bool{}
	declare := func(d declaration) {
		if key := fmt.Sprint(d.Line, d.Name); d.Name != "" && !told[key] {
			told[key] = true
			d.Text = strings.TrimSpace(lines[min(max(d.Line, 1), len(lines))-1])
			if len(d.Text) > 160 {
				d.Text = strings.ToValidUTF8(d.Text[:160], "") + " …"
			}
			o.Declares = append(o.Declares, d)
		}
	}
	marks := patternMarks(data)
	plain := func() {
		o.Plain, o.Declares, o.Uses = true, nil, nil
		clear(told)
		for _, m := range marks {
			declare(declaration{Name: string(data[m.from:m.to]), Kind: m.kind, Line: m.line, End: m.line})
		}
		seen := map[string]bool{}
		for i, line := range lines {
			for _, word := range wordMark.FindAllString(line, -1) {
				if !seen[word] && !told[fmt.Sprint(i+1, word)] {
					seen[word] = true
					o.Uses = append(o.Uses, usage{Name: word, Line: i + 1})
				}
			}
		}
	}
	defer func() {
		if failed := recover(); failed != nil {
			plain()
		}
	}()
	entry := grammars.DetectLanguage(path.Base(name))
	if entry == nil || len(data) > largestTree {
		plain()
		return o
	}
	ctx, stop := context.WithTimeout(ctx, slowestTree)
	defer stop()
	tree, err := entry.ParseContext(ctx, data)
	if err != nil || tree == nil || ctx.Err() != nil {
		plain()
		return o
	}
	defer tree.Release()
	language, top := entry.Language(), tree.RootNode()
	// One walk finds the names the code uses, and for each mark whether it is
	// code and where it ends. What the language's own list leaves out, such as a
	// type given another name, the patterns still find.
	type step struct {
		row, end uint32
		from, to int
		kind     string
	}
	type word struct {
		usage
		at            int
		bound, member bool // it gets its value here; it stands after a dot
	}
	// span is where in the text a local name is meant and no other.
	type span struct{ from, to int }
	spans := map[string][]span{}
	var way []step
	var words []word
	// typed is a language whose tree marks types, so what stands beside a type
	// there is a name; without it a name is told by what follows it.
	_, typed := language.SymbolByName("type_identifier")
	steps, broken := 0, false
	syntax.Walk(top, func(node *syntax.Node, depth int) syntax.WalkAction {
		// A tree that is one wide error says nothing, and is slow to walk.
		broken = node.IsError() && node.ChildCount() > widestError
		if steps++; broken || steps%1024 == 0 && ctx.Err() != nil {
			return syntax.WalkStop
		}
		way = append(way[:min(depth, len(way))], step{node.StartPoint().Row, node.EndPoint().Row, int(node.StartByte()), int(node.EndByte()), node.Type(language)})
		if !node.IsNamed() {
			return syntax.WalkContinue
		}
		from, to, kind := int(node.StartByte()), int(node.EndByte()), way[len(way)-1].kind
		quoted := strings.Contains(kind, "comment") || strings.Contains(kind, "string")
		if quoted || node.ChildCount() == 0 {
			end := way[len(way)-1].end
			for up := len(way) - 2; up > 0 && way[up].row == way[len(way)-1].row; up-- {
				end = way[up].end
			}
			first, _ := slices.BinarySearchFunc(marks, from, func(m mark, at int) int { return cmp.Compare(m.from, at) })
			for i := first; i < len(marks) && marks[i].to <= to; i++ {
				marks[i].quoted, marks[i].end = quoted, int(end)+1
			}
		}
		if node.ChildCount() == 0 && (strings.Contains(kind, "identifier") || strings.HasSuffix(kind, "_name") || kind == "constant" || kind == "name" || kind == "word") {
			w := word{usage: usage{Name: string(data[from:to]), Line: int(node.StartPoint().Row) + 1}, at: from}
			w.member = from > 0 && data[from-1] == '.'
			// It gets its value here when it stands alone, before any = or
			// type, right in a node that gives one.
			next := bytes.TrimLeft(data[to:min(to+40, len(data))], " \t")
			at := -1
			for up := len(way) - 2; up >= max(0, len(way)-4) && !strings.Contains(kind, "type"); up-- {
				if binder.MatchString(way[up].kind) {
					at = up
					break
				}
				if strings.Contains(way[up].kind, "type") || strings.Contains(way[up].kind, "argument") || strings.Contains(way[up].kind, "generic") {
					break
				}
			}
			if at >= 0 && (len(next) == 0 || bytes.IndexByte([]byte(",);=:|]}\r\n"), next[0]) >= 0 || typed && bytes.IndexByte([]byte("(.<"), next[0]) < 0) && !bytes.ContainsAny(data[way[at].from:from], "=:") {
				given := strings.Contains(way[at].kind, "parameter")
				up := at
				for up > 0 && (given && (strings.Contains(way[up].kind, "parameter") || strings.Contains(way[up].kind, "declarator")) || !given && !blockKind.MatchString(way[up].kind)) {
					up--
				}
				if up > 0 {
					w.bound = true
					// The value itself is still read with what the name meant before.
					whole := at
					for whole > up+1 && binder.MatchString(way[whole-1].kind) {
						whole--
					}
					start := way[whole].to
					if given {
						start = way[up].from
					}
					spans[w.Name] = append(spans[w.Name], span{start, way[up].to})
				}
			}
			words = append(words, w)
		}
		return syntax.WalkContinue
	})
	if broken || ctx.Err() != nil {
		plain()
		return o
	}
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
	for _, m := range marks {
		if !m.quoted {
			declare(declaration{Name: string(data[m.from:m.to]), Kind: m.kind, Line: m.line, End: max(m.end, m.line)})
		}
	}
	slices.SortStableFunc(o.Declares, func(a, b declaration) int { return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(b.End, a.End)) })
	inside := o.places(len(lines))
	for _, all := range spans {
		slices.SortFunc(all, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	}
	// Words come in order, so each span is met once.
	met, until := map[string]int{}, map[string]int{}
	used, real := map[usage]bool{}, map[string]bool{}
	o.Local = map[string]bool{}
	slices.SortFunc(words, func(a, b word) int { return cmp.Compare(a.at, b.at) })
	for _, w := range words {
		for all := spans[w.Name]; met[w.Name] < len(all) && all[met[w.Name]].from <= w.at; met[w.Name]++ {
			until[w.Name] = max(until[w.Name], all[met[w.Name]].to)
		}
		if !w.member && (w.bound || w.at < until[w.Name]) {
			o.Local[w.Name] = true
			continue
		}
		real[w.Name] = true
		w.In = inside(w.Line, w.Name)
		if at := (usage{Name: w.Name, In: w.In}); !used[at] && !told[fmt.Sprint(w.Line, w.Name)] {
			used[at] = true
			o.Uses = append(o.Uses, w.usage)
		}
	}
	for name := range real {
		delete(o.Local, name)
	}
	return o
}

// mark is a declaration a pattern found, by its place in the text.
type mark struct {
	from, to, line, end int
	kind                string
	quoted              bool
}

// patternMarks finds what the patterns call a declaration, in order.
func patternMarks(data []byte) (marks []mark) {
	for _, m := range declaredIn.FindAllSubmatchIndex(data, -1) {
		marks = append(marks, mark{from: m[4], to: m[5], kind: string(data[m[2]:m[3]])})
	}
	for _, m := range declared.FindAllSubmatchIndex(data, -1) {
		marks = append(marks, mark{from: m[2], to: m[3], kind: "value"})
	}
	slices.SortStableFunc(marks, func(a, b mark) int { return cmp.Compare(a.from, b.from) })
	marks = slices.CompactFunc(marks, func(a, b mark) bool { return a.from == b.from })
	line, at := 1, 0
	for i := range marks {
		line += bytes.Count(data[at:marks[i].from], []byte("\n"))
		at, marks[i].line = marks[i].from, line
	}
	return marks
}

// receiver is the type a Go method belongs to, which its place does not show.
var receiver = regexp.MustCompile(`^func \((?:\w+ )?\*?(\w+)`)

// places says which declaration each one stands in, and answers the same for
// any name on a line. Lines are met once, in order.
func (o *outline) places(lines int) (inside func(line int, self string) string) {
	outer, here := make([]string, lines+2), make([][]declaration, lines+2)
	var open []declaration
	next := 0
	for line := 1; line <= lines; line++ {
		for len(open) > 0 && open[len(open)-1].End < line {
			open = open[:len(open)-1]
		}
		for i := len(open) - 1; i >= 0; i-- {
			if open[i].End >= line {
				outer[line] = open[i].Name
				break
			}
		}
		from := next
		for next < len(o.Declares) && o.Declares[next].Line <= line {
			d := &o.Declares[next]
			if d.In = outer[line]; d.In == "" {
				if of := receiver.FindStringSubmatch(d.Text); of != nil {
					d.In = of[1]
				}
			}
			if d.End > line {
				open = append(open, *d)
			}
			next++
		}
		here[line] = o.Declares[from:next]
	}
	return func(line int, self string) string {
		line = min(max(line, 1), lines)
		for i := len(here[line]) - 1; i >= 0; i-- {
			if d := here[line][i]; d.Name != self {
				return d.Name
			}
		}
		return outer[line]
	}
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
	// The trees may take half the time, so there is always an answer by name.
	half := ctx
	if end, ok := ctx.Deadline(); ok {
		var stop context.CancelFunc
		half, stop = context.WithTimeout(ctx, time.Until(end)/2)
		defer stop()
	}
	read, err := p.structure(half, files)
	if errors.Is(err, context.DeadlineExceeded) {
		uses.Notes = append(uses.Notes, "There was no time to read all the code as syntax trees, so more files can use it, and a file named here can mean another of the same name.")
	} else if err != nil {
		return Uses{}, err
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
		o := read[user]
		for _, word := range wordMark.FindAllString(text, -1) {
			for _, f := range types[word] {
				if path.Ext(f) == ext {
					link(f)
				}
			}
			if o != nil && o.Local[word] {
				continue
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
	// Out of time, what was found still counts; nothing found is not known.
	late := ctx.Err()
	if errors.Is(late, context.Canceled) {
		return Uses{}, late
	}
	if late != nil {
		uses.Notes = append(uses.Notes, "There was no time to look through every file, so more files can use it.")
	}
	declares := declaredBy(read)
	for user, o := range read {
		if o.Plain || importsByPath(user) {
			continue
		}
		own := map[string]bool{}
		for _, d := range o.Declares {
			own[d.Name] = true
		}
		for _, u := range o.Uses {
			if in := declares[path.Ext(user)+"\x00"+u.Name]; len(in) == 1 && in[0] != user && len(u.Name) > 3 && !own[u.Name] {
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
	seen, notes := p.callers(ctx, changed, near, files, texts, skip)
	uses.Callers, uses.Notes = seen, append(uses.Notes, notes...)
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
	if late != nil && len(uses.Direct) == 0 {
		return Uses{}, late
	}
	return uses, nil
}

// importsByPath reports a language where using another file takes a line that
// names it, so the same name elsewhere is another thing.
func importsByPath(name string) bool {
	switch path.Ext(name) {
	case ".go", ".rs", ".py", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts", ".dart", ".vue", ".svelte":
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
	// by is each file's uses of a name, so that a name is not looked for in
	// every line again.
	by := map[string]map[string][]usage{}
	usesOf := func(user, name string) []usage {
		if by[user] == nil {
			by[user] = map[string][]usage{}
			for _, u := range read[user].Uses {
				by[user][u.Name] = append(by[user][u.Name], u)
			}
		}
		return by[user][name]
	}
	first := len(next)
	told := map[string]bool{}
	for i := 0; i < len(next) && i < first+followed && len(found) < mostCallers; i++ {
		at := next[i]
		if len(declares[path.Ext(at.file)+"\x00"+at.name]) > 2 {
			continue
		}
		for _, user := range append(sortedNames(users[at.file]), at.file) {
			o := read[user]
			if o == nil || skip(user) || user != at.file && slices.ContainsFunc(o.Declares, func(d declaration) bool { return d.In == "" && d.Name == at.name }) {
				continue
			}
			if at.of != "" && user != at.file && len(usesOf(user, at.of)) == 0 {
				continue
			}
			for _, u := range usesOf(user, at.name) {
				if user == at.file && u.In == at.name {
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

// mostCallers is where following names stops: past it a list helps nobody.
const mostCallers = 2000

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
		o, headed, last := read[name], false, 0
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
			if d.Line == last {
				continue // two names on one line: the line says both
			}
			if last = d.Line; !say(fmt.Sprintf("%s:%d:%s", name, d.Line, d.Text)) {
				break
			}
		}
	}
	if len(out) == 0 && len(asked) == 0 {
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
	} else if len(asked) > 1 {
		slices.Sort(asked)
		out = append(out, "Who uses it, and what it uses, is said for one file. These have this name: "+fewOf(asked))
	}
	if large := p.unreadFiles(files); len(large) > 0 {
		out = append(out, "Too large to read, so what they declare and use is not known: "+fewOf(large))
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

// unreadFiles are the texts too large to read whole.
func (p *Project) unreadFiles(files []string) (large []string) {
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return nil
	}
	defer root.Close()
	for _, name := range files {
		if notCode(name) || isSecret(name) || p.linksToPrivate(name) {
			continue
		}
		if info, err := root.Stat(name); err == nil && info.Mode().IsRegular() && info.Size() > maxFileBytes() && textFile(root, name) {
			large = append(large, name)
		}
	}
	return large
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

// notCode is a text for people or plain data: it declares nothing.
func notCode(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".json", ".yaml", ".yml", ".toml", ".xml", ".svg", ".csv", ".lock":
		return true
	}
	return writtenDoc(name)
}
