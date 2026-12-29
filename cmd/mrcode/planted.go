package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The mistakes a release has to survive, in any language: a private file
// added tomorrow, and public code that uses a private file. Mr. Code makes
// each in a copy, builds what ships and looks for the mark he planted. The
// same is first done with a public file: if that mark does not ship either,
// the plant proves nothing, and he says so.

// language is how one plants a text in a source file and uses it from another.
type language struct {
	// file is a new source file that holds the mark, beside neighbour.
	file func(neighbour, mark string) string
	// name is what that file is called, without its ending.
	name string
	// define puts the mark into a file that is there; use makes another file
	// use it, or is "" when it cannot. from and to are paths in the project.
	define func(text, mark string) string
	use    func(p planting, from, to string) string
}

// planting is the copy a plant is made in.
type planting struct{ dir string }

func (p planting) read(rel string) string {
	data, _ := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(rel)))
	return string(data)
}

func (p planting) write(rel, text string) error {
	return os.WriteFile(filepath.Join(p.dir, filepath.FromSlash(rel)), []byte(text), 0o600)
}

var (
	scriptFile  = regexp.MustCompile(`\.(ts|tsx|mts|js|jsx|mjs)$`)
	notSource   = regexp.MustCompile(`\.d\.m?ts$|\.config\.\w+$|(^|/)(setup|conftest|package-info|module-info)\.\w+$`)
	usesImport  = regexp.MustCompile(`(?m)^\s*(import|export)\b`)
	goPackage   = regexp.MustCompile(`(?m)^package\s+(\w+).*$`)
	goModule    = regexp.MustCompile(`(?m)^module\s+(\S+)`)
	javaPackage = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;?`)
	javaClass   = regexp.MustCompile(`(?m)^\s*(?:public\s+)?(?:final\s+|abstract\s+)*class\s+(\w+)[^{]*\{`)
)

func addLine(text, line string) string { return strings.TrimRight(text, "\n") + "\n" + line + "\n" }

// alone is a file that holds only its mark, whatever stands beside it.
func alone(line string) func(string, string) string {
	return func(_, mark string) string { return strings.ReplaceAll(line, "MARK", mark) + "\n" }
}

func defines(line string) func(string, string) string {
	return func(text, mark string) string { return addLine(text, strings.ReplaceAll(line, "MARK", mark)) }
}

var scriptLanguage = language{name: "mrcodePlantedFile",
	file: alone(`export const mrcodePlanted = "MARK";`), define: defines(`export const mrcodePlanted = "MARK";`),
	use: func(p planting, from, to string) string {
		if text := p.read(from); !usesImport.MatchString(text) || !usesImport.MatchString(p.read(to)) {
			return ""
		}
		rel, err := filepath.Rel(filepath.FromSlash(path.Dir(to)), filepath.FromSlash(from))
		if err != nil {
			return ""
		}
		if rel = filepath.ToSlash(rel); !strings.HasPrefix(rel, ".") {
			rel = "./" + rel
		}
		if ext := path.Ext(rel); ext == ".ts" || ext == ".tsx" {
			rel = strings.TrimSuffix(rel, ext)
		}
		return addLine(p.read(to), `import * as mrcodePlantedHere from "`+rel+`"; Reflect.set(globalThis, "mrcodePlantedHere", mrcodePlantedHere);`)
	}}

const goPlant = "var MrcodePlanted = \"MARK\"\n\nfunc init() {\n\tif len(MrcodePlanted) == 1 {\n\t\tpanic(MrcodePlanted)\n\t}\n}"

var languages = map[string]language{
	".go": {name: "mrcodeplanted",
		file: func(neighbour, mark string) string {
			return goPackage.FindString(neighbour) + "\n\n" + strings.ReplaceAll(goPlant, "MARK", mark) + "\n"
		},
		define: defines(goPlant),
		use: func(p planting, from, to string) string {
			text, module := p.read(to), goModule.FindStringSubmatch(p.read("go.mod"))
			if path.Dir(from) == path.Dir(to) {
				return text // One package: what it holds is used already.
			}
			at := goPackage.FindStringIndex(text)
			private := goPackage.FindStringSubmatch(p.read(from))
			if at == nil || module == nil || private == nil || private[1] == "main" {
				return ""
			}
			within := func(rel string) string {
				return strings.TrimSuffix(module[1]+"/"+strings.TrimPrefix(path.Dir(rel), "."), "/")
			}
			if strings.Contains(p.read(from), `"`+within(to)+`"`) {
				return "" // It would only make the two import each other.
			}
			return text[:at[1]] + "\n\nimport _ \"" + within(from) + "\"\n" + text[at[1]:]
		}},
	".py": {name: "mrcode_planted", file: alone(`mrcode_planted = "MARK"`), define: defines(`mrcode_planted = "MARK"`),
		use: func(p planting, from, to string) string {
			name := strings.TrimSuffix(from, ".py")
			// A package is named from its top folder, the first without an
			// __init__.py above it, or from beside the file that uses it.
			if dir := path.Dir(to); dir != "." && strings.HasPrefix(name, dir+"/") {
				if _, err := os.Stat(filepath.Join(p.dir, filepath.FromSlash(dir), "__init__.py")); err != nil {
					name = strings.TrimPrefix(name, dir+"/")
				}
			}
			name = strings.TrimPrefix(name, "src/")
			return addLine(p.read(to), "import "+strings.ReplaceAll(name, "/", ".")+" as _mrcode_planted")
		}},
	".java": {name: "MrcodePlanted",
		file: func(neighbour, mark string) string {
			return strings.TrimSpace(javaPackage.FindString(neighbour)) + "\npublic class MrcodePlanted { public static final String MRCODE_PLANTED = \"" + mark + "\"; public static String mrcodeHeld() { return MRCODE_PLANTED; } }\n"
		},
		define: func(text, mark string) string {
			at := javaClass.FindStringIndex(text)
			if at == nil {
				return text
			}
			return text[:at[1]] + "\n    public static final String MRCODE_PLANTED = \"" + mark + "\";\n    public static String mrcodeHeld() { return MRCODE_PLANTED; }" + text[at[1]:]
		},
		use: func(p planting, from, to string) string {
			class := javaClass.FindStringSubmatch(p.read(from))
			if class == nil {
				return ""
			}
			name := class[1]
			if pack := javaPackage.FindStringSubmatch(p.read(from)); pack != nil {
				name = pack[1] + "." + name
			}
			return addLine(p.read(to), "class MrcodePlantedUse"+strings.TrimSuffix(path.Base(to), ".java")+" { String held() { "+name+".mrcodeHeld(); return "+name+".MRCODE_PLANTED; } }")
		}},
	".swift": {name: "MrcodePlanted", file: alone(`public func mrcodePlanted() -> String { return "MARK" }`)},
	".rb":    {name: "mrcode_planted", file: alone(`MRCODE_PLANTED = "MARK"`)},
	".php":   {name: "mrcode_planted", file: alone(`<?php $mrcodePlanted = "MARK";`)},
	".json":  {name: "mrcode-planted", file: alone(`{"mrcodePlanted": "MARK"}`)},
	".yml":   {name: "mrcode-planted", file: alone(`mrcodePlanted: "MARK"`)},
	".yaml":  {name: "mrcode-planted", file: alone(`mrcodePlanted: "MARK"`)},
	".sh":    {name: "mrcode-planted", file: alone(`MRCODE_PLANTED="MARK"`)},
	".kt": {name: "MrcodePlanted", file: func(neighbour, mark string) string {
		return strings.TrimSpace(javaPackage.FindString(neighbour)) + "\nconst val MRCODE_PLANTED = \"" + mark + "\"\nclass MrcodePlanted { fun held() = MRCODE_PLANTED }\n"
	}},
	".cs": {name: "MrcodePlanted", file: alone(`public class MrcodePlanted { public string Held() { return "MARK"; } }`)},
}

func languageOf(rel string) language {
	if scriptFile.MatchString(rel) {
		return scriptLanguage
	}
	if l, ok := languages[path.Ext(rel)]; ok {
		return l
	}
	return language{name: "mrcode-planted", file: alone("MARK")}
}

// plantedLeaks says which of the two mistakes the release lets through.
func (m *model) plantedLeaks(ctx context.Context, planID string, b spec.Blueprint, private, builders []string) ([]string, error) {
	files, err := m.project.Files(ctx)
	if err != nil {
		return nil, err
	}
	// Public files a private one could be mixed up with, the nearest first.
	public := func(secret string) []string {
		same := func(rel string) bool {
			return path.Ext(rel) == path.Ext(secret) || scriptFile.MatchString(rel) && scriptFile.MatchString(secret)
		}
		out := slices.DeleteFunc(slices.Clone(files), func(rel string) bool {
			return !same(rel) || slices.Contains(private, rel) || tools.NamedBy(b.NeverShips, rel) || slices.Contains(builders, rel) || notSource.MatchString(rel) || testFile(rel)
		})
		near := func(rel string) int {
			n := 0
			for i, part := range strings.Split(rel, "/") {
				if parts := strings.Split(secret, "/"); i >= len(parts) || parts[i] != part {
					break
				}
				n++
			}
			return -n
		}
		slices.SortStableFunc(out, func(a, c string) int { return near(a) - near(c) })
		return out
	}
	var held, refused, untried []string
	// Each needs builds of its own, so a few stand for the rest; what they do
	// not stand for is named.
	const kindsMost, usedMost = 2, 3
	added, used, tried := map[string]bool{}, 0, map[string]bool{}
	for _, secret := range private {
		if !slices.Contains(files, secret) || notSource.MatchString(secret) || testFile(secret) {
			continue
		}
		l, users := languageOf(secret), public(secret)
		beside := func(rel string) string { return path.Join(path.Dir(rel), l.name+path.Ext(rel)) }
		// A private file added tomorrow, where a folder or a pattern is private.
		if fresh, kind := beside(secret), path.Dir(secret)+path.Ext(secret); tools.NamedBy(b.NeverShips, fresh) && !added[kind] && len(added) >= kindsMost {
			added[kind] = true
			untried = append(untried, "a new private file, "+fresh)
		} else if tools.NamedBy(b.NeverShips, fresh) && !added[kind] {
			added[kind] = true
			plant := func(like string) func(planting, string) (bool, error) {
				return func(p planting, mark string) (bool, error) {
					return true, p.write(beside(like), l.file(p.read(like), mark))
				}
			}
			var controls []func(planting, string) (bool, error)
			for _, place := range ends(users) {
				controls = append(controls, plant(place))
			}
			leaks, stops, sure, err := m.plant(ctx, b, "", plant(secret), controls...)
			switch what := "a new private file, " + fresh; {
			case err != nil:
				return nil, err
			case stops == needlessly:
				return stoppedFor(b, what), nil
			case len(leaks) > 0:
				return naming(leaks, "nothing stops "+what+", from shipping. In a copy, one was added and released with its content"), nil
			case sure:
				held = append(held, what)
			default:
				untried = append(untried, what)
			}
		}
		// Public code that uses it.
		if tried[secret] || l.use == nil || len(users) == 0 {
			continue
		}
		if used >= usedMost {
			untried = append(untried, "public code that uses "+secret)
			continue
		}
		if scriptFile.MatchString(secret) && strings.Contains(secret, "/") {
			// Packages under one roof do not import each other by path.
			top, _, _ := strings.Cut(secret, "/")
			users = slices.DeleteFunc(users, func(rel string) bool { return !strings.HasPrefix(rel, top+"/") })
		}
		used, tried[secret] = used+1, true
		use := func(define func(p planting, mark string) (string, error)) func(planting, string) (bool, error) {
			return func(p planting, mark string) (bool, error) {
				from, err := define(p, mark)
				if err != nil {
					return false, err
				}
				any := false
				for _, user := range users {
					if text := l.use(p, from, user); text != "" {
						any = true
						if err := p.write(user, text); err != nil {
							return false, err
						}
					}
				}
				return any, nil
			}
		}
		if len(users) == 0 {
			untried = append(untried, "public code that uses "+secret)
			continue
		}
		var controls []func(planting, string) (bool, error)
		for _, place := range ends(users) {
			controls = append(controls, use(func(p planting, mark string) (string, error) {
				return beside(place), p.write(beside(place), l.file(p.read(place), mark))
			}))
		}
		leaks, stops, sure, err := m.plant(ctx, b, secret, use(func(p planting, mark string) (string, error) {
			return secret, p.write(secret, l.define(p.read(secret), mark))
		}), controls...)
		switch what := "public code that uses " + secret; {
		case err != nil:
			return nil, err
		case stops == needlessly:
			return stoppedFor(b, what), nil
		case stops == rightly:
			refused = append(refused, what)
		case len(leaks) > 0:
			return naming(leaks, "nothing stops "+secret+" from shipping. In a copy, a public file that uses it was released with its content"), nil
		case sure:
			held = append(held, what)
		default:
			untried = append(untried, what)
		}
	}
	if len(held) > 0 {
		m.step("Planted in a copy, and the release kept it out: " + strings.Join(held, "; ") + ".")
	}
	if len(refused) > 0 {
		m.step("Planted in a copy, and the release stopped rather than ship it: " + strings.Join(refused, "; ") + ".")
	}
	if len(untried) > 0 {
		more := ""
		if len(untried) > 4 {
			more = fmt.Sprintf("; and %d more", len(untried)-4)
		}
		m.shipsUnknown(planID, "Not known here whether it could ship: "+strings.Join(untried[:min(4, len(untried))], "; ")+more+".")
	}
	return nil, nil
}

// ends are the first and the last of a list: the public file nearest to the
// private one, which a release may keep out too, and the farthest.
func ends(list []string) []string {
	if len(list) < 2 {
		return list
	}
	return []string{list[0], list[len(list)-1]}
}

func naming(leaks []string, what string) []string {
	for i, leak := range leaks {
		file, _, _ := strings.Cut(leak, ": ")
		leaks[i] = file + ": " + what
	}
	return leaks
}

// A release that stops on a planted private file does so rightly only when what
// ships does not work without that file.
const (
	needlessly = "needlessly"
	rightly    = "rightly"
)

func stoppedFor(b spec.Blueprint, what string) []string {
	return []string{fmt.Sprintf(notDelivered+"`%s` stops when there is %s, though what ships works without that file. What makes the release must leave a private file out and go on", b.ShipsBy, what)}
}

// plant makes the mistake in a copy and builds what ships. sure says that
// the same made with a public file does ship, so a clean answer means
// something. A leak needs no such control. used is the private file that public
// code uses, or "" when nothing uses it; stops says whether the release had to
// stop for it.
func (m *model) plant(ctx context.Context, b spec.Blueprint, used string, mistake func(planting, string) (bool, error), controls ...func(planting, string) (bool, error)) (leaks []string, stops string, sure bool, err error) {
	try := func(make func(planting, string) (bool, error), without string) (leaks []string, stopped bool, err error) {
		dir, done, _, err := m.releaseCopy(ctx, b.ShipsBy)
		if err != nil {
			return nil, false, err
		}
		defer done()
		mark, err := newMark()
		if err != nil {
			return nil, false, err
		}
		if ok, err := make(planting{dir}, mark); err != nil || !ok {
			return nil, false, err
		}
		if without != "" {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(without))); err != nil {
				return nil, false, err
			}
		}
		ran, _, err := m.release(ctx, dir, b.ShipsBy)
		if err != nil {
			return nil, false, err
		}
		if ran && without != "" {
			why, _, err := m.received(ctx, b, dir, done)
			return nil, why != "" || b.UsedBy == "", err
		}
		leaks, _, err = m.project.Leaks(ctx, dir, b.Ships, nil, []string{mark}, nil)
		return leaks, !ran, err
	}
	leaks, stopped, err := try(mistake, "")
	if err != nil || len(leaks) > 0 {
		return leaks, "", false, err
	}
	for _, control := range controls {
		seen, _, err := try(control, "")
		if err != nil {
			return nil, "", false, err
		}
		if sure = len(seen) > 0; sure {
			break
		}
	}
	if !stopped || !sure {
		return nil, "", sure, nil
	}
	if used != "" {
		if _, stopped, err = try(mistake, used); err != nil || stopped {
			return nil, rightly, sure, err
		}
	}
	return nil, needlessly, sure, nil
}

func newMark() (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return "mrcode-planted-" + hex.EncodeToString(random), nil
}
