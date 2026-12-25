package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Project facts: what is already on disk, each with its file. The software
// gives no label; Main reads these facts and says what kind of project it is,
// and the owner can correct that on the card.

// projectKinds are the words for what kind of project this is.
var projectKinds = []string{"app", "service", "data", "calculation", "ML", "library", "mixed"}

// errOwnerSetKind says the owner's correction stands and Main must ask them.
var errOwnerSetKind = errors.New("the owner set the project kind; ask them if it should change")

// visualKind reports whether people meet screens in this kind of project.
func visualKind(kind string) bool {
	return kind == "app" || kind == "mixed"
}

// validKind reports whether word is one of the project kinds.
func validKind(word string) bool {
	for _, k := range projectKinds {
		if strings.EqualFold(k, word) {
			return true
		}
	}
	return false
}

// nextKind is the kind after the current one, for the card's correction.
func nextKind(current string) string {
	for i, k := range projectKinds {
		if strings.EqualFold(k, current) {
			return projectKinds[(i+1)%len(projectKinds)]
		}
	}
	return projectKinds[0]
}

type projectFact struct {
	What  string
	Files []string
	Note  string
}

// fact rules: a file name or directory suffix names a build or a language,
// and a file extension names source. One table treats every project family
// the same way.
var (
	buildNames = map[string]string{
		"go.mod":             "Go module",
		"package.json":       "Node project",
		"pyproject.toml":     "Python project",
		"requirements.txt":   "Python project",
		"setup.py":           "Python project",
		"cargo.toml":         "Rust project",
		"pom.xml":            "Java build",
		"build.gradle":       "Java build",
		"build.gradle.kts":   "Java build",
		"cmakelists.txt":     "C/C++ build",
		"meson.build":        "C/C++ build",
		"makefile":           "Build file",
		"dockerfile":         "Service (container)",
		"docker-compose.yml": "Service (container)",
		"composer.json":      "PHP project",
		"gemfile":            "Ruby project",
		"package.swift":      "Swift package",
		"podfile":            "iOS project (CocoaPods)",
		"info.plist":         "iOS project",
	}
	buildSuffixes = []struct{ suffix, what string }{
		{".xcodeproj", "iOS project (Xcode)"},
		{".xcworkspace", "iOS project (Xcode)"},
		{".csproj", "C# project"},
		{".sln", "C# project"},
		{".fsproj", "F# project"},
		{".vbproj", "VB.NET project"},
		{".gemspec", "Ruby project"},
	}
	entryNames = map[string]string{
		"index.html": "Website", "index.htm": "Website",
		"main.c": "Entry point", "main.cpp": "Entry point", "main.cc": "Entry point",
		"main.cs": "Entry point", "main.java": "Entry point", "main.rb": "Entry point", "main.php": "Entry point",
		"main.go": "Entry point", "__main__.py": "Entry point", "app.py": "Entry point", "server.py": "Entry point",
		"index.js": "Entry point", "index.ts": "Entry point", "app.rb": "Entry point",
	}
	extKinds = map[string]string{
		".go": "Go source", ".py": "Python source", ".ts": "JavaScript source", ".tsx": "JavaScript source",
		".js": "JavaScript source", ".jsx": "JavaScript source", ".mjs": "JavaScript source",
		".rs": "Rust source", ".swift": "Swift source", ".m": "Objective-C source", ".mm": "Objective-C source",
		".cpp": "C++ source", ".cc": "C++ source", ".cxx": "C++ source", ".hpp": "C++ source", ".hh": "C++ source",
		".c": "C source", ".h": "C source",
		".cs": "C# source", ".php": "PHP source", ".rb": "Ruby source", ".java": "Java source", ".kt": "Kotlin source",
		".html": "Web pages", ".htm": "Web pages", ".css": "Styles", ".scss": "Styles",
		".csv": "Data files", ".parquet": "Data files", ".jsonl": "Data files", ".sqlite": "Data files", ".xlsx": "Data files",
		".ipynb": "Notebooks",
		".onnx":  "Model files", ".pt": "Model files", ".pth": "Model files", ".safetensors": "Model files", ".pkl": "Model files",
	}
	skipDirs = map[string]bool{
		".git": true, "node_modules": true, "vendor": true, ".venv": true, "venv": true, "__pycache__": true,
		"target": true, "dist": true, "build": true, ".mrcode": true, "pods": true, "deriveddata": true,
		".build": true, "out": true, "obj": true, "bin": true, ".next": true, ".idea": true,
	}
	factOrder = []string{
		"Go module", "Node project", "Python project", "Rust project", "Java build", "C/C++ build", "C# project",
		"iOS project (Xcode)", "iOS project", "iOS project (CocoaPods)", "Swift package", "PHP project", "Ruby project",
		"Service (container)", "Website", "Build file", "Entry point", "Go source", "Python source", "JavaScript source",
		"Rust source", "Swift source", "Objective-C source", "C++ source", "C source", "C# source", "PHP source",
		"Ruby source", "Java source", "Kotlin source", "Web pages", "Styles", "Tests", "Data files", "Notebooks", "Model files",
	}
)

// readProjectFacts reads the folder and returns what it holds, grouped, each
// group naming its files. Nothing is inferred beyond the file patterns. The
// top folder is always read whole first, so a marker such as go.mod is found
// even in a folder with many thousands of files below it.
func readProjectFacts(root string) []projectFact {
	if root == "" {
		return nil
	}
	groups := map[string][]string{}
	add := func(what, rel string) {
		for _, f := range groups[what] {
			if f == rel {
				return
			}
		}
		groups[what] = append(groups[what], rel)
	}
	note := func(rel, name string, isDir bool) {
		lower := strings.ToLower(name)
		if isDir {
			for _, b := range buildSuffixes {
				if strings.HasSuffix(lower, strings.ToLower(b.suffix)) {
					add(b.what, rel)
				}
			}
			return
		}
		if what, ok := buildNames[lower]; ok {
			add(what, rel)
		}
		for _, b := range buildSuffixes {
			if strings.HasSuffix(lower, strings.ToLower(b.suffix)) {
				add(b.what, rel)
			}
		}
		if what, ok := entryNames[lower]; ok {
			add(what, rel)
		}
		ext := strings.ToLower(filepath.Ext(lower))
		if what, ok := extKinds[ext]; ok {
			add(what, rel)
		}
		base := strings.TrimSuffix(lower, ext)
		if strings.HasSuffix(lower, "_test.go") || strings.HasSuffix(base, "_test") || strings.HasPrefix(base, "test_") ||
			strings.HasSuffix(base, ".test") || strings.Contains(lower, "_spec.") {
			add("Tests", rel)
		}
	}
	// Counters for files that match no rule and for a partial read; unread
	// names the places that held files the scan did not read.
	seen, other, partial := 0, 0, false
	var otherSamples, unread []string
	noteUnread := func(rel, why string) {
		for _, u := range unread {
			if u == rel+" ("+why+")" {
				return
			}
		}
		if len(unread) < 6 {
			unread = append(unread, rel+" ("+why+")")
		} else {
			unread[5] = "…"
		}
	}
	// The top folder is read whole, whatever lies below it.
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() && skipDirs[strings.ToLower(e.Name())] {
				noteUnread(e.Name(), "skipped folder")
				continue
			}
			before := totalFiles(groups)
			note(e.Name(), e.Name(), e.IsDir())
			if !e.IsDir() && totalFiles(groups) == before {
				other++
				if len(otherSamples) < 4 {
					otherSamples = append(otherSamples, e.Name())
				} else {
					otherSamples[3] = "…"
				}
			}
		}
	}
	// Walk what lies below the top folder. Every file that matches no rule is
	// still counted and named, so a folder that holds files is never "empty".
	// When the walk stops at its limit, the facts say the reading was partial.
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if seen >= 4000 {
			partial = true
			return filepath.SkipAll
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipDirs[strings.ToLower(name)] {
				noteUnread(rel, "skipped folder")
				return filepath.SkipDir
			}
			if strings.Count(rel, "/") >= 12 {
				noteUnread(rel, "deeper than 12 folders")
				return filepath.SkipDir
			}
			note(rel, name, true)
			return nil
		}
		if !strings.Contains(rel, "/") {
			return nil // the top folder was already read whole
		}
		seen++
		before := totalFiles(groups)
		note(rel, name, false)
		if totalFiles(groups) == before {
			other++
			if len(otherSamples) < 4 {
				otherSamples = append(otherSamples, rel)
			} else {
				otherSamples[3] = "…"
			}
		}
		return nil
	})
	if other > 0 {
		add(fmt.Sprintf("Other files (%d)", other), strings.Join(otherSamples, ", "))
	}
	if partial {
		add(fmt.Sprintf("Read partially (first %d files; more may exist)", seen), "")
	}
	var out []projectFact
	for _, what := range factOrder {
		files := groups[what]
		if len(files) == 0 {
			continue
		}
		if len(files) == 0 {
			out = append(out, projectFact{What: what})
			continue
		}
		sort.Strings(files)
		if len(files) > 4 {
			files = append(files[:4], "…")
		}
		out = append(out, projectFact{What: what, Files: files})
	}
	if files := groups[fmt.Sprintf("Other files (%d)", other)]; len(files) > 0 {
		out = append(out, projectFact{What: fmt.Sprintf("Other files (%d)", other), Files: strings.Split(files[0], ", ")})
	}
	if partial {
		out = append(out, projectFact{What: fmt.Sprintf("Read partially (first %d files; more may exist)", seen)})
	}
	if len(unread) > 0 {
		out = append(out, projectFact{What: "Not read", Files: unread})
	}
	return out
}

// totalFiles counts the files recorded so far across groups.
func totalFiles(groups map[string][]string) int {
	n := 0
	for _, files := range groups {
		n += len(files)
	}
	return n
}

// factsLine renders the facts as one plain line per group, for the card.
func factsLine(facts []projectFact) string {
	var parts []string
	for _, f := range facts {
		line := f.What
		if len(f.Files) > 0 {
			line += ": " + strings.Join(f.Files, ", ")
		}
		parts = append(parts, line)
	}
	return strings.Join(parts, " · ")
}

// projectKind is the kind Main decided (or the owner corrected), or "".
func (m *model) projectKind() string {
	kind := strings.TrimSpace(m.beginText("kind"))
	if validKind(kind) {
		return kind
	}
	return ""
}

// setProjectKind records the kind, who set it and why. The owner's correction
// stands: Main may not overwrite it and is told to ask the owner instead.
func (m *model) setProjectKind(kind, by, why string) error {
	if !validKind(kind) {
		return os.ErrInvalid
	}
	if by != "owner" && strings.TrimSpace(m.beginText("kind.by")) == "owner" {
		return errOwnerSetKind
	}
	for _, k := range projectKinds {
		if strings.EqualFold(k, kind) {
			kind = k
		}
	}
	if err := os.MkdirAll(filepath.Dir(m.beginPath("kind")), 0700); err != nil {
		return err
	}
	if err := writeState(m.beginPath("kind"), []byte(kind), false); err != nil {
		return err
	}
	if err := writeState(m.beginPath("kind.by"), []byte(by), false); err != nil {
		return err
	}
	why = strings.Join(strings.Fields(why), " ")
	if by == "owner" {
		why = ""
	}
	return writeState(m.beginPath("kind.why"), []byte(why), false)
}

// kindLine is what the card shows: the kind, who chose it and why, and the files.
func (m *model) kindLine() string {
	kind := m.projectKind()
	if kind == "" {
		return "Project kind: not chosen yet — Mr. Code decides it from the facts below."
	}
	by := strings.TrimSpace(m.beginText("kind.by"))
	who := "chosen by Mr. Code"
	if by == "owner" {
		who = "set by you"
	} else if why := strings.TrimSpace(m.beginText("kind.why")); why != "" {
		who = "chosen by Mr. Code: " + why
	}
	line := "Project kind: " + kind + " (" + who + ")"
	if facts := factsLine(readProjectFacts(m.root)); facts != "" {
		line += " — " + facts
	} else {
		line += " — no files yet; taken from the request"
	}
	return line
}

// factsForPrompt is the facts as the model reads them, each with its file.
func (m *model) factsForPrompt() string {
	facts := readProjectFacts(m.root)
	if len(facts) == 0 {
		return "The folder has nothing of its own yet. Take the kind from the owner's request; if it is not clear, ask them."
	}
	var b strings.Builder
	for _, f := range facts {
		b.WriteString("- " + f.What)
		if len(f.Files) > 0 {
			b.WriteString(": " + strings.Join(f.Files, ", "))
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
