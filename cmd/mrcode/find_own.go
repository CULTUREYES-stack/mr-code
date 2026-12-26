package main

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// ownThing is one thing Mr. Code has or can reach: a skill, a tool, a server,
// a command, a part of his guide.
type ownThing struct {
	kind, name, text, line string
	score                  float64
}

func plainWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// lookFor are the words of a search, each once, without their endings.
func lookFor(query string) []string {
	var out []string
	for _, word := range plainWords(query) {
		for _, end := range []string{"ing", "ed", "s"} {
			if cut, ok := strings.CutSuffix(word, end); ok && len(cut) >= 4 && !strings.HasSuffix(word, "ss") {
				word = cut
				break
			}
		}
		if !slices.Contains(out, word) {
			out = append(out, word)
		}
	}
	return out
}

func isWord(token, word string) bool {
	return token == word || token == word+"s" || len(word) >= 4 && strings.HasPrefix(token, word)
}

// rankThings puts what fits the words first (BM25): a rare word says more than
// a common one, and a word in the name more than one in the description. What
// does not come near the best is left out.
func rankThings(things []ownThing, query string) []ownThing {
	words := lookFor(query)
	hits := make([][]float64, len(things))
	sizes := make([]float64, len(things))
	among := make([]float64, len(words))
	total := 0.0
	for i, thing := range things {
		names, text := plainWords(thing.name), plainWords(thing.text)
		sizes[i] = float64(len(names) + len(text))
		total += sizes[i]
		hits[i] = make([]float64, len(words))
		for w, word := range words {
			if slices.ContainsFunc(names, func(t string) bool { return isWord(t, word) }) {
				hits[i][w] = 3
			}
			for _, token := range text {
				if isWord(token, word) {
					hits[i][w]++
				}
			}
			if hits[i][w] > 0 {
				among[w]++
			}
		}
	}
	const k, b, near = 1.2, 0.5, 0.4
	var found []ownThing
	for i, thing := range things {
		for w, n := range hits[i] {
			if n > 0 {
				rare := math.Log(1 + (float64(len(things))-among[w]+0.5)/(among[w]+0.5))
				thing.score += rare * n * (k + 1) / (n + k*(1-b+b*sizes[i]*float64(len(things))/total))
			}
		}
		if thing.score > 0 {
			found = append(found, thing)
		}
	}
	slices.SortStableFunc(found, func(a, b ownThing) int {
		return cmp.Or(cmp.Compare(b.score, a.score), strings.Compare(a.name, b.name))
	})
	for i := range found {
		if found[i].score < near*found[0].score {
			return found[:i]
		}
	}
	return found
}

// The kinds a search answers with, each with the way to use what it lists.
const (
	kindTools    = "Connected tools, yours to call"
	kindServers  = "MCP servers not connected: connect one with mcp_servers"
	kindForeign  = "MCP servers in other agents' settings, not yours yet: the owner brings one in from /mcp, Bring in from other agents. Tell them when one fits"
	kindCommands = "Commands the owner types"
	kindGuide    = `Your own guide, to open with use_skill {"name": "` + aboutSelf + `", "file": …}`
	kindSkills   = `Skills, to load with use_skill {"name": …}`
)

func skillThings(paths map[string]skillLocation, trusted bool) []ownThing {
	things := make([]ownThing, 0, len(paths))
	for name, location := range paths {
		if strings.HasPrefix(location.source, "project") && !trusted {
			continue
		}
		about := skillAbout(location)
		things = append(things, ownThing{kind: kindSkills, name: name, text: about + " " + location.source,
			line: "- " + name + " (" + location.source + "): " + clipRunes(about, 200)})
	}
	return things
}

// ownThings is everything a search looks through.
func (m *model) ownThings(paths map[string]skillLocation) []ownThing {
	things := skillThings(paths, m.projectTrusted)
	connected := ""
	for _, tool := range m.connectedTools() {
		spec := tool.Spec()
		connected += " " + spec.Name
		about := oneLine(spec.Description)
		things = append(things, ownThing{kind: kindTools, name: spec.Name, text: about, line: "- " + spec.Name + ": " + clipRunes(about, 160)})
	}
	plugins := map[string]string{}
	for _, p := range loadPlugins(pluginConfigDir()).Installed {
		plugins[p.Name] = p.Description
	}
	for name, server := range discoverMCPHere(m) {
		if server.inProject && !m.projectTrusted || strings.Contains(connected, " mcp_"+name+"_") {
			continue
		}
		about := oneLine(plugins[server.plugin])
		thing := ownThing{kind: kindServers, name: name, text: about, line: strings.TrimSuffix("- "+name+": "+clipRunes(about, 160), ": ")}
		if server.foreign {
			thing.kind, thing.line = kindForeign, "- "+name+" ("+agentOf(server.source)+")"
		}
		things = append(things, thing)
	}
	for _, c := range slashCommands {
		things = append(things, ownThing{kind: kindCommands, name: c.Name, text: c.Description, line: "- /" + c.Name + ": " + c.Description})
	}
	if location, ok := paths[aboutSelf]; ok && location.source == ownSource {
		for path, text := range ownSkillFiles() {
			if file, ok := strings.CutPrefix(path, aboutSelf+"/"); ok && file != "SKILL.md" {
				title, body, _ := strings.Cut(strings.TrimPrefix(text, "# "), "\n")
				things = append(things, ownThing{kind: kindGuide, name: title, text: body, line: "- " + file + ": " + title})
			}
		}
	}
	return things
}

// foundText lists the best of each kind, the kind with the best match first.
func foundText(found []ownThing, most int) string {
	var kinds []string
	lines, left := map[string][]string{}, map[string]int{}
	for _, thing := range found {
		if !slices.Contains(kinds, thing.kind) {
			kinds = append(kinds, thing.kind)
		}
		if len(lines[thing.kind]) == most {
			left[thing.kind]++
			continue
		}
		lines[thing.kind] = append(lines[thing.kind], thing.line)
	}
	var said []string
	for _, kind := range kinds {
		title := kind
		if left[kind] > 0 {
			title += " (" + tasksWordAs(left[kind], "more weaker match") + "; other words change the order)"
		}
		said = append(said, title+":\n"+strings.Join(lines[kind], "\n"))
	}
	return strings.Join(said, "\n\n")
}

// knowHow is what Mr. Code has for the work, by the words he names it with.
func (m *model) knowHow(words string) string {
	if strings.TrimSpace(words) == "" {
		return ""
	}
	paths, done, err := m.findSkills()
	defer done()
	if err != nil {
		return ""
	}
	// The work needs what can be used in it, not how Mr. Code is typed to.
	things := slices.DeleteFunc(m.ownThings(paths), func(t ownThing) bool { return t.kind == kindCommands || t.kind == kindGuide })
	found := rankThings(things, words)
	if len(found) == 0 {
		return ""
	}
	return "\nWhat you have for it, by its own words; use what fits, and hand its name to the Coder.\n" + foundText(found, 4) + "\n"
}

// madeOf are the packages the open project's build files ask for, a scope
// (@aws-sdk/client-s3) counted as one too.
func (m *model) madeOf() []string {
	if m.launch || m.root == "" {
		return nil
	}
	var names []string
	for _, file := range []string{"package.json", "composer.json", "go.mod", "requirements.txt", "pyproject.toml", "Gemfile", "Cargo.toml", "pubspec.yaml", "Podfile"} {
		path := filepath.Join(m.root, file)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			continue
		}
		data, _ := os.ReadFile(path)
		for _, name := range packageNames(file, data) {
			for _, part := range strings.Split(strings.TrimPrefix(strings.ToLower(name), "@"), "/") {
				if len(part) > 2 && !slices.Contains(names, part) {
					names = append(names, part)
				}
			}
		}
	}
	return names
}

var (
	packageLine = regexp.MustCompile(`(?m)^\s*(?:gem\s+|pod\s+)?["']?([A-Za-z][\w.-]{2,})["']?\s*(?:[=<>~!:,\[]|$)`)
	goModLine   = regexp.MustCompile(`(?m)^\s*(?:require\s+)?[\w.-]+\.[a-z]+/\S*?([\w.-]+?)(?:/v\d+)?\s+v\S+\s*$`)
)

// packageNames are the packages a build file asks for itself.
func packageNames(file string, data []byte) []string {
	if strings.HasSuffix(file, ".json") {
		var named struct {
			Dependencies, DevDependencies, Require map[string]any
		}
		_ = json.Unmarshal(data, &named)
		var out []string
		for _, group := range []map[string]any{named.Dependencies, named.DevDependencies, named.Require} {
			out = append(out, slices.Collect(maps.Keys(group))...)
		}
		return out
	}
	lines := packageLine
	if file == "go.mod" {
		lines = goModLine
	}
	var out []string
	for _, found := range lines.FindAllStringSubmatch(string(data), 300) {
		// Go's own additions are named after everyday words: net, image, text.
		if strings.Contains(found[0], "golang.org/x/") {
			continue
		}
		out = append(out, found[1])
	}
	return out
}

// fitting are the skills named after something the project is made of, the
// plainest name first.
func fitting(names, madeOf []string, most int) []string {
	fits := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return !slices.ContainsFunc(madeOf, func(part string) bool {
			return strings.Contains("-"+strings.ToLower(name)+"-", "-"+part+"-")
		})
	})
	slices.SortFunc(fits, func(a, b string) int { return cmp.Or(len(a)-len(b), strings.Compare(a, b)) })
	return fits[:min(len(fits), most)]
}
