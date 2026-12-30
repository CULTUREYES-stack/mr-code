package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// What must never ship is looked for in what does: each file a release hands
// over is opened, maps and archives included, and searched for the content
// and the names of the files the plan or the owner keeps private.

const shippedFileMax = 64 << 20

var (
	quotedText = regexp.MustCompile("\"([^\"\\n]{12,})\"|'([^'\\n]{12,})'|`([^`]{12,})`")
	inlineData = regexp.MustCompile(`base64,([A-Za-z0-9+/=]{40,})`)
)

// PrivateFiles are the project's files that names (files, folders, patterns)
// or .mrcodeignore keep private, and the protected ones. What an environment
// file holds is StrayKeys' to find: some of it is public on purpose.
func (p *Project) PrivateFiles(names []string) []string {
	var out []string
	_ = filepath.WalkDir(p.Root, func(full string, d os.DirEntry, err error) error {
		if err != nil || full == p.Root {
			return nil
		}
		if d.IsDir() {
			if skippedDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(p.Root, full)
		rel = filepath.ToSlash(rel)
		if d.Type().IsRegular() && (NamedBy(names, rel) || p.Private(rel) && !strings.HasPrefix(d.Name(), ".env")) {
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// NamedBy reports a path that a list of files, folders and patterns names.
func NamedBy(names []string, rel string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		name = strings.TrimSuffix(strings.TrimPrefix(filepath.ToSlash(name), "./"), "/")
		return name != "" && (underDir(rel, name) || globPath(name, rel))
	})
}

// Holds reports whether a folder has a file that name (a file, folder or
// pattern) covers.
func Holds(dir, name string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(full string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, full)
		if found = NamedBy([]string{name}, filepath.ToSlash(rel)); found {
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// phrases are the pieces of a text worth looking for: what it holds in quotes,
// and its lines.
func phrases(text string) (quoted, lines []string) {
	var out []string
	add := func(s string) {
		if s = strings.TrimSpace(s); len(s) >= 12 && strings.ContainsFunc(s, unicode.IsLetter) {
			out = append(out, s)
		}
	}
	for _, m := range quotedText.FindAllStringSubmatch(text, -1) {
		for _, line := range strings.Split(m[1]+m[2]+m[3], "\n") {
			add(line)
		}
	}
	slices.Sort(out)
	quoted, out = slices.Compact(out), nil
	for _, line := range strings.Split(text, "\n") {
		add(line)
	}
	slices.Sort(out)
	return quoted, slices.Compact(out)
}

// mostOf reports that the pieces found in what ships are a file itself, not only words the
// two share: most of its lines or, once packed small, most of its strings.
// shortcut: a file with fewer than 5 of either is not judged by them, use a
// parser when one is missed.
func mostOf(found, quoted, lines []string) bool {
	most := func(of []string) bool {
		n := 0
		for _, s := range of {
			if slices.Contains(found, s) {
				n++
			}
		}
		return n >= 5 && n*4 >= len(of)*3
	}
	return most(quoted) || most(lines)
}

// opened are the texts a shipped file holds: itself, what an archive packs,
// and data written inline, such as a source map. Each is let go before the
// next is read. whole is false when a part could not be read, or not all of it.
func opened(data []byte, depth int, look func([]byte)) (whole bool) {
	look(data)
	if depth == 0 {
		return true
	}
	whole = true
	read := func(r io.Reader) {
		inner, err := io.ReadAll(io.LimitReader(r, shippedFileMax+1))
		if !opened(inner, depth-1, look) || err != nil || len(inner) > shippedFileMax {
			whole = false
		}
	}
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		if z, err := zip.NewReader(bytes.NewReader(data), int64(len(data))); err == nil {
			for _, f := range z.File {
				look([]byte(f.Name))
				if r, err := f.Open(); err == nil {
					read(r)
					r.Close()
				} else {
					whole = false
				}
			}
		} else {
			whole = false
		}
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		if z, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
			read(z)
		} else {
			whole = false
		}
	case len(data) > 262 && string(data[257:262]) == "ustar":
		for t := tar.NewReader(bytes.NewReader(data)); ; {
			h, err := t.Next()
			if err != nil {
				whole = whole && err == io.EOF
				break
			}
			look([]byte(h.Name))
			read(t)
		}
	}
	for _, m := range inlineData.FindAllSubmatch(data, -1) {
		if inner, err := base64.StdEncoding.DecodeString(string(m[1])); err == nil {
			whole = opened(inner, depth-1, look) && whole
		}
	}
	return whole
}

// Leaks are the shipped files under root that hold a private file's text or
// name, or one of marks, as "file: what". ships narrows what is handed over;
// without it, it is every folder a build is handed over in. A text that a
// file of the project or a library has openly too is no secret; doubtful
// names files that prove nothing, such as a test that looks for the leak: they
// quote what the page says, so such a private file ships when most of it does.
// unseen are the files it could not look into, or not whole.
func (p *Project) Leaks(ctx context.Context, root string, ships, private, marks []string, doubtful func(string) bool) (leaks, unseen []string, err error) {
	type secret struct{ file, text string }
	var secrets []secret
	machinery := map[string][2][]string{}
	for _, rel := range private {
		data, err := os.ReadFile(filepath.Join(p.Root, filepath.FromSlash(rel)))
		if err != nil || len(data) > shippedFileMax {
			unseen = append(unseen, rel)
			continue
		}
		quoted, lines := phrases(string(data))
		if doubtful != nil && doubtful(rel) {
			machinery[rel] = [2][]string{quoted, lines}
		}
		for _, phrase := range append(quoted, lines...) {
			secrets = append(secrets, secret{rel, phrase})
		}
	}
	type hit struct{ shipped, file string }
	found := map[hit][]string{}
	sure := map[hit]bool{}
	err = filepath.WalkDir(root, func(full string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(root, full)
		rel = filepath.ToSlash(rel)
		if err != nil {
			unseen = append(unseen, rel)
			return nil
		}
		if d.IsDir() {
			if slices.Contains(linkedDirs, d.Name()) || d.Name() == ".git" || d.Name() == ".mrcode" {
				return filepath.SkipDir
			}
			return nil
		}
		if len(ships) > 0 && !NamedBy(ships, rel) || len(ships) == 0 && !shippedDir.MatchString(rel) {
			return nil
		}
		if slices.Contains(private, rel) {
			sure[hit{rel, "the text of " + rel}] = true
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > shippedFileMax {
			unseen = append(unseen, rel)
			return nil
		}
		data, err := os.ReadFile(full)
		if err != nil {
			unseen = append(unseen, rel)
			return nil
		}
		if !opened(data, 3, func(text []byte) {
			for _, name := range private {
				if strings.Contains(name, "/") && bytes.Contains(text, []byte(name)) {
					sure[hit{rel, "the name of " + name}] = true
				}
			}
			for _, mark := range marks {
				if bytes.Contains(text, []byte(mark)) {
					sure[hit{rel, mark}] = true
				}
			}
			for _, s := range secrets {
				escaped, _ := json.Marshal(s.text)
				if bytes.Contains(text, []byte(s.text)) || bytes.Contains(text, escaped[1:len(escaped)-1]) {
					at := hit{rel, s.file}
					found[at] = append(found[at], s.text)
				}
			}
		}) {
			unseen = append(unseen, rel)
		}
		return nil
	})
	if err != nil {
		return nil, unseen, err
	}
	if len(found) > 0 {
		open := p.openTexts(ctx, private, ships, doubtful)
		for at, texts := range found {
			if parts, ok := machinery[at.file]; ok {
				if mostOf(texts, parts[0], parts[1]) {
					sure[hit{at.shipped, "the text of " + at.file}] = true
				}
				continue
			}
			if slices.ContainsFunc(texts, func(text string) bool { return !open(text) }) {
				sure[hit{at.shipped, "the text of " + at.file}] = true
			}
		}
	}
	var out []string
	for at := range sure {
		out = append(out, at.shipped+": "+at.file)
	}
	slices.Sort(out)
	return out, unseen, ctx.Err()
}

// openTexts answers whether a text is openly in the project or a library.
func (p *Project) openTexts(ctx context.Context, private, ships []string, doubtful func(string) bool) func(string) bool {
	var texts [][]byte
	_ = filepath.WalkDir(p.Root, func(full string, d os.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(p.Root, full)
		rel = filepath.ToSlash(rel)
		library := slices.ContainsFunc(strings.Split(rel, "/"), func(part string) bool { return slices.Contains(linkedDirs, part) })
		if d.IsDir() {
			if !library && (skippedDir(d.Name()) || rel == ".mrcode") {
				return filepath.SkipDir
			}
			return nil
		}
		// The plan's own record names what is private so checks can look for it.
		if !d.Type().IsRegular() || rel == OwnRules || slices.Contains(private, rel) || !library && (NamedBy(ships, rel) || shippedDir.MatchString(rel) || doubtful != nil && doubtful(rel)) {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Size() <= 4<<20 {
			if data, err := os.ReadFile(full); err == nil && !bytes.Contains(data[:min(len(data), 8000)], []byte{0}) {
				texts = append(texts, data)
			}
		}
		return nil
	})
	return func(text string) bool {
		// A private list names public files too; such a name is no secret.
		if rel := path.Clean(strings.Trim(text, " \"'`,;")); filepath.IsLocal(rel) && !NamedBy(private, rel) {
			if info, err := os.Stat(filepath.Join(p.Root, filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
				return true
			}
		}
		return slices.ContainsFunc(texts, func(data []byte) bool { return bytes.Contains(data, []byte(text)) })
	}
}
