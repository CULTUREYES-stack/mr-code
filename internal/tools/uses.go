package tools

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
)

var (
	wordMark   = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	pathMark   = regexp.MustCompile(`[A-Za-z0-9_@.~\-]*[./][A-Za-z0-9_@./\-]*[A-Za-z0-9_]`)
	importLine = regexp.MustCompile(`^\s*(?:import|from|use|using|require|require_relative|include|#include|source|load)\b|\brequire\(|\bimport\(`)
	declared   = regexp.MustCompile(`(?m)^(?:(?:export|default|pub|public|static|async|final|abstract|open|internal)\s+)*(?:func|def|class|function|const|let|var|type|interface|struct|enum|trait|fn|protocol|object)\s+(?:\([^)\n]*\)\s*)?([A-Za-z_][A-Za-z0-9_]{2,})`)
)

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
// called as its file. A changed file counts as a user of another one, so a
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
