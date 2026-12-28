package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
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
	importLine = regexp.MustCompile(`^\s*(?:pub(?:\([^)\n]*\))?\s+)?(?:import|from|use|mod|using|require|require_relative|include|#include|source|load|autoload)\b|\brequire\(|\bimport\(`)
	declared   = regexp.MustCompile(`^(?:(?:export|default|pub|public|static|async|final|abstract|open|internal|const)\s+)*(?:func|def|class|function|const|let|var|val|sub|type|interface|struct|enum|trait|fn|protocol|object)\s+(?:\([^)\n]*\)\s*)?([A-Za-z_][A-Za-z0-9_]{2,})`)
	// declaredIn is a declaration that may stand inside another one.
	declaredIn = regexp.MustCompile(`^[ \t]*(?:(?:export|default|pub|public|private|protected|static|async|final|abstract|open|internal|override|suspend)\s+)*@?(func|def|class|function|sub|type|implementation|interface|struct|enum|trait|fn|protocol|object)\s+(?:\([^)\n]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)`)
)

// importsOn is importLine for one line, asked only of a line that can be one.
func importsOn(line string) bool {
	if !strings.Contains(line, "require(") && !strings.Contains(line, "import(") {
		start := strings.TrimLeft(line, " \t\r\n\f")
		if !slices.ContainsFunc(importWords, func(word string) bool { return strings.HasPrefix(start, word) }) {
			return false
		}
	}
	return importLine.MatchString(line)
}

var importWords = []string{"import", "pub", "from", "use", "using", "mod", "require", "include", "#include", "source", "load", "autoload"}

// declaring are the words a line that declares can begin with.
var declaring = map[string]bool{}

func init() {
	for word := range strings.FieldsSeq("export default pub public private protected static async final abstract open internal override suspend const let var val func def class function sub type implementation interface struct enum trait fn protocol object") {
		declaring[word] = true
	}
}

// onLines finds re, which stands at the start of a line after any of indent. It
// is asked only of a line that begins with a word that declares.
func onLines(re *regexp.Regexp, indent, text string) (found [][]int) {
	for at := 0; at < len(text); {
		end := len(text)
		if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
			end = at + i + 1
		}
		word := strings.TrimLeft(text[at:end], indent)
		if indent != "" {
			word = strings.TrimPrefix(word, "@")
		}
		to := 0
		for to < len(word) && word[to] >= 'a' && word[to] <= 'z' {
			to++
		}
		if declaring[word[:to]] {
			// What it declares can stand some lines below.
			if m := re.FindStringSubmatchIndex(text[at:min(len(text), max(end, at+1024))]); m != nil {
				for i := range m {
					if m[i] >= 0 {
						m[i] += at
					}
				}
				found = append(found, m)
				for end < m[1] {
					next := strings.IndexByte(text[end:], '\n')
					if next < 0 {
						return found
					}
					end += next + 1
				}
			}
		}
		at = end
	}
	return found
}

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
	Spots    map[int]bool        // in Ruby, where in the text a name stands as code; Uses has only the first in each function
	Brought  map[string][]string // names it brings in, or reaches through what it brings in, each with where from; "*" for all of a place
	Local    map[string]bool     // names that are only this file's own local ones
	Plain    bool                // no tree could be read: patterns say what it declares, and any word in it counts as used
	late     time.Time           // when time ran out for its tree
	Cut      bool                // it has a tree, and there was no time for it or it was broken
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
	behind    atomic.Bool         // the parts are being read behind the work
	trees     atomic.Bool         // the syntax trees are
}

// largestTree is the largest file read as a tree, slowestTree the longest one
// may take; past these the patterns say what it declares.
const (
	largestTree = 1 << 20
	widestError = 1000
)

var (
	slowestTree = 2 * time.Second
	secondTry   = 10 * time.Second // for all that had no time, one after another
	readAgain   = 30 * time.Second // after this a file that had no time is tried again
)

// ofLanguage is each language's own words, such as print, by its name.
var ofLanguage sync.Map

var (
	ownWords  = regexp.MustCompile(`#(?:match|any-of|eq)\?\s+@function\.builtin((?:\s|;[^\n]*\n|"[^"]*")+)`)
	quotedOne = regexp.MustCompile(`"[^"]*"`)
)

// languageWords are the functions a language brings itself, as its grammar
// lists them.
func languageWords(entry *grammars.LangEntry) map[string]bool {
	if held, ok := ofLanguage.Load(entry.Name); ok {
		return held.(map[string]bool)
	}
	words := map[string]bool{}
	for _, m := range ownWords.FindAllStringSubmatch(entry.HighlightQuery, -1) {
		for _, quoted := range quotedOne.FindAllString(m[1], -1) {
			for _, word := range wordsIn(quoted) {
				words[word] = true
			}
		}
	}
	if entry.Name == "ruby" { // its grammar lists only require
		for _, word := range []string{"puts", "print", "printf", "gets", "raise", "loop", "format", "sleep", "rand", "exit", "abort", "open", "lambda", "proc", "catch", "throw"} {
			words[word] = true
		}
	}
	ofLanguage.Store(entry.Name, words)
	return words
}

var (
	bringing   = asked(`^(?:import_statement|import_from_statement|future_import_statement|import_declaration|use_declaration|export_statement|import_or_export|variable_declarator)$`)
	pythonFrom = regexp.MustCompile(`^\s*from\s+(\S+)\s+import\b`)
	quotedFrom = regexp.MustCompile(`(?:\bfrom|\bimport|\brequire\(|\bimport\()\s*['"]([^'"\n]+)['"]`)
	allOf      = regexp.MustCompile(`\bimport\s*\*\s*$|::\*\s*;?\s*$`)
	leadsHere  = regexp.MustCompile(`^(?:\.|@/|~/)|\b(?:crate|super|self)\b`)
	chainEnd   = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)(?:\s*(?:\.|::)\s*[A-Za-z_][A-Za-z0-9_]*)*\s*(?:\.|::)\s*$`)
)

// broughtFrom is where the line that brings a word in takes it from, "" when
// the word stands in no such line.
func broughtFrom(data []byte, way []step) (from string, all bool) {
	for n := len(way) - 2; n >= 0; n-- {
		if !bringing.MatchString(way[n].kind) {
			continue
		}
		text := string(data[way[n].from:way[n].to])
		if m := pythonFrom.FindStringSubmatch(text); m != nil {
			return m[1], allOf.MatchString(text)
		}
		if m := quotedFrom.FindStringSubmatch(text); m != nil && (way[n].kind != "export_statement" || !strings.Contains(text, "=")) {
			return m[1], false
		}
		if way[n].kind == "export_statement" || way[n].kind == "variable_declarator" {
			continue
		}
		return text, allOf.MatchString(text)
	}
	return "", false
}

// comesFrom says how well a place a name is brought from fits a file of this
// project: how many of its words are in the file's path. 0 is another place.
func comesFrom(root, from, file string) (fit int) {
	parts := strings.FieldsFunc(filepath.Base(root)+"/"+strings.TrimSuffix(file, path.Ext(file)), func(r rune) bool { return r == '/' })
	for _, word := range strings.FieldsFunc(from, func(r rune) bool { return strings.ContainsRune("./:@~{}, ;\t\n", r) }) {
		if slices.Contains(parts, word) {
			fit++
		}
	}
	if fit == 0 && leadsHere.MatchString(from) {
		return 1
	}
	return fit
}

// broughtBy are the files a name can come from, the best fits only.
func broughtBy(root, user, name, from string, declares map[string][]string) (files []string) {
	best := 0
	for _, ending := range kinEndings(user) {
		for _, file := range declares[ending+"\x00"+name] {
			fit := comesFrom(root, from, file)
			if file == user || fit == 0 || fit < best {
				continue
			}
			if fit > best {
				best, files = fit, nil
			}
			files = append(files, file)
		}
	}
	if at := nearPlace(user, from); at != "" && len(files) > 1 {
		there := slices.DeleteFunc(slices.Clone(files), func(file string) bool {
			return strings.TrimSuffix(file, path.Ext(file)) != at && !strings.HasPrefix(file, at+"/")
		})
		if len(there) > 0 {
			files = there
		}
	}
	if len(files) > 3 {
		return nil // a name many files declare says nothing of which is meant
	}
	return files
}

// nearPlace is where an import that starts at its own folder leads, "" for others.
func nearPlace(user, from string) string {
	if !strings.HasPrefix(from, ".") {
		return ""
	}
	dir := path.Dir(user)
	if endingOf(user) != ".py" && path.Ext(user) != ".pyi" {
		return path.Join(dir, codeEnds.ReplaceAllString(from, ""))
	}
	rest := strings.TrimLeft(from, ".")
	for range len(from) - len(rest) - 1 {
		dir = path.Dir(dir)
	}
	return path.Join(dir, strings.ReplaceAll(rest, ".", "/"))
}

var (
	// besideLine names a file that is looked for beside the one it stands in.
	besideLine = regexp.MustCompile(`^\s*(?:#\s*(?:include|import)|@(?:import|use|forward)|(?:import|export|part|include|include_once|require|require_once|require_relative|source|\.)\b?)[^'"\n]*['"]/?([^'"\n]+)['"]|@import\(\s*"([^"\n]+)"|^\s*(?:source|\.)\s+([^\s'";]+)|^\s*@import\s+url\(\s*([^'")\s]+)|^\s*"main"\s*:\s*"([^"]+)"`)
	byFolder   = regexp.MustCompile(`\.(?:[mc]?[jt]sx?|vue|svelte|pyi?|go|java|kts?|rs)$`)
)

// besideIt is the file such a line leads to when there is one beside it.
func besideIt(user, line string, isFile func(string) bool) string {
	ending := path.Ext(user)
	if strings.Contains(line, "require_relative") {
		ending = ".rb" // a script can have no ending of its own
	} else if byFolder.MatchString(user) || ending == ".rb" {
		return ""
	}
	m := besideLine.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	at := path.Join(path.Dir(user), m[1]+m[2]+m[3]+m[4]+m[5])
	for _, file := range []string{at, at + ending, path.Join(path.Dir(at), "_"+path.Base(at)+ending), at + ".js", path.Join(at, "index.js")} {
		if isFile(file) {
			return file
		}
	}
	return ""
}

var (
	modLine   = regexp.MustCompile(`^\s*(?:pub(?:\([^)\n]*\))?\s+)?mod\s+(\w+)\s*;`)
	codeEnds  = regexp.MustCompile(`\.(?:[mc]?[jt]sx?|vue|svelte)$`)
	betweenIn = regexp.MustCompile(`::|[./]`)
)

// pointedAt leaves, of files that have a word of an import line for a name,
// the ones the line leads to. What it does not tell apart stays.
func pointedAt(user, line, word string, files []string, isFolder func(string) bool) []string {
	dir, from, near := path.Dir(user), "", false
	var parts []string
	split := func(text string) {
		for _, part := range betweenIn.Split(text, -1) {
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	if m := modLine.FindStringSubmatch(line); m != nil && path.Ext(user) == ".rs" {
		if near = true; !slices.Contains([]string{"mod.rs", "lib.rs", "main.rs"}, path.Base(user)) {
			dir = strings.TrimSuffix(user, ".rs")
		}
		split(m[1])
	} else if m := pythonFrom.FindStringSubmatch(line); m != nil {
		from = strings.TrimLeft(m[1], ".")
		for range len(m[1]) - len(from) - 1 {
			dir = path.Dir(dir)
		}
		near = from != m[1]
		split(from)
	} else if m := quotedFrom.FindStringSubmatch(line); m != nil {
		from = codeEnds.ReplaceAllString(m[1], "")
		if near = strings.HasPrefix(from, "."); near {
			dir, from = path.Dir(path.Join(dir, from)), path.Base(path.Join(dir, from))
			parts = []string{from}
		} else {
			parts = strings.Split(from, "/")
		}
	} else if m := regexp.MustCompile(`[\w.:/]*\b` + regexp.QuoteMeta(word) + `\b`).FindString(line); m != "" {
		split(m)
	}
	if at := slices.Index(parts, word); at >= 0 {
		parts = parts[:at+1]
	} else {
		parts = append(parts, word)
	}
	bare := func(file string) []string {
		return strings.Split(strings.TrimSuffix(strings.TrimSuffix(file, path.Ext(file)), "/mod"), "/")
	}
	if near {
		want := path.Join(append([]string{dir}, parts...)...)
		if isFolder(want) {
			return nil
		}
		if at := slices.IndexFunc(files, func(file string) bool { return path.Join(bare(file)...) == want }); at >= 0 {
			return files[at : at+1]
		}
		return files
	}
	best, kept := 0, []string(nil)
	for _, file := range files {
		own, fit := bare(file), 0
		for fit < len(own) && fit < len(parts) && own[len(own)-1-fit] == parts[len(parts)-1-fit] {
			fit++
		}
		if fit > best {
			best, kept = fit, nil
		}
		if fit == best {
			kept = append(kept, file)
		}
	}
	return kept
}

// kinEndings are the endings of files that bring names in from each other.
func kinEndings(name string) []string {
	for _, kin := range [][]string{{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs", ".vue", ".svelte"}, {".py", ".pyi"}} {
		if slices.Contains(kin, path.Ext(name)) {
			return kin
		}
	}
	return []string{endingOf(name)}
}

// step is a node on the way down to a word.
type step struct {
	row, end uint32
	from, to int
	kind     string
	node     *syntax.Node
}

// span is where in the text a local name is meant and no other.
type span struct{ from, to int }

var (
	// binder is a node that gives a name its value: a parameter or a local one.
	binder = asked(`parameter|declarator|variable_def|variable_decl|property_decl|let_decl|short_var_decl|^declaration$|^var_spec$|^va[lr]_definition$`)
	// blockKind is a node a local name lives in.
	blockKind = asked(`block|body|compound|^statements$|^statement_list$`)
	// loops give a name each value of a list: what stands before the name in
	// one, and what follows it.
	loops      = asked(`^(for_in_statement|for_statement|for_in_clause|foreach_statement|enhanced_for_statement|for_range_loop|for_expression|range_clause)$`)
	beforeLoop = regexp.MustCompile(`^(?:[\w\s,(&*\[\]<>?.]|::)*$`)
	loopWord   = regexp.MustCompile(`\b(?:in|of|range|as)\b`)
	afterLoop  = regexp.MustCompile(`^\s*(?:[,)\]][\w\s,()\[\]]*?)?\s*(?:\bin\b|\bof\b|:)`)
	// webPage is a file an address such as /about can open.
	webPage = regexp.MustCompile(`\.(html?|[jt]sx?|vue|svelte|astro|php|mdx?|css)$`)
	// ownFolders is a file that names the project's folders and uses none.
	ownFolders = regexp.MustCompile(`(?:^|/)(?:[^/]+\.(?:jsonc?|rake)|Rakefile|Steepfile)$`)
	cSource    = regexp.MustCompile(`\.(c|cc|cpp|cxx|m|mm)$`)
	cFamily    = asked(`^\.(c|h|cc|hh|cpp|hpp|cxx|hxx|m|mm|ino)$`)
	constWord  = regexp.MustCompile(`\bconst\s+\w+$`)
	constName  = regexp.MustCompile(`^(?:<[^=\n]*>)?[?\[\]]*[ \t]+([A-Za-z_][A-Za-z0-9_]{2,})\s*[=:;,({<]`)
	// pythonValue is a name a Python file gives a value outside any block.
	pythonValue = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]{2,})[ \t]*(?::[^=\n]+)?=[^=]`)
	matlabFile  = regexp.MustCompile(`(?m)^\s*(?:%|function\b|classdef\b)`)
)

// declaredNames finds what a file declares at the start of a line, by the
// place of each name.
func declaredNames(file, text string) (names [][2]int) {
	ext := strings.ToLower(path.Ext(file))
	for _, m := range onLines(declared, "", text) {
		from, to := m[2], m[3]
		if constWord.MatchString(text[m[0]:to]) && ext != ".go" {
			if cFamily.MatchString(ext) {
				continue // the tree tells a C type from its name
			}
			// A type or another word can stand between const and the name.
			if next := constName.FindStringSubmatchIndex(text[to:]); next != nil {
				from, to = to+next[2], to+next[3]
			}
		}
		from, to = lastPart(file, text[from:min(len(text), to+200)], from, to)
		names = append(names, [2]int{from, to})
	}
	if ext == ".py" || ext == ".pyi" {
		for _, m := range pythonValue.FindAllStringSubmatchIndex(text, -1) {
			names = append(names, [2]int{m[2], m[3]})
		}
	}
	return names
}

// lastPart is where the declared name stands: of A::B it is B.
func lastPart(file, text string, from, to int) (int, int) {
	joined := joinedName
	if path.Ext(file) == ".lua" {
		joined = joinedLua
	}
	if rest := joined.FindStringSubmatchIndex(text[to-from:]); rest != nil {
		return to + rest[2], to + rest[3]
	}
	return from, to
}

// topValue reports a C constant, variable or array that stands in no block.
func topValue(data []byte, way []step) bool {
	leaf := way[len(way)-1]
	if len(way) < 3 || leaf.kind != "identifier" || bytes.HasPrefix(bytes.TrimLeft(data[leaf.to:min(leaf.to+40, len(data))], " \t"), []byte("(")) {
		return false
	}
	switch up := way[len(way)-2]; up.kind {
	case "preproc_def":
		return !bytes.ContainsAny(bytes.TrimSpace(data[up.from:leaf.from]), " \t") // the name, not its value
	case "init_declarator", "array_declarator", "pointer_declarator", "declaration", "enumerator":
		if bytes.ContainsAny(data[up.from:leaf.from], "=({[") {
			return false
		}
	default:
		return false
	}
	for _, up := range way[1:] {
		if up.kind == "declaration" && bytes.HasPrefix(data[up.from:], []byte("extern")) && !bytes.Contains(data[up.from:up.to], []byte("=")) {
			return false // it stands in another file
		}
		if blockKind.MatchString(up.kind) || strings.Contains(up.kind, "parameter") || strings.Contains(up.kind, "initializer") {
			return false
		}
	}
	return true
}

// known is a pattern asked about the same few words again and again, such as
// the kinds of a tree's parts: each word is matched once.
type known struct {
	pattern *regexp.Regexp
	said    sync.Map
}

func asked(pattern string) *known { return &known{pattern: regexp.MustCompile(pattern)} }

func (k *known) MatchString(word string) bool {
	if said, ok := k.said.Load(word); ok {
		return said.(bool)
	}
	said := k.pattern.MatchString(word)
	k.said.Store(strings.Clone(word), said)
	return said
}

// wordsIn is every match of wordMark in a text, found without the pattern.
func wordsIn(text string) []string {
	var words []string
	from := -1
	for i := 0; i <= len(text); i++ {
		if i < len(text) {
			if c := text[i]; c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || from >= 0 && c >= '0' && c <= '9' {
				if from < 0 {
					from = i
				}
				continue
			}
		}
		if from >= 0 {
			words, from = append(words, text[from:i]), -1
		}
	}
	return words
}

// localName reports the word at the end of way getting its value where it
// stands, and where in the text it then means that value. What is not certain
// is not local: a real user lost costs more than one too many.
func localName(data []byte, way []step, language *syntax.Language, typed bool, ext string) (bool, []span) {
	leaf := way[len(way)-1]
	up := func(n int) step {
		if n < len(way) {
			return way[len(way)-1-n]
		}
		return step{}
	}
	next := bytes.TrimLeft(data[leaf.to:min(leaf.to+40, len(data))], " \t")
	follows := func(words ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return bytes.HasPrefix(next, []byte(word)) })
	}
	gives := follows("=") && !follows("==", "=~", "=>")
	kind, parent := leaf.kind, up(1)
	// A $name is a variable, never a function or a type; a key is neither.
	if kind == "variable_name" || parent.kind == "variable_name" || kind == "property_identifier" && follows(":") {
		return true, nil
	}
	if strings.Contains(kind, "type") {
		return false, nil
	}
	child := func(of step, n int) step {
		node := of.node.Child(n)
		return step{from: int(node.StartByte()), to: int(node.EndByte()), kind: node.Type(language)}
	}
	last := func(of step) step { return child(of, of.node.ChildCount()-1) }
	// In Python a name given a value in a function is its own everywhere there.
	whole := func() (bool, []span) {
		for n := 1; n < len(way); n++ {
			switch of := up(n); of.kind {
			case "class_definition", "lambda":
				return false, nil
			case "function_definition":
				body := last(of)
				outer := regexp.MustCompile(`\b(?:global|nonlocal)\b[^\n]*\b` + regexp.QuoteMeta(string(data[leaf.from:leaf.to])) + `\b`)
				if body.kind != "block" || outer.Match(data[body.from:body.to]) {
					return false, nil
				}
				return true, []span{{body.from, body.to}}
			}
		}
		return false, nil
	}
	// inner is what stands between the brackets, or the words, of a node.
	inner := func(of step) []span {
		end := last(of)
		if word := string(data[end.from:end.to]); word != "}" && word != "end" {
			return []span{{end.from, end.to}}
		}
		for n := of.node.ChildCount() - 1; n >= 0; n-- {
			if open := child(of, n); open.from >= leaf.to && (open.kind == "{" || open.kind == "do") {
				return []span{{open.from, of.to}}
			}
		}
		return nil
	}
	python := ext == ".py" || ext == ".pyi"
	switch {
	case parent.kind == "array_declarator" && bytes.Contains(data[parent.from:leaf.from], []byte("[")):
		return false, nil // the size of an array
	case parent.kind == "for_numeric_clause" && parent.from == leaf.from:
		return true, inner(up(2))
	case parent.kind == "variable_list" && up(2).kind == "for_generic_clause":
		return true, inner(up(3))
	case parent.kind == "enumerator" && parent.from == leaf.from && follows("<-") && up(3).kind == "for_expression":
		return true, []span{{parent.to, up(3).to}}
	case (parent.kind == "lambda_expression" || parent.kind == "arrow_function") && follows("->", "=>"):
		return true, []span{{leaf.to, parent.to}}
	case parent.kind == "catch_clause" && !bytes.Contains(data[parent.from:leaf.from], []byte("{")):
		return true, []span{{leaf.to, parent.to}}
	case python && (parent.kind == "assignment" || parent.kind == "pattern_list" || parent.kind == "tuple_pattern"):
		for n := 1; n <= 3; n++ {
			if up(n).kind == "assignment" && !bytes.Contains(data[up(n).from:leaf.from], []byte("=")) {
				return whole()
			}
		}
	case python && parent.kind == "as_pattern_target":
		return whole()
	case ext == ".rb" && parent.kind == "assignment" && parent.from == leaf.from && gives:
		for n := 2; n < len(way); n++ {
			if blockKind.MatchString(up(n).kind) {
				switch up(n + 1).kind {
				case "method", "singleton_method", "block", "do_block", "lambda":
					return true, []span{{parent.to, up(n).to}}
				}
				return false, nil
			}
		}
	case (ext == ".ex" || ext == ".exs") && parent.kind == "binary_operator" && parent.from == leaf.from && gives:
		for n := 2; n < len(way); n++ {
			if up(n).kind == "do_block" {
				if bytes.HasPrefix(data[up(n+1).from:], []byte("defmodule")) {
					return false, nil
				}
				return true, []span{{parent.to, up(n).to}}
			}
		}
		return true, []span{{parent.to, way[0].to}}
	case parent.kind == "let_binding" && up(2).kind == "value_definition" && up(3).kind == "let_expression" && parent.from == leaf.from && gives:
		return true, []span{{up(2).to, up(3).to}}
	case ext == ".rs" && strings.HasSuffix(parent.kind, "_pattern") && data[leaf.from] >= 'a' && data[leaf.from] <= 'z' && !follows("(", ":", "{"):
		for n := 2; n < len(way) && n <= 6; n++ {
			switch at := up(n); at.kind {
			case "match_arm":
				if bytes.Contains(data[at.from:leaf.from], []byte("=>")) {
					return false, nil
				}
				return true, []span{{leaf.to, at.to}}
			case "let_condition":
				if bytes.Contains(data[at.from:leaf.from], []byte("=")) {
					return false, nil
				}
				for n++; n < len(way); n++ {
					if of := up(n); of.kind == "if_expression" || of.kind == "while_expression" {
						for i := range of.node.ChildCount() {
							if body := child(of, i); body.from >= at.to && body.kind == "block" {
								return true, []span{{body.from, body.to}}
							}
						}
					}
				}
				return false, nil
			}
		}
	}
	for n := 1; n <= 3; n++ {
		at := up(n)
		if !loops.MatchString(at.kind) {
			continue
		}
		before, after := data[at.from:leaf.from], data[leaf.to:at.to]
		if !beforeLoop.Match(before) || loopWord.Match(before) || !afterLoop.Match(after[:min(len(after), 200)]) {
			break
		}
		switch {
		case at.kind == "for_in_clause":
			return true, []span{{up(n + 1).from, leaf.to}, {at.to, up(n + 1).to}}
		case python:
			return whole()
		case at.kind == "range_clause":
			at = up(n + 1)
		}
		return true, inner(at)
	}
	// It gets its value here when it stands alone, before any = or type, right
	// in a node that gives one.
	at := -1
	for n := len(way) - 2; n >= max(0, len(way)-4); n-- {
		if binder.MatchString(way[n].kind) {
			at = n
			break
		}
		if strings.Contains(way[n].kind, "type") || strings.Contains(way[n].kind, "argument") || strings.Contains(way[n].kind, "generic") || strings.Contains(way[n].kind, "initializer") {
			break
		}
	}
	from := 0
	if at >= 0 {
		// What stands before it in a list of parameters is another one's.
		if from = way[at].from; strings.Contains(way[at].kind, "parameters") && strings.Contains(way[at+1].kind, "splat") {
			from = way[at+1].from
		}
		// In { key: name } the name is what gets the value.
		if parent.kind == "pair_pattern" && leaf.from > parent.from && !bytes.Contains(data[from:leaf.from], []byte("=")) {
			from = leaf.from
		}
	}
	if at < 0 || len(next) > 0 && bytes.IndexByte([]byte(",);=:|]}\r\n"), next[0]) < 0 && !(typed && bytes.IndexByte([]byte("(.<"), next[0]) < 0) || bytes.ContainsAny(data[from:leaf.from], "=:") {
		return false, nil
	}
	given := strings.Contains(way[at].kind, "parameter")
	in := at
	for in > 0 && (given && (strings.Contains(way[in].kind, "parameter") || strings.Contains(way[in].kind, "declarator")) || !given && !blockKind.MatchString(way[in].kind)) {
		in--
	}
	if in == 0 {
		return false, nil
	}
	if given {
		if way[in].kind == "lambda_function_type" && in > 1 {
			in--
		}
		to := way[in].to
		if strings.HasSuffix(way[in].kind, "_signature") {
			// Its body stands beside the head, not in it.
			for i := range way[in-1].node.ChildCount() {
				if body := child(way[in-1], i); body.from >= to {
					if strings.Contains(body.kind, "body") {
						to = body.to
					}
					break
				}
			}
		}
		return true, []span{{way[in].from, to}}
	}
	// The value itself is still read with what the name meant before.
	for at > in+1 && binder.MatchString(way[at-1].kind) {
		at--
	}
	return true, []span{{way[at].to, way[in].to}}
}

// HasCopyleft reports a build that kept the grammars a release leaves out.
func HasCopyleft() bool { return grammars.DetectLanguage("a.nim") != nil }

// eachFile runs do on every file that may be read, so many together, with its
// text. A private file is never opened, nor is one known in this state. left is
// how many it had no time for.
func (p *Project) eachFile(ctx context.Context, root *os.Root, files []string, together int, known func(name string, stamp fileStamp) bool, do func(name string, data []byte, stamp fileStamp)) (left int, err error) {
	var reading sync.WaitGroup
	var short atomic.Int64
	turns := make(chan struct{}, together)
	for i, name := range files {
		if ctx.Err() != nil {
			left = len(files) - i
			break
		}
		if isSecret(name) {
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
			info, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(name)))
			if err == nil && info.Mode()&os.ModeSymlink != 0 {
				if p.linksToPrivate(name) {
					return
				}
				info, err = root.Stat(name)
			}
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes() || known != nil && known(name, stampOf(info)) {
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

// keptOutline is the reading of a file in this state, or nil.
func (p *Project) keptOutline(name string, stamp fileStamp) *outline {
	p.outlines.mu.Lock()
	defer p.outlines.mu.Unlock()
	if kept := p.outlines.of[name]; kept != nil && kept.stamp == stamp && (kept.late.IsZero() || time.Since(kept.late) < readAgain) {
		return kept
	}
	return nil
}

// ReadAhead begins to read a large project's code behind the work, so it is
// known when it is asked for. A small one is read in a moment when asked.
func (p *Project) ReadAhead() {
	go func() {
		files, err := p.projectFiles(context.Background(), "")
		if code := slices.DeleteFunc(slices.Clone(files), notCode); err == nil && len(code) > largeProject {
			p.readTreesBehind(code)
		}
	}()
}

func (p *Project) readTreesBehind(code []string) {
	p.readBehind(&p.outlines.trees, 2, code, func(name string, stamp fileStamp) bool { return p.keptOutline(name, stamp) != nil },
		func(ctx context.Context, name string, data []byte, stamp fileStamp) {
			p.outline(ctx, name, data, stamp)
		})
}

// outline is the reading of a file in this state, kept or made now.
func (p *Project) outline(ctx context.Context, name string, data []byte, stamp fileStamp) *outline {
	if kept := p.keptOutline(name, stamp); kept != nil {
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
	all, began := map[string]*outline{}, time.Now()
	late := map[string][]byte{}
	code := slices.DeleteFunc(slices.Clone(files), notCode)
	_, err = p.eachFile(ctx, root, code, runtime.GOMAXPROCS(0), func(name string, stamp fileStamp) bool {
		kept := p.keptOutline(name, stamp)
		if kept == nil || kept.late.After(began) {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		all[name] = kept
		return true
	}, func(name string, data []byte, stamp fileStamp) {
		read := p.outline(ctx, name, data, stamp)
		mu.Lock()
		defer mu.Unlock()
		all[name] = read
		if read.late.After(began) {
			late[name] = data
		}
	})
	if errors.Is(err, context.DeadlineExceeded) {
		p.readTreesBehind(code)
	}
	// Alone, a file is read faster than beside the others; the small ones first.
	waiting := slices.Collect(maps.Keys(late))
	slices.SortFunc(waiting, func(a, b string) int { return cmp.Or(cmp.Compare(len(late[a]), len(late[b])), cmp.Compare(a, b)) })
	again, stop := context.WithTimeout(ctx, secondTry)
	defer stop()
	for _, name := range waiting {
		if again.Err() != nil {
			break
		}
		if read := outlineWithin(again, secondTry, name, late[name]); !read.Cut {
			read.stamp = all[name].stamp
			all[name] = read
		}
	}
	p.outlines.mu.Lock()
	defer p.outlines.mu.Unlock()
	for name := range late {
		if kept := p.outlines.of[name]; kept != nil && kept.stamp == all[name].stamp {
			p.outlines.of[name] = all[name]
		}
	}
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

func readOutline(ctx context.Context, name string, data []byte) *outline {
	return outlineWithin(ctx, slowestTree, name, data)
}

func outlineWithin(ctx context.Context, most time.Duration, name string, data []byte) (o *outline) {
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
			d.Text = strings.Clone(d.Text) // or the line holds the whole file
			o.Declares = append(o.Declares, d)
		}
	}
	marks := patternMarks(name, data)
	plain := func() {
		o.Plain, o.Declares, o.Uses = true, nil, nil
		clear(told)
		for _, m := range marks {
			declare(declaration{Name: string(data[m.from:m.to]), Kind: m.kind, Line: m.line, End: m.line})
		}
		seen := map[string]bool{}
		for i, line := range lines {
			for _, word := range wordsIn(line) {
				if !seen[word] && !told[fmt.Sprint(i+1, word)] {
					seen[word] = true
					o.Uses = append(o.Uses, usage{Name: word, Line: i + 1})
				}
			}
		}
	}
	defer func() {
		if failed := recover(); failed != nil {
			o.Cut = true
			plain()
		}
	}()
	ext := strings.ToLower(path.Ext(name))
	entry := grammars.DetectLanguage(path.Base(name))
	if ext == ".mm" || ext == ".m" && !matlabFile.Match(data) {
		entry = grammars.DetectLanguageByName("objc")
	}
	if entry == nil || len(data) > largestTree {
		plain()
		return o
	}
	// Until the walk ends it counts as cut short.
	o.Cut = true
	end := time.Now().Add(most)
	ctx, stop := context.WithDeadline(ctx, end)
	defer stop()
	// A timer can fire late; the clock says whether the time is gone.
	expired := func() bool { return ctx.Err() != nil || !time.Now().Before(end) }
	defer func() {
		if o.Cut && expired() {
			o.late = time.Now()
		}
	}()
	tree, err := entry.ParseContext(ctx, data)
	if err != nil || tree == nil || expired() {
		plain()
		return o
	}
	defer tree.Release()
	language, top := entry.Language(), tree.RootNode()
	// One walk finds the names the code uses, and for each mark whether it is
	// code and where it ends. What the language's own list leaves out, such as a
	// type given another name, the patterns still find.
	type word struct {
		usage
		at            int
		bound, member bool   // it gets its value here; it stands after a dot
		through       string // the word its chain begins with, such as nx in nx.utils.Graph
	}
	spans := map[string][]span{}
	bring := func(name, from string) {
		if o.Brought == nil {
			o.Brought = map[string][]string{}
		}
		if !slices.Contains(o.Brought[name], from) {
			o.Brought[name] = append(o.Brought[name], from)
		}
	}
	var way []step
	var words []word
	var values []mark
	// typed is a language whose tree marks types, so what stands beside a type
	// there is a name; without it a name is told by what follows it.
	_, typed := language.SymbolByName("type_identifier")
	steps, broken := 0, false
	syntax.Walk(top, func(node *syntax.Node, depth int) syntax.WalkAction {
		// A tree that is one wide error says nothing, and is slow to walk.
		broken = node.IsError() && node.ChildCount() > widestError
		if steps++; broken || steps%1024 == 0 && expired() {
			return syntax.WalkStop
		}
		way = append(way[:min(depth, len(way))], step{node.StartPoint().Row, node.EndPoint().Row, int(node.StartByte()), int(node.EndByte()), node.Type(language), node})
		if !node.IsNamed() {
			return syntax.WalkContinue
		}
		from, to, kind := int(node.StartByte()), int(node.EndByte()), way[len(way)-1].kind
		quoted := strings.Contains(kind, "comment") || strings.Contains(kind, "string")
		if quoted || node.ChildCount() == 0 {
			end := way[len(way)-1].end
			for up := len(way) - 2; up > 0 && way[up].row == way[len(way)-1].row && !blockKind.MatchString(way[up].kind); up-- {
				end = way[up].end
			}
			first, _ := slices.BinarySearchFunc(marks, from, func(m mark, at int) int { return cmp.Compare(m.from, at) })
			for i := first; i < len(marks) && marks[i].to <= to; i++ {
				marks[i].quoted, marks[i].end = quoted, int(end)+1
			}
		}
		if node.ChildCount() == 0 && (strings.Contains(kind, "identifier") || strings.HasSuffix(kind, "_name") || kind == "constant" || kind == "name" || kind == "word" || kind == "alias" || kind == "bareword" || kind == "function" || kind == "implicit_parameter" || kind == "value_pattern") {
			w := word{usage: usage{Name: string(data[from:to]), Line: int(node.StartPoint().Row) + 1}, at: from}
			w.member = from > 0 && data[from-1] == '.'
			if ext != ".go" { // there the folder a line names is already tied to its files
				if place, all := broughtFrom(data, way); place != "" {
					bring(w.Name, place)
					if all {
						bring("*", place)
					}
				} else if before := bytes.TrimRight(data[max(0, from-200):from], " \t\r\n"); bytes.HasSuffix(before, []byte(".")) || bytes.HasSuffix(before, []byte("::")) {
					if m := chainEnd.FindSubmatch(before); m != nil {
						if w.through = string(m[1]); ext == ".rs" && bytes.Contains(m[0], []byte("::")) && (leadsHere.MatchString(w.through) || slices.Contains(o.Brought[w.through], w.through)) {
							bring(w.Name, string(m[0]))
						}
					}
				}
			}
			var local []span
			if w.bound, local = localName(data, way, language, typed, ext); len(local) > 0 {
				spans[w.Name] = append(spans[w.Name], local...)
			}
			if cFamily.MatchString(ext) && topValue(data, way) {
				values = append(values, mark{from: from, to: to, line: w.Line, end: w.Line, kind: "value"})
			}
			words = append(words, w)
		} else if kind == "preproc_arg" {
			// What a macro stands for is kept as text.
			for _, at := range wordMark.FindAllIndex(data[from:to], -1) {
				words = append(words, word{usage: usage{Name: string(data[from+at[0] : from+at[1]]), Line: int(node.StartPoint().Row) + 1}, at: from + at[0]})
			}
		}
		return syntax.WalkContinue
	})
	// A tree without one name in it says nothing of a file that has code.
	if broken || expired() || len(words) == 0 && len(marks) > 0 {
		plain()
		return o
	}
	o.Cut = false
	held, _ := taggers.LoadOrStore(entry.Name, &sync.Pool{New: func() any {
		tagger, err := syntax.NewTagger(language, grammars.ResolveTagsQuery(*entry))
		if err != nil {
			return (*syntax.Tagger)(nil)
		}
		return tagger
	}})
	if tagger := held.(*sync.Pool).Get().(*syntax.Tagger); tagger != nil {
		tags := tagger.TagTree(tree)
		// Of two names for one thing, the one before its brackets is its own.
		called := map[syntax.Range]bool{}
		opens := func(tag syntax.Tag) bool {
			rest := bytes.TrimLeft(data[tag.NameRange.EndByte:], " \t")
			return len(rest) > 0 && (rest[0] == '(' || rest[0] == '<')
		}
		for _, tag := range tags {
			called[tag.Range] = called[tag.Range] || opens(tag)
		}
		for _, tag := range tags {
			if kind, ok := strings.CutPrefix(tag.Kind, "definition."); ok && (!called[tag.Range] || opens(tag)) {
				declare(declaration{Name: tag.Name, Kind: kind, Line: int(tag.NameRange.StartPoint.Row) + 1, End: int(tag.Range.EndPoint.Row) + 1})
			}
		}
		held.(*sync.Pool).Put(tagger)
	}
	for _, m := range append(marks, values...) {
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
	// A word of the language means the language's own, unless the file brings
	// another one in or has it itself.
	brought := map[string]bool{}
	for _, d := range o.Declares {
		brought[d.Name] = true
	}
	for _, line := range lines {
		if importsOn(line) {
			for _, name := range wordsIn(line) {
				brought[name] = true
			}
		}
	}
	if ext == ".rs" {
		for _, line := range strings.Split(string(data), "\n") {
			if m := modLine.FindStringSubmatch(line); m != nil {
				bring(m[1], m[1])
			}
		}
	}
	itsOwn := languageWords(entry)
	if ext == ".go" {
		itsOwn = nil // there a name of the same folder comes first
	}
	for _, w := range words {
		if places := o.Brought[w.through]; w.through != "" && w.through != "*" {
			for _, from := range places {
				bring(w.Name, from)
			}
		}
		for all := spans[w.Name]; met[w.Name] < len(all) && all[met[w.Name]].from <= w.at; met[w.Name]++ {
			until[w.Name] = max(until[w.Name], all[met[w.Name]].to)
		}
		if !w.member && (w.bound || w.at < until[w.Name] || itsOwn[w.Name] && !brought[w.Name]) {
			o.Local[w.Name] = true
			continue
		}
		real[w.Name] = true
		if ext == ".rb" {
			if o.Spots == nil {
				o.Spots = map[int]bool{}
			}
			o.Spots[w.at] = true
		}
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
func patternMarks(name string, data []byte) (marks []mark) {
	for _, m := range onLines(declaredIn, " \t", string(data)) {
		from, to := lastPart(name, string(data[m[4]:min(len(data), m[5]+200)]), m[4], m[5])
		marks = append(marks, mark{from: from, to: to, kind: string(data[m[2]:m[3]])})
	}
	if path.Ext(name) == ".rb" {
		for _, m := range rubyJoined.FindAllSubmatchIndex(data, -1) {
			marks = append(marks, mark{from: m[4], to: m[5], kind: string(data[m[2]:m[3]])})
		}
	}
	for _, at := range declaredNames(name, string(data)) {
		marks = append(marks, mark{from: at[0], to: at[1], kind: "value"})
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

var (
	rubyImport = regexp.MustCompile(`^\s*(?:require|require_relative|load|autoload)\b[^'"]*['"]([^'"]+)`)
	joinedName = regexp.MustCompile(`^(?:(?:::|\.)(\w+))+`)
	joinedLua  = regexp.MustCompile(`^(?:[.:](\w+))+`)
	rubyJoined = regexp.MustCompile(`(?m)^[ \t]*(class|module)[ \t]+(?:::)?(?:\w+::)*(\w+)`)
	// joinedType is a type written with the one it stands in.
	joinedType = regexp.MustCompile(`\b(?:class|module|struct)\s+(?:::)?(?:\w+::)*(\w+)::(\w+)`)
)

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
				} else if of := joinedType.FindStringSubmatch(d.Text); of != nil && of[2] == d.Name {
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
	Gaps    []string // the notes that say more files can use it, or fewer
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
	limit, out := maxFileBytes(), 0
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return Uses{}, err
		}
		if isSecret(f) || p.linksToPrivate(f) || writtenDoc(f) {
			continue
		}
		info, err := root.Stat(f)
		if err != nil || !info.Mode().IsRegular() {
			if leadsOut(root, f, err) {
				out++
			}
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
		for _, at := range declaredNames(f, texts[f]) {
			if name := texts[f][at[0]:at[1]]; name != "main" && name != "init" {
				owners[path.Dir(f)+"\x00"+endingOf(f)+"\x00"+name] = append(owners[path.Dir(f)+"\x00"+endingOf(f)+"\x00"+name], f)
			}
		}
	}
	if out > 0 {
		uses.Gaps = append(uses.Gaps, linksOut(out))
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
		uses.Gaps = append(uses.Gaps, "There was no time to read all the code as syntax trees, so more files can use it, and a file named here can mean another of the same name. The rest is being read now: asked again later, this says more.")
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
	isFile := func(name string) bool { return slices.Contains(names[path.Base(name)], name) }
	isFolder := func(dir string) bool {
		return slices.ContainsFunc(folders[path.Base(dir)], func(f string) bool { return path.Dir(f) == dir })
	}
	named := func(user, text string) map[string]bool {
		targets := map[string]bool{}
		link := func(target string) {
			if target != user {
				targets[target] = true
			}
		}
		dir, ext := path.Dir(user), endingOf(user)
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			if file := besideIt(user, line, isFile); file != "" {
				link(file)
				lines[i] = "" // it says which one
			}
		}
		text = strings.Join(lines, "\n")
		for _, token := range pathMark.FindAllString(text, -1) {
			plain := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(token, "@/")), "/")
			spots := []string{plain}
			if strings.HasPrefix(token, ".") {
				here := path.Join(dir, token)
				spots = append(spots, here)
				if isFolder(here) || slices.ContainsFunc(names[path.Base(here)], func(f string) bool { return f == here || bare(f) == here }) {
					spots = spots[1:] // it says which one
				}
			}
			for _, spot := range spots {
				last := path.Base(spot)
				for _, f := range names[last] {
					whole := ends(f, spot)
					// Without its ending a name counts only as a path.
					if whole || strings.Contains(token, "/") && (strings.Contains(spot, "/") || token[0] == '.' || webPage.MatchString(f)) && ends(bare(f), spot) {
						link(f)
					}
				}
				if strings.Contains(token, "/") && !strings.HasPrefix(token, "//") && !ownFolders.MatchString(user) { // "//" is a web address
					for _, f := range folders[last] {
						if in := path.Dir(f); ends(spot, in) && (endingOf(f) == ext || in == spot) && in != dir {
							link(f)
						}
					}
				}
			}
		}
		for _, line := range lines {
			if importsOn(line) {
				said := line
				if ext == ".rb" { // of a/b it is b that is meant, and source or load can be any word
					if m := rubyImport.FindStringSubmatch(line); m != nil {
						said = path.Base(m[1])
					} else {
						continue
					}
				}
				for _, word := range wordsIn(said) {
					same := slices.DeleteFunc(slices.Clone(names[word]), func(f string) bool { return endingOf(f) != ext })
					if len(same) == 0 {
						continue
					}
					for _, f := range pointedAt(user, line, word, same, isFolder) {
						link(f)
					}
				}
			}
		}
		o := read[user]
		for _, word := range wordsIn(text) {
			if o != nil && o.Local[word] {
				continue
			}
			for _, f := range types[word] {
				if endingOf(f) == ext {
					link(f)
				}
			}
			if in := owners[dir+"\x00"+ext+"\x00"+word]; !slices.Contains(in, user) {
				for _, f := range in {
					// A name brought from elsewhere is another thing.
					if o == nil || len(o.Brought[word]) == 0 || slices.ContainsFunc(o.Brought[word], func(from string) bool { return comesFrom(p.Root, from, f) > 0 }) {
						link(f)
					}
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
		uses.Gaps = append(uses.Gaps, "There was no time to look through every file, so more files can use it.")
	}
	declares, rough := declaredBy(read), roughDeclares(read, texts)
	cut := 0
	seenSplit := map[string]map[string]*typeParts{}
	split := func(ending, name string) map[string]*typeParts {
		key := ending + "\x00" + name
		if _, there := seenSplit[key]; !there && len(declares[key]) > 1 {
			seenSplit[key] = splitType(read, name, declares[key])
		}
		return seenSplit[key]
	}
	for user, o := range read {
		// Any word of a file cut short counts, and any it may declare: one user
		// too many costs less than one missed.
		if o.Cut || len(rough) > 0 {
			endings := kinEndings(user)
			if cFamily.MatchString(strings.ToLower(path.Ext(user))) {
				endings = append(slices.Clone(endings), ".h")
			}
			met := map[string]bool{}
			for _, name := range wordsIn(texts[user]) {
				if met[name] || !tells(name) {
					continue
				}
				met[name] = true
				for _, ending := range endings {
					may := rough[ending+"\x00"+name]
					if o.Cut {
						may = slices.Concat(may, declares[ending+"\x00"+name])
					}
					for _, file := range may {
						if file != user {
							link(file, user)
						}
					}
				}
			}
		}
		if o.Cut {
			cut++
			continue
		}
		if o.Plain {
			continue
		}
		for name, places := range o.Brought {
			for _, from := range places {
				for _, file := range broughtBy(p.Root, user, name, from, declares) {
					link(file, user)
				}
			}
		}
		if importsByPath(user) {
			for _, from := range o.Brought["*"] {
				for _, u := range o.Uses {
					for _, file := range broughtBy(p.Root, user, u.Name, from, declares) {
						link(file, user)
					}
				}
			}
			continue
		}
		own := map[string]bool{}
		var ruby *rubyUser
		if endingOf(user) == ".rb" {
			ruby = readRuby(o, texts[user], texts)
		}
		for _, d := range o.Declares {
			own[d.Name] = true
			in := split(endingOf(user), d.Name)[d.In]
			if in == nil {
				continue
			}
			roof := in.module || len(in.hold) > 1
			for _, file := range in.hold {
				if file != user && (roof && ruby.takesFrom(d.Name, in, file) || !roof && slices.Contains(in.open, user)) {
					link(file, user)
				}
			}
		}
		// A name of its own can still stand for another's: Store = Shop::Store.
		for pair := range ruby.pairs() {
			in := declares[".rb\x00"+pair[1]]
			if !own[pair[1]] {
				continue
			}
			if one := split(".rb", pair[1])[pair[0]]; one != nil && len(in) > 1 {
				for _, file := range ruby.partsUsed(pair[1], one) {
					if file != user {
						link(file, user)
					}
				}
			} else if len(in) == 1 && in[0] != user && slices.ContainsFunc(read[in[0]].Declares, func(d declaration) bool { return d.Name == pair[1] && d.In == pair[0] }) {
				link(in[0], user)
			}
		}
		for _, u := range o.Uses {
			in := declares[endingOf(user)+"\x00"+u.Name]
			if len(in) == 0 && cFamily.MatchString(strings.ToLower(path.Ext(user))) {
				in = declares[".h\x00"+u.Name] // it can come through another header
			}
			if len(in) > 1 {
				in = nil
				for _, one := range ruby.meant(u.Name, u.Line, split(endingOf(user), u.Name)) {
					in = append(in, ruby.partsUsed(u.Name, one)...)
				}
			} else if len(u.Name) <= 3 && (len(rough) == 0 || !tells(u.Name)) {
				continue
			}
			for _, file := range in {
				if file != user && !own[u.Name] {
					link(file, user)
				}
			}
		}
	}
	if cut > 0 {
		uses.Gaps = append(uses.Gaps, fmt.Sprintf("%d file(s) could not be read as syntax trees, so their words were matched instead: a user can be missing, and one named here can mean another of the same name.", cut))
	}
	// reached is everyone who names a changed file, then who names those.
	reached := func() (direct, further []string) {
		seen := map[string]bool{}
		next := slices.Clone(changed)
		for step := 0; len(next) > 0; step++ {
			var found []string
			for _, f := range next {
				if base := path.Base(f); step > 0 && (base == "__init__.py" || base == "mod.rs") {
					continue // it only passes names on, and who uses those is found by name
				}
				for user := range users[f] {
					if !seen[user] && !skip(user) && (step == 0 || !slices.Contains(changed, user)) {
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
	uses.Callers, uses.Notes = seen, slices.Concat(uses.Gaps, notes)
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

// endingOf is a file's ending; two endings of one language are one.
func endingOf(name string) string {
	switch ext := path.Ext(name); ext {
	case ".mm":
		return ".m"
	case ".pm":
		return ".pl"
	case ".exs":
		return ".ex"
	default:
		return ext
	}
}

// typeKind is a declaration other files name by itself, also when it stands in
// a module.
var typeKind = regexp.MustCompile(`^(?:class|module|type|struct|trait|interface|protocol|enum|namespace)$`)

// declaredBy is, for each kind of file and name, the files that declare it at
// their top. A type in a module, as Ruby writes them, counts as well.
func declaredBy(read map[string]*outline) map[string][]string {
	by := map[string][]string{}
	for name, o := range read {
		if o.Cut {
			continue // roughDeclares has those
		}
		around := map[string]declaration{}
		for _, d := range o.Declares {
			if _, there := around[d.Name]; !there {
				around[d.Name] = d
			}
		}
		add := func(word string) {
			key := endingOf(name) + "\x00" + word
			if !slices.Contains(by[key], name) {
				by[key] = append(by[key], name)
			}
		}
		for _, d := range o.Declares {
			open := d.In == "" || typeKind.MatchString(d.Kind)
			for in, steps := d.In, 0; open && in != ""; in, steps = around[in].In, steps+1 {
				held, here := around[in]
				open = steps < 20 && (!here || held.Kind == "module" || held.Kind == "namespace" || held.Kind == "class" && path.Ext(name) == ".rb")
			}
			// In C a static thing is its own file's.
			if !open || cSource.MatchString(name) && strings.HasPrefix(d.Text, "static ") {
				continue
			}
			add(d.Name)
			if last := strings.LastIndexByte(d.Name, '.'); last > 0 {
				add(d.Name[last+1:]) // Shop.Pricing, brought in, is Pricing
			}
		}
	}
	return by
}

// roughName is a name at the start of a line's own statement: called, given a
// value or opened there.
var roughName = regexp.MustCompile(`([\p{L}_$][\p{L}\p{N}_$]*)\s*(?:[(=\[;{:]|$)`)

// roughDefined is what a line defines: #define SIZE, defmodule Shop.Pricing.
var roughDefined = regexp.MustCompile(`^#?\s*def\w*\s+([\p{L}_$][\p{L}\p{N}_$.]*)`)

// tells is a name long enough to mean something by itself, or a type's.
func tells(name string) bool {
	return len(name) > 3 || len(name) > 1 && name[0] >= 'A' && name[0] <= 'Z'
}

// roughDeclares are the names a file whose tree was cut short may declare. They
// can add a user, never rule one out.
func roughDeclares(read map[string]*outline, texts map[string]string) map[string][]string {
	by := map[string][]string{}
	for name, o := range read {
		if !o.Cut {
			continue
		}
		seen := map[string]bool{}
		add := func(word string) {
			if last := strings.LastIndexByte(word, '.'); last >= 0 {
				word = word[last+1:]
			}
			if tells(word) && !seen[word] {
				seen[word] = true
				by[endingOf(name)+"\x00"+word] = append(by[endingOf(name)+"\x00"+word], name)
			}
		}
		for _, d := range o.Declares {
			add(d.Name)
		}
		for _, line := range strings.Split(texts[name], "\n") {
			if line == "" || line[0] == ' ' || line[0] == '\t' {
				continue
			}
			for _, m := range roughName.FindAllStringSubmatch(line, -1) {
				add(m[1])
			}
			if m := roughDefined.FindStringSubmatch(line); m != nil {
				add(m[1])
			}
		}
	}
	return by
}

// typeParts are the files that hold a type written in several, as Ruby and C#
// allow, and those that only open it to put another type inside.
type typeParts struct {
	in         string // the type it stands in
	hold, open []string
	module     bool                     // often only the roof of a whole library
	held       map[string][]declaration // what a module holds itself, by file
}

// splitType tells the types of one name apart by what each stands in.
func splitType(read map[string]*outline, name string, in []string) map[string]*typeParts {
	places := map[string]*typeParts{}
	for _, file := range in {
		cs := path.Ext(file) == ".cs"
		if !cs && path.Ext(file) != ".rb" {
			return nil
		}
		some := false
		for _, at := range read[file].Declares {
			if at.Name != name || !typeKind.MatchString(at.Kind) || cs && !strings.Contains(at.Text, "partial ") {
				continue
			}
			some = true
			inside := 0
			var held []declaration
			for _, d := range read[file].Declares {
				if d.In != name || d.Line < at.Line || d.Line > at.End {
					continue
				}
				if typeKind.MatchString(d.Kind) {
					inside |= 1
				} else {
					inside |= 2
					held = append(held, d)
				}
			}
			parts := places[at.In]
			if parts == nil {
				parts = &typeParts{in: at.In, held: map[string][]declaration{}}
				places[at.In] = parts
			}
			parts.module = parts.module || at.Kind == "module"
			if !cs && inside == 1 || !cs && inside == 0 && at.Kind == "module" {
				parts.open = append(parts.open, file)
			} else {
				if parts.held[file] == nil {
					parts.hold = append(parts.hold, file)
				}
				parts.held[file] = append(parts.held[file], held...)
			}
		}
		if cs && !some {
			return nil // in Ruby it can be another name for it, as in FileList = Rake::FileList
		}
	}
	for _, parts := range places {
		if len(parts.hold)+len(parts.open) == 1 { // the roof of nothing else: used by its name
			parts.hold, parts.open, parts.module = append(parts.hold, parts.open...), nil, false
		}
	}
	return places
}

// rubyUser is what a Ruby file names, for the modules that stand in many files.
type rubyUser struct {
	*outline
	joined    map[[2]string]bool // the pairs it joins, such as Shop::VERSION and Shop.load
	uses, own map[string]bool
	meets     map[string]bool         // names it does not only pass through, as it does B in B::C
	whole     map[string][]string     // names it takes as a whole, as in include Words and is_a?(Words), and the place written before each
	calls     map[string][]joinedCall // what it calls on a name
	alone     map[usage]bool          // where a name stands without its place
	top       map[usage]bool          // where it is written ::Name, the one at the top
	texts     map[string]string
}

// joinedCall is a call on a name, and the place written before the name.
type joinedCall struct{ name, place string }

func (r *rubyUser) pairs() map[[2]string]bool {
	if r == nil {
		return nil
	}
	return r.joined
}

func readRuby(o *outline, text string, texts map[string]string) *rubyUser {
	// A comment uses nothing, and the name a type is opened by only says where it is.
	text = opensType.ReplaceAllStringFunc(text, func(opened string) string { return strings.Repeat(" ", len(opened)) })
	r := &rubyUser{o, map[[2]string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string][]string{}, map[string][]joinedCall{}, map[usage]bool{}, map[usage]bool{}, texts}
	for _, u := range o.Uses {
		r.uses[u.Name] = true
	}
	for _, d := range o.Declares {
		r.own[d.Name] = true
	}
	start := 0
	for i, line := range strings.Split(text, "\n") {
		from := start
		start += len(line) + 1
		for _, at := range wordMark.FindAllStringIndex(line, -1) {
			word, rest := line[at[0]:at[1]], line[at[1]:]
			spot := usage{Name: word, Line: i + 1}
			if !o.Spots[from+at[0]] && !o.Plain && !o.Cut {
				continue // in quotes or a comment
			}
			place := ""
			if before := joinedTo.FindStringSubmatch(line[:at[0]]); before != nil {
				r.joined[[2]string{before[1], word}] = true
				if before[2] == "::" {
					place = before[1]
				}
			}
			alone := place == ""
			if alone {
				r.alone[spot] = true
				r.top[spot] = strings.HasSuffix(line[:at[0]], "::")
			}
			if len(rest) < 3 || rest[:2] != "::" || rest[2] < 'A' || rest[2] > 'Z' {
				r.meets[word] = true
			}
			if call := joinedOn.FindStringSubmatch(rest); call != nil {
				r.calls[word] = append(r.calls[word], joinedCall{call[1], place})
			} else if !strings.HasPrefix(rest, "::") && !onlyAsked.MatchString(line[:at[0]]) && (!alone || !strings.HasPrefix(rest, " = ")) {
				r.whole[word] = append(r.whole[word], place)
			}
		}
	}
	return r
}

// meant are the types of one name it can mean on a line: those it names with
// the place they stand in, else the one of the innermost place around the
// line, else those of a place it opens, else the one at the top.
func (r *rubyUser) meant(name string, line int, places map[string]*typeParts) (found []*typeParts) {
	for place, parts := range places {
		if len(places) == 1 || r != nil && r.joined[[2]string{place, name}] {
			found = append(found, parts)
		}
	}
	if r == nil || len(places) == 1 || len(found) > 0 && !r.alone[usage{Name: name, Line: line}] {
		return found
	}
	if top := places[""]; top != nil && r.top[usage{Name: name, Line: line}] {
		return append(found, top)
	}
	var around *typeParts
	from := 0
	for _, d := range r.Declares {
		if parts := places[d.Name]; parts != nil && typeKind.MatchString(d.Kind) && d.Line >= from && d.Line <= line && line <= d.End {
			around, from = parts, d.Line
		}
	}
	if around != nil {
		return append(found, around)
	}
	opened := false
	for place, parts := range places {
		if r.own[place] {
			found, opened = append(found, parts), true
		}
	}
	if top := places[""]; !opened && top != nil {
		found = append(found, top)
	}
	return found
}

// partsUsed are the files of a type it uses something of.
func (r *rubyUser) partsUsed(name string, one *typeParts) (files []string) {
	for _, file := range one.hold {
		if !one.module && (len(one.hold) == 1 || r == nil || r.meets[name]) || r.takesFrom(name, one, file) {
			files = append(files, file)
		}
	}
	if r == nil || len(files) == len(one.hold) && len(one.open) == 0 {
		return files
	}
	// A call no def answers is made by a line that names it, as attr_accessor
	// :kept does, or is asked of the whole, as Words.instance_methods is.
	for _, call := range r.calls[name] {
		if call.place != "" && call.place != one.in {
			continue // another type of that name
		}
		if slices.ContainsFunc(one.hold, func(file string) bool {
			return slices.ContainsFunc(one.held[file], func(d declaration) bool { return strings.TrimRight(d.Name, "?!=") == call.name })
		}) {
			continue
		}
		makes := regexp.MustCompile(`(?m)^[ \t]*(?:def ` + name + `\.|[a-z]\w*[ (]+(?:[^#\n]*[ ,(])?:)` + call.name + `\b`)
		made := slices.DeleteFunc(slices.Concat(one.hold, one.open), func(file string) bool { return !makes.MatchString(r.texts[file]) })
		if len(made) == 0 && one.in != "" {
			made = one.hold
		}
		files = append(files, made...)
	}
	return files
}

// takesFrom reports that it uses something a module holds in one of its files:
// by its joined name, by a constant's own name, or by taking it as a whole.
func (r *rubyUser) takesFrom(module string, one *typeParts, file string) bool {
	if r == nil {
		return false
	}
	return slices.ContainsFunc(r.whole[module], func(place string) bool { return place == "" || place == one.in }) || slices.ContainsFunc(one.held[file], func(d declaration) bool {
		return r.uses[d.Name] && (r.joined[[2]string{module, strings.TrimRight(d.Name, "?!=")}] || d.Kind == "constant" && !r.own[d.Name])
	})
}

var (
	joinedTo = regexp.MustCompile(`(\w+)(\.|::)$`)
	joinedOn = regexp.MustCompile(`^\.(\w+)`)
)

// onlyAsked is what stands before a name in defined?(Shop): is it loaded.
var onlyAsked = regexp.MustCompile(`\bdefined\?[ (]*[\w:]*$`)

var opensType = regexp.MustCompile(`(?m)^[ \t]*(?:#.*|(?:class|module)[ \t]+(?:<<[ \t]*)?[\w:]+|def[ \t]+[A-Z]\w*)`)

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
		if len(declares[endingOf(at.file)+"\x00"+at.name]) > 2 {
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
			in := declares[endingOf(user)+"\x00"+u.Name]
			if len(in) > 2 {
				continue // a name many files declare says nothing of which is meant
			}
			for _, in := range in {
				// In Go a small first letter keeps a name in its own folder.
				if path.Ext(user) == ".go" && u.Name[0] >= 'a' && u.Name[0] <= 'z' && path.Dir(in) != path.Dir(user) {
					continue
				}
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
		if size += len(line) + 1; Limits.SearchMatches > 0 && len(out) >= Limits.SearchMatches || size > agent.ResultRoom(ctx, Limits.SearchKB) {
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
	exact, at := 0, "" // the lines that declare this very name, and the last one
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
			if d.Name == filter && at != fmt.Sprint(name, d.Line) {
				at = fmt.Sprint(name, d.Line)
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
		said := "No declaration found. search_files finds any words."
		if _, links := p.unreadFiles(files); links > 0 {
			said += "\n" + linksOut(links)
		}
		return agent.ToolResult{Content: said}, nil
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
			head += fmt.Sprintf(" (it is declared in %d places, and a name does not tell which)", exact)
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
	large, links := p.unreadFiles(files)
	if len(large) > 0 {
		out = append(out, "Too large to read, so what they declare and use is not known: "+fewOf(large))
	}
	if links > 0 {
		out = append(out, linksOut(links))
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

// leadsOut reports a link that could not be followed inside the project.
func leadsOut(root *os.Root, name string, err error) bool {
	if err == nil || notCode(name) {
		return false
	}
	info, err := root.Lstat(name)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func linksOut(count int) string {
	return fmt.Sprintf("%d file(s) are links that lead out of the project, so they were not read.", count)
}

// unreadFiles are the texts too large to read whole.
func (p *Project) unreadFiles(files []string) (large []string, out int) {
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return nil, 0
	}
	defer root.Close()
	var odd []string // links, and files past the size
	var mu sync.Mutex
	var looking sync.WaitGroup
	for part := range slices.Chunk(files, max(1, len(files)/runtime.GOMAXPROCS(0)+1)) {
		looking.Go(func() {
			for _, name := range part {
				if notCode(name) || isSecret(name) {
					continue
				}
				if info, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(name))); err == nil && info.Mode().IsRegular() && info.Size() <= maxFileBytes() {
					continue
				}
				mu.Lock()
				odd = append(odd, name)
				mu.Unlock()
			}
		})
	}
	looking.Wait()
	slices.Sort(odd)
	for _, name := range odd {
		if p.linksToPrivate(name) {
			continue
		}
		info, err := root.Stat(name)
		if leadsOut(root, name, err) {
			out++
		} else if err == nil && info.Mode().IsRegular() && info.Size() > maxFileBytes() && textFile(root, name) {
			large = append(large, name)
		}
	}
	return large, out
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
