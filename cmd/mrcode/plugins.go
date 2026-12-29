package main

// Plugins come from marketplaces in the format Claude Code uses: a git
// repository (or a folder) with .claude-plugin/marketplace.json listing
// plugins, each a folder of skills/ and MCP servers (.mcp.json or the
// mcpServers of .claude-plugin/plugin.json). A repository with no marketplace
// file is read as one plugin. git runs with the person's own credentials, so
// a private repository works the way it does for their other tools.
// Mr. Code uses a plugin's skills and MCP servers; it says which other parts
// (commands, agents, hooks) a plugin has that it does not use.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
)

var pluginName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type marketplaceRecord struct {
	Name   string `json:"name"`
	Source string `json:"source"` // what the owner typed
	Path   string `json:"path"`   // the folder holding .claude-plugin/
	Local  bool   `json:"local,omitempty"`
}

type installedPlugin struct {
	Name        string `json:"name"`
	Marketplace string `json:"marketplace"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
	Own         bool   `json:"own,omitempty"` // Mr. Code fetched it into its own folder
}

type pluginState struct {
	Marketplaces []marketplaceRecord `json:"marketplaces"`
	Installed    []installedPlugin   `json:"installed"`
}

type marketEntry struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Category    string          `json:"category"`
	Source      json.RawMessage `json:"source"`
}

// group is the category its marketplace gives it, as a heading.
func (e marketEntry) group() string {
	name := strings.TrimSpace(e.Category)
	if name == "" {
		return otherGroup
	}
	first, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[size:]
}

const otherGroup = "Other"

// pluginGroups is the category of every plugin its marketplace lists, by
// "name@marketplace".
func pluginGroups(state pluginState) map[string]string {
	groups := map[string]string{}
	for _, market := range state.Marketplaces {
		listing, err := readMarket(market.Path, market.Name)
		if err != nil {
			continue
		}
		for _, entry := range listing.Plugins {
			groups[entry.Name+"@"+market.Name] = entry.group()
		}
	}
	return groups
}

// byGroup folds a long list into one row for each group, in order, with how
// many it holds; typing still searches every row.
func (m *model) byGroup(title string, first, all []menuItem, word string) {
	var order []string
	groups := map[string][]menuItem{}
	for _, item := range all {
		if _, seen := groups[item.group]; !seen {
			order = append(order, item.group)
		}
		groups[item.group] = append(groups[item.group], item)
	}
	items := first
	for _, name := range order {
		rows := groups[name]
		items = append(items, menuItem{label: name, detail: tasksWordAs(len(rows), word), pick: func(m *model) tea.Cmd {
			m.openMenu(title+" · "+name, rows)
			return nil
		}})
	}
	menu := m.openMenu(title, items)
	menu.all = all
}

type marketFile struct {
	Name    string        `json:"name"`
	Plugins []marketEntry `json:"plugins"`
}

// pluginsDir is Mr. Code's plugins folder in the given home: ~/.mrcode/plugins.
func pluginsDir(home string) string {
	dir := filepath.Join(home, ".mrcode", "plugins")
	if home == pluginConfigDir() {
		// Until the move from where 1.3 kept them is done, they are used there.
		if _, err := os.Stat(dir); err != nil {
			if legacy := legacyPluginsDir(); legacy != "" {
				if _, err := os.Stat(legacy); err == nil {
					return legacy
				}
			}
		}
	}
	return dir
}

func pluginConfigDir() string {
	dir, _ := os.UserHomeDir()
	return dir
}

func loadPlugins(configDir string) pluginState {
	var state pluginState
	data, err := os.ReadFile(filepath.Join(pluginsDir(configDir), "plugins.json"))
	if err == nil {
		_ = json.Unmarshal(data, &state)
	}
	return state
}

// pluginsFault says why the list of plugins cannot be read, or "".
func pluginsFault(configDir string) string {
	path := filepath.Join(pluginsDir(configDir), "plugins.json")
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &pluginState{})
	}
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return path + " cannot be read, so no plugin is in use: " + err.Error()
}

// changePlugins changes the list as it is on disk now, one window at a time.
func changePlugins(configDir string, with func(*pluginState)) error {
	release, err := holdFile(filepath.Join(pluginsDir(configDir), "plugins.json"))
	if err != nil {
		return err
	}
	defer release()
	state := loadPlugins(configDir)
	with(&state)
	return savePlugins(configDir, state)
}

func savePlugins(configDir string, state pluginState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeState(filepath.Join(pluginsDir(configDir), "plugins.json"), data, false)
}

// gitFetch never prompts: a private repository needs a credential helper or
// SSH key. It takes one commit of a repository, without history, and only the
// folder a plugin lives in when path names one: a plugin that is one folder
// of a large repository costs that folder, not the repository.
func gitFetch(ctx context.Context, url, ref, sha, path, dir string) error {
	// A value that starts with a dash would be read by git as an option.
	for _, value := range []string{url, ref, sha} {
		if strings.HasPrefix(strings.TrimSpace(value), "-") {
			return fmt.Errorf("refused the source %q: it starts with a dash", value)
		}
	}
	if err := runGit(ctx, "", "init", "--quiet", dir); err != nil {
		return err
	}
	if err := runGit(ctx, dir, "remote", "add", "origin", url); err != nil {
		return err
	}
	target := sha
	if target == "" {
		target = ref
	}
	if target == "" {
		target = "HEAD"
	}
	if err := runGit(ctx, dir, "fetch", "--quiet", "--depth", "1", "--filter=blob:none", "origin", target); err != nil {
		return err
	}
	if path = strings.Trim(path, "/"); path != "" && path != "." {
		if err := runGit(ctx, dir, "sparse-checkout", "set", "--no-cone", "/"+path+"/"); err != nil {
			return err
		}
	}
	return runGit(ctx, dir, "checkout", "--quiet", "FETCH_HEAD")
}

func runGit(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "Authentication failed") || strings.Contains(msg, "could not read Username") || strings.Contains(msg, "Permission denied") {
			msg += "\nThis repository needs your sign-in: set up git for it (for GitHub, gh auth login and then gh auth setup-git), then try again."
		}
		return fmt.Errorf("git %s: %s", args[0], msg)
	}
	return nil
}

// repoURL turns what the owner typed into a git URL: owner/repo is GitHub.
func repoURL(source string) (url, ref string) {
	source, ref, _ = strings.Cut(source, "#")
	if regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(source) {
		return "https://github.com/" + strings.TrimSuffix(source, ".git") + ".git", ref
	}
	return source, ref
}

func localSource(source string) bool {
	return strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../") || strings.HasPrefix(source, `.\`) || strings.HasPrefix(source, `..\`) || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~") || filepath.IsAbs(source)
}

// readMarket reads a marketplace folder. With no marketplace file the folder
// is one plugin, named after it.
func readMarket(dir, fallback string) (marketFile, error) {
	market, err := readMarketFile(dir, fallback)
	if err == nil && !pluginName.MatchString(market.Name) {
		err = fmt.Errorf("marketplace name %q is not usable", market.Name)
	}
	return market, err
}

func readMarketFile(dir, fallback string) (marketFile, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "marketplace.json"))
	if errors.Is(err, os.ErrNotExist) {
		if !looksLikePlugin(dir) {
			return marketFile{}, errors.New("no .claude-plugin/marketplace.json, plugin, skills or SKILL.md there")
		}
		name := fallback
		var manifest struct{ Name, Description string }
		if raw, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); err == nil && json.Unmarshal(raw, &manifest) == nil && manifest.Name != "" {
			name = manifest.Name
		}
		return marketFile{Name: name, Plugins: []marketEntry{{Name: name, Description: manifest.Description, Source: json.RawMessage(`"./"`)}}}, nil
	}
	if err != nil {
		return marketFile{}, err
	}
	var market marketFile
	if err := json.Unmarshal(data, &market); err != nil {
		return marketFile{}, fmt.Errorf("marketplace.json: %w", err)
	}
	return market, nil
}

func looksLikePlugin(dir string) bool {
	for _, name := range []string{".claude-plugin/plugin.json", "skills", "SKILL.md", ".mcp.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// addMarketplace fetches a marketplace and records it.
func addMarketplace(ctx context.Context, configDir, source string) (marketplaceRecord, marketFile, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return marketplaceRecord{}, marketFile{}, errors.New("say where the marketplace is: owner/repo, a git URL or a folder")
	}
	var dir string
	local := localSource(source)
	if local {
		if strings.HasPrefix(source, "~") {
			home, _ := os.UserHomeDir()
			source = filepath.Join(home, strings.TrimPrefix(source, "~"))
		}
		abs, err := filepath.Abs(source)
		if err != nil {
			return marketplaceRecord{}, marketFile{}, err
		}
		dir = strings.TrimSuffix(abs, filepath.Join(".claude-plugin", "marketplace.json"))
	} else if strings.HasPrefix(source, "https://") && strings.HasSuffix(source, ".json") {
		// A hosted marketplace.json: only the file is fetched, so its plugins
		// must come from git sources.
		tmp, err := os.MkdirTemp(pluginsDir(configDir), "incoming-")
		if err != nil {
			os.MkdirAll(pluginsDir(configDir), 0700)
			if tmp, err = os.MkdirTemp(pluginsDir(configDir), "incoming-"); err != nil {
				return marketplaceRecord{}, marketFile{}, err
			}
		}
		if err := download(ctx, source, filepath.Join(tmp, ".claude-plugin", "marketplace.json")); err != nil {
			os.RemoveAll(tmp)
			return marketplaceRecord{}, marketFile{}, err
		}
		dir = tmp
	} else {
		if err := os.MkdirAll(pluginsDir(configDir), 0700); err != nil {
			return marketplaceRecord{}, marketFile{}, err
		}
		tmp, err := os.MkdirTemp(pluginsDir(configDir), "incoming-")
		if err != nil {
			return marketplaceRecord{}, marketFile{}, err
		}
		os.Remove(tmp)
		url, ref := repoURL(source)
		if err := gitFetch(ctx, url, ref, "", "", tmp); err != nil {
			os.RemoveAll(tmp)
			return marketplaceRecord{}, marketFile{}, err
		}
		dir = tmp
	}
	base := strings.TrimSuffix(filepath.Base(strings.TrimSuffix(strings.Split(source, "#")[0], "/")), ".git")
	market, err := readMarket(dir, base)
	if err != nil {
		if !local {
			os.RemoveAll(dir)
		}
		return marketplaceRecord{}, marketFile{}, err
	}
	state := loadPlugins(configDir)
	for _, known := range state.Marketplaces {
		if known.Name == market.Name {
			if !local {
				os.RemoveAll(dir)
			}
			return marketplaceRecord{}, marketFile{}, fmt.Errorf("a marketplace named %s is already added; update or remove it from /plugins", market.Name)
		}
	}
	record := marketplaceRecord{Name: market.Name, Source: source, Path: dir, Local: local}
	if !local {
		final := filepath.Join(pluginsDir(configDir), "marketplaces", market.Name)
		os.MkdirAll(filepath.Dir(final), 0700)
		os.RemoveAll(final)
		if err := os.Rename(dir, final); err != nil {
			os.RemoveAll(dir)
			return marketplaceRecord{}, marketFile{}, err
		}
		record.Path = final
	}
	return record, market, changePlugins(configDir, func(state *pluginState) { state.Marketplaces = append(state.Marketplaces, record) })
}

// marketLimit is the most a marketplace's listing may weigh; the largest
// known ones are under 1 MB.
const marketLimit = 32 << 20

func download(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, marketLimit+1))
	if err != nil {
		return err
	}
	if len(data) > marketLimit {
		return fmt.Errorf("%s is larger than %d MB: that is not a marketplace listing", url, marketLimit>>20)
	}
	return os.WriteFile(path, data, 0600)
}

// installPlugin fetches a plugin listed in a marketplace and records it.
func installPlugin(ctx context.Context, configDir string, market marketplaceRecord, entry marketEntry) (installedPlugin, error) {
	plugin := installedPlugin{Name: entry.Name, Marketplace: market.Name, Description: entry.Description}
	if !pluginName.MatchString(entry.Name) {
		return plugin, fmt.Errorf("plugin name %q is not usable", entry.Name)
	}
	var relative string
	if json.Unmarshal(entry.Source, &relative) == nil {
		if !strings.HasPrefix(relative, "./") && relative != "." || strings.Contains(relative, "..") {
			return plugin, fmt.Errorf("plugin %s: source %q must start with ./ and stay inside the marketplace", entry.Name, relative)
		}
		plugin.Path = filepath.Join(market.Path, relative)
		if info, err := os.Stat(plugin.Path); err != nil || !info.IsDir() {
			return plugin, fmt.Errorf("plugin %s: folder %s is missing", entry.Name, relative)
		}
	} else {
		var source struct{ Source, Repo, URL, Path, Ref, SHA string }
		if err := json.Unmarshal(entry.Source, &source); err != nil {
			return plugin, fmt.Errorf("plugin %s: unreadable source", entry.Name)
		}
		url := source.URL
		switch source.Source {
		case "github":
			url, _ = repoURL(source.Repo)
		case "url":
		case "git-subdir":
			if !strings.Contains(url, ":") {
				url, _ = repoURL(url)
			}
		default:
			return plugin, fmt.Errorf("plugin %s comes from a %s source, which Mr. Code does not fetch yet (it fetches git and GitHub sources)", entry.Name, source.Source)
		}
		if url == "" || strings.Contains(source.Path, "..") {
			return plugin, fmt.Errorf("plugin %s: incomplete source", entry.Name)
		}
		dir := filepath.Join(pluginsDir(configDir), "cache", market.Name, entry.Name)
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return plugin, err
		}
		// The one that works stays until the new one is here.
		fresh, err := os.MkdirTemp(filepath.Dir(dir), ".incoming-")
		if err != nil {
			return plugin, err
		}
		defer os.RemoveAll(fresh)
		if err := gitFetch(ctx, url, source.Ref, source.SHA, source.Path, fresh); err != nil {
			return plugin, err
		}
		if info, err := os.Stat(filepath.Join(fresh, source.Path)); err != nil || !info.IsDir() {
			return plugin, fmt.Errorf("plugin %s: folder %s is missing in %s", entry.Name, source.Path, url)
		}
		if err := os.RemoveAll(dir); err != nil {
			return plugin, err
		}
		if err := os.Rename(fresh, dir); err != nil {
			return plugin, err
		}
		plugin.Path, plugin.Own = filepath.Join(dir, source.Path), true
	}
	return plugin, changePlugins(configDir, func(state *pluginState) {
		state.Installed = append(slices.DeleteFunc(state.Installed, func(p installedPlugin) bool {
			return p.Name == plugin.Name && p.Marketplace == plugin.Marketplace
		}), plugin)
	})
}

// removePlugin forgets a plugin and deletes the copy Mr. Code fetched.
func removePlugin(configDir, name, marketplace string) error {
	return changePlugins(configDir, func(state *pluginState) {
		state.Installed = slices.DeleteFunc(state.Installed, func(p installedPlugin) bool {
			same := p.Name == name && p.Marketplace == marketplace
			if same && p.Own {
				os.RemoveAll(filepath.Join(pluginsDir(configDir), "cache", marketplace, name))
			}
			return same
		})
	})
}

// removeMarketplace forgets a marketplace and the plugins installed from it.
func removeMarketplace(configDir, name string) error {
	state := loadPlugins(configDir)
	for _, p := range append([]installedPlugin(nil), state.Installed...) {
		if p.Marketplace == name {
			if err := removePlugin(configDir, p.Name, name); err != nil {
				return err
			}
		}
	}
	os.RemoveAll(filepath.Join(pluginsDir(configDir), "cache", name))
	return changePlugins(configDir, func(state *pluginState) {
		state.Marketplaces = slices.DeleteFunc(state.Marketplaces, func(mk marketplaceRecord) bool {
			if mk.Name == name && !mk.Local {
				os.RemoveAll(filepath.Join(pluginsDir(configDir), "marketplaces", name))
			}
			return mk.Name == name
		})
	})
}

// updateMarketplace pulls a fetched marketplace and refetches the plugins
// installed from it with their own source.
func updateMarketplace(ctx context.Context, configDir, name string) (string, error) {
	state := loadPlugins(configDir)
	var market *marketplaceRecord
	for i := range state.Marketplaces {
		if state.Marketplaces[i].Name == name {
			market = &state.Marketplaces[i]
		}
	}
	if market == nil {
		return "", fmt.Errorf("no marketplace named %s", name)
	}
	if !market.Local {
		if _, err := os.Stat(filepath.Join(market.Path, ".git")); err == nil {
			_, ref := repoURL(market.Source)
			if ref == "" {
				ref = "HEAD"
			}
			if err := runGit(ctx, market.Path, "fetch", "--quiet", "--depth", "1", "--filter=blob:none", "origin", ref); err != nil {
				return "", err
			}
			if err := runGit(ctx, market.Path, "checkout", "--quiet", "FETCH_HEAD"); err != nil {
				return "", err
			}
		} else if strings.HasPrefix(market.Source, "https://") && strings.HasSuffix(market.Source, ".json") {
			// The answer replaces the list only when it is one.
			fresh, err := os.MkdirTemp(pluginsDir(configDir), "incoming-")
			if err != nil {
				return "", err
			}
			defer os.RemoveAll(fresh)
			file := filepath.Join(".claude-plugin", "marketplace.json")
			if err := download(ctx, market.Source, filepath.Join(fresh, file)); err != nil {
				return "", err
			}
			if _, err := readMarket(fresh, market.Name); err != nil {
				return "", err
			}
			if err := os.Rename(filepath.Join(fresh, file), filepath.Join(market.Path, file)); err != nil {
				return "", err
			}
		}
	}
	listing, err := readMarket(market.Path, market.Name)
	if err != nil {
		return "", err
	}
	updated := 0
	var left []string
	for _, p := range state.Installed {
		if p.Marketplace != name || !p.Own {
			continue
		}
		at := slices.IndexFunc(listing.Plugins, func(entry marketEntry) bool { return entry.Name == p.Name })
		if at < 0 {
			left = append(left, p.Name+": no longer in the listing; yours stays as it is")
			continue
		}
		if _, err := installPlugin(ctx, configDir, *market, listing.Plugins[at]); err != nil {
			left = append(left, p.Name+": "+err.Error())
			continue
		}
		updated++
	}
	text := fmt.Sprintf("%s has its newest listing; %s fetched again.", name, tasksWordAs(updated, "plugin"))
	if len(left) > 0 {
		text += " Not updated:\n" + strings.Join(left, "\n")
	}
	var careful []string
	for _, p := range loadPlugins(configDir).Installed {
		if p.Marketplace != name {
			continue
		}
		if check, _ := pluginSkillCheck(p); len(check.found) > 0 {
			careful = append(careful, p.Name+": "+check.found[0])
		}
	}
	if len(careful) > 0 {
		text += "\nSkill check · Be careful with:\n- " + strings.Join(careful, "\n- ") + "\nEach skill's own check is in /skills."
	}
	return text, nil
}

// pluginParts says what a plugin brings: what Mr. Code uses and what it does not.
func pluginParts(dir string) (used, unused []string) {
	has := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
	var manifest map[string]json.RawMessage
	if raw, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); err == nil {
		_ = json.Unmarshal(raw, &manifest)
	}
	if n := len(pluginSkillFolders(dir)); n > 0 {
		used = append(used, fmt.Sprintf("%d skill(s)", n))
	}
	if has(".mcp.json") || manifest["mcpServers"] != nil {
		used = append(used, "MCP servers (connect them from /mcp)")
	}
	for _, part := range []struct{ folder, key, name string }{{"commands", "commands", "commands"}, {"agents", "agents", "agents"}, {"hooks", "hooks", "hooks"}, {".lsp.json", "lspServers", "language servers"}} {
		if has(part.folder) || manifest[part.key] != nil {
			unused = append(unused, part.name)
		}
	}
	return used, unused
}

// pluginSkillFolders are the folders whose sub-folders hold SKILL.md files:
// skills/ and any skills paths plugin.json adds. A plugin with only a root
// SKILL.md is itself one skill, listed with the folder "".
func pluginSkillFolders(dir string) []string {
	var folders []string
	if info, err := os.Stat(filepath.Join(dir, "skills")); err == nil && info.IsDir() {
		folders = append(folders, "skills")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); err == nil {
		var manifest struct{ Skills json.RawMessage }
		if json.Unmarshal(raw, &manifest) == nil && manifest.Skills != nil {
			var paths []string
			var one string
			if json.Unmarshal(manifest.Skills, &one) == nil {
				paths = []string{one}
			} else {
				_ = json.Unmarshal(manifest.Skills, &paths)
			}
			for _, p := range paths {
				clean := filepath.Clean(p)
				if strings.HasPrefix(p, "./") && !strings.HasPrefix(clean, "..") && clean != "skills" {
					folders = append(folders, clean)
				}
			}
		}
	}
	if len(folders) == 0 {
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil {
			folders = append(folders, "")
		}
	}
	return folders
}

// pluginMCPFiles are the files that may hold a plugin's MCP servers.
func pluginMCPFiles(dir string) []string {
	files := []string{filepath.Join(dir, ".mcp.json"), filepath.Join(dir, ".claude-plugin", "plugin.json")}
	if raw, err := os.ReadFile(files[1]); err == nil {
		var manifest struct{ MCPServers json.RawMessage }
		var path string
		if json.Unmarshal(raw, &manifest) == nil && json.Unmarshal(manifest.MCPServers, &path) == nil && strings.HasPrefix(path, "./") && strings.HasSuffix(path, ".json") && !strings.Contains(path, "..") {
			files = append(files, filepath.Join(dir, path))
		}
	}
	return files
}

// expandPluginRoot fills ${CLAUDE_PLUGIN_ROOT}, as plugins expect.
func expandPluginRoot(text, dir string) string {
	return strings.ReplaceAll(text, "${CLAUDE_PLUGIN_ROOT}", dir)
}

// The /plugins lists.

type pluginsMsg struct {
	title, text string
	open        func(m *model)
}

func (m *model) pluginsCommand(parts []string) tea.Cmd {
	configDir := pluginConfigDir()
	if len(parts) >= 3 && parts[1] == "add" {
		source := strings.Join(parts[2:], " ")
		m.addBlock("notice", "Plugins", "Adding the marketplace "+source+"…")
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			record, market, err := addMarketplace(ctx, configDir, source)
			if err != nil {
				return pluginsMsg{title: "Plugins", text: err.Error()}
			}
			return pluginsMsg{title: "Marketplace added", text: fmt.Sprintf("%s · %d plugin(s). Pick one to install it.", record.Name, len(market.Plugins)), open: func(m *model) { m.marketMenu(record) }}
		}
	}
	if len(parts) == 3 && parts[1] == "install" {
		name, marketName, ok := strings.Cut(parts[2], "@")
		state := loadPlugins(configDir)
		for _, market := range state.Marketplaces {
			if ok && market.Name == marketName {
				listing, err := readMarket(market.Path, market.Name)
				if err != nil {
					m.addBlock("notice", "Plugins", err.Error())
					return nil
				}
				for _, entry := range listing.Plugins {
					if entry.Name == name {
						return m.installCmd(market, entry)
					}
				}
			}
		}
		m.addBlock("notice", "Plugins", "No plugin "+parts[2]+"; /plugins lists the marketplaces and what they hold.")
		return nil
	}
	if len(parts) > 1 {
		m.addBlock("notice", "Plugins", "/plugins opens the list. Typed forms: /plugins add <owner/repo, git URL or folder>, /plugins install <plugin>@<marketplace>.")
		return nil
	}
	m.pluginsMenu()
	return nil
}

// pluginUnused says which parts of a plugin Mr. Code has no use for.
func pluginUnused(dir string) string {
	if _, unused := pluginParts(dir); len(unused) > 0 {
		return "Mr. Code does not use its " + strings.Join(unused, ", ") + "."
	}
	return ""
}

// dropPluginServers takes the servers that came with these plugins out of the
// owner's list and closes the ones connected.
func (m *model) dropPluginServers(plugins ...installedPlugin) {
	for name, profile := range sharedMCP() {
		if profile.Source == "" || !slices.ContainsFunc(plugins, func(p installedPlugin) bool { return inside(p.Path, profile.Source) }) {
			continue
		}
		if err := removeSharedMCP(name); err != nil {
			m.addBlock("notice", "Plugins", name+" stays in your server list: "+err.Error())
		}
		if server, ok := m.mcpClients[name]; ok {
			delete(m.mcpClients, name)
			for qualified := range server.labels {
				delete(m.mcpLabels, qualified)
			}
			m.shareConnected()
			if server.session != nil {
				go server.session.Close()
			}
		}
	}
}

func (m *model) installCmd(market marketplaceRecord, entry marketEntry) tea.Cmd {
	m.addBlock("notice", "Plugins", "Installing "+entry.Name+" from "+market.Name+"…")
	configDir := pluginConfigDir()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		plugin, err := installPlugin(ctx, configDir, market, entry)
		if err != nil {
			return pluginsMsg{title: "Plugin not installed", text: err.Error()}
		}
		used, _ := pluginParts(plugin.Path)
		text := plugin.Name + " is installed."
		if len(used) > 0 {
			text += " It brings " + strings.Join(used, " and ") + "."
		} else {
			text += " It brings nothing Mr. Code uses."
		}
		if unused := pluginUnused(plugin.Path); unused != "" {
			text += " " + unused
		}
		if check, skills := pluginSkillCheck(plugin); skills {
			text += "\n" + check.String()
		}
		return pluginsMsg{title: "Plugin installed", text: text}
	}
}

// knownMarkets are public marketplaces offered from the start. Nothing is
// fetched from one before the owner picks it.
var knownMarkets = []struct{ label, source, detail string }{
	{"Anthropic's official plugins", "anthropics/claude-plugins-official", "plugins from many makers, for coding, data, design and more"},
	{"Anthropic's office plugins", "anthropics/knowledge-work-plugins", "sales, marketing, finance, legal, support and more"},
	{"Anthropic's skills", "anthropics/skills", "documents, design and examples"},
	{"Cloudflare", "cloudflare/skills", "Cloudflare's own"},
	{"Google Gemini", "google-gemini/gemini-skills", "Google's own, for its models"},
	{"Hugging Face", "huggingface/skills", "models and data"},
	{"Microsoft", "microsoft/skills", "Microsoft's own"},
	{"NVIDIA", "NVIDIA/skills", "NVIDIA's own tools and libraries"},
	{"Stripe", "stripe/ai", "Stripe's own, for payments"},
}

// knownMarketsMenu lists those not added yet.
func (m *model) knownMarketsMenu(state pluginState) (items []menuItem) {
	for _, known := range knownMarkets {
		if slices.ContainsFunc(state.Marketplaces, func(mk marketplaceRecord) bool { return strings.EqualFold(mk.Source, known.source) }) {
			continue
		}
		items = append(items, menuItem{label: known.label, detail: known.source + " on GitHub · " + known.detail, pick: func(m *model) tea.Cmd {
			return m.pluginsCommand([]string{"/plugins", "add", known.source})
		}})
	}
	return items
}

func (m *model) pluginsMenu() {
	configDir := pluginConfigDir()
	state := loadPlugins(configDir)
	items := []menuItem{{label: "Add a marketplace…", detail: "GitHub owner/repo, a git URL or a folder", pick: typeCommand("/plugins add ")}}
	for _, mk := range state.Marketplaces {
		market := mk
		items = append(items, menuItem{label: "Marketplace " + market.Name, detail: market.Source + " · browse, install all, update or remove", pick: func(m *model) tea.Cmd { m.marketMenu(market); return nil }})
	}
	if known := m.knownMarketsMenu(state); len(known) > 0 {
		items = append(items, menuItem{label: "Known marketplaces…", detail: fmt.Sprintf("%d from Anthropic, Microsoft, Google, NVIDIA and others, one press each", len(known)), pick: func(m *model) tea.Cmd {
			m.openMenu("Known marketplaces", known)
			return nil
		}})
	}
	groups := pluginGroups(state)
	var installed []menuItem
	for _, p := range state.Installed {
		plugin := p
		group := groups[plugin.Name+"@"+plugin.Marketplace]
		if group == "" {
			group = otherGroup
		}
		used, unused := pluginParts(plugin.Path)
		detail := "installed · " + plugin.Marketplace
		if len(used) > 0 {
			detail += " · " + strings.Join(used, ", ")
		}
		installed = append(installed, menuItem{label: plugin.Name, detail: detail, group: group, state: "installed", pick: func(m *model) tea.Cmd {
			brings := "nothing Mr. Code uses"
			if len(used) > 0 {
				brings = strings.Join(used, " and ")
			}
			if len(unused) > 0 {
				brings += "; not used: " + strings.Join(unused, ", ")
			}
			m.openMenu(plugin.Name, []menuItem{
				{label: "What it brings", detail: brings, pick: func(m *model) tea.Cmd {
					m.addBlock("notice", plugin.Name, "From "+plugin.Marketplace+". It brings "+brings+".\nFolder: "+plugin.Path)
					return nil
				}},
				{label: "Remove it", detail: "its skills and MCP servers leave Mr. Code", pick: func(m *model) tea.Cmd {
					m.confirmMenu("Remove "+plugin.Name+"?", "Remove it", "Keep it", func(m *model) {
						if err := removePlugin(configDir, plugin.Name, plugin.Marketplace); err != nil {
							m.addBlock("notice", "Plugins", err.Error())
						} else {
							m.dropPluginServers(plugin)
							m.addBlock("notice", "Plugin removed", plugin.Name+" is removed.")
						}
					})
					return nil
				}},
			})
			return nil
		}})
	}
	sortGroups(installed)
	m.byGroup("Plugins", items, installed, "installed plugin")
}

// sortGroups orders rows by their heading, then by name; Other comes last.
func sortGroups(items []menuItem) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.group != b.group {
			return b.group == otherGroup || a.group != otherGroup && a.group < b.group
		}
		return a.label < b.label
	})
}

func (m *model) marketMenu(market marketplaceRecord) {
	configDir := pluginConfigDir()
	listing, err := readMarket(market.Path, market.Name)
	if err != nil {
		m.addBlock("notice", "Plugins", market.Name+": "+err.Error())
		return
	}
	installed := map[string]bool{}
	for _, p := range loadPlugins(configDir).Installed {
		if p.Marketplace == market.Name {
			installed[p.Name] = true
		}
	}
	sort.Slice(listing.Plugins, func(i, j int) bool { return listing.Plugins[i].Name < listing.Plugins[j].Name })
	var items []menuItem
	for _, e := range listing.Plugins {
		entry := e
		detail := entry.Description
		if installed[entry.Name] {
			detail = "installed · " + detail
		}
		state := "available"
		if installed[entry.Name] {
			state = "installed"
		}
		items = append(items, menuItem{label: entry.Name, detail: detail, group: entry.group(), state: state, current: installed[entry.Name], pick: func(m *model) tea.Cmd { return m.installCmd(market, entry) }})
	}
	sortGroups(items)
	var missing []marketEntry
	for _, e := range listing.Plugins {
		if !installed[e.Name] {
			missing = append(missing, e)
		}
	}
	if len(missing) > 0 {
		items = append([]menuItem{{label: fmt.Sprintf("Install all %d", len(missing)), detail: "every plugin here not installed yet; Mr. Code stays usable meanwhile", pick: func(m *model) tea.Cmd {
			m.addBlock("notice", "Plugins", fmt.Sprintf("Installing %d plugins from %s, one after another. The status line shows the progress.", len(missing), market.Name))
			return installAllCmd(configDir, installAllMsg{market: market, entries: missing})
		}}}, items...)
	}
	items = append(items,
		menuItem{label: "Update " + market.Name, detail: "fetch the newest listing and its installed plugins", pick: func(m *model) tea.Cmd {
			m.addBlock("notice", "Plugins", "Updating "+market.Name+"…")
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
				defer cancel()
				text, err := updateMarketplace(ctx, configDir, market.Name)
				if err != nil {
					text = err.Error()
				}
				return pluginsMsg{title: "Plugins", text: text}
			}
		}},
		menuItem{label: "Remove " + market.Name, detail: "and every plugin installed from it", pick: func(m *model) tea.Cmd {
			m.confirmMenu("Remove "+market.Name+" and its plugins?", "Remove it", "Keep it", func(m *model) {
				theirs := slices.DeleteFunc(loadPlugins(configDir).Installed, func(p installedPlugin) bool { return p.Marketplace != market.Name })
				if err := removeMarketplace(configDir, market.Name); err != nil {
					m.addBlock("notice", "Plugins", err.Error())
				} else {
					m.dropPluginServers(theirs...)
					m.addBlock("notice", "Marketplace removed", market.Name+" and its plugins are removed.")
				}
			})
			return nil
		}})
	m.openMenu(market.Name, items)
}

// installAllMsg is one step of installing every plugin of a marketplace.
type installAllMsg struct {
	market  marketplaceRecord
	entries []marketEntry
	next    int
	done    int
	failed  []string
	unused  []string
	careful []string
}

func installAllCmd(configDir string, msg installAllMsg) tea.Cmd {
	return func() tea.Msg {
		entry := msg.entries[msg.next]
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		plugin, err := installPlugin(ctx, configDir, msg.market, entry)
		if err != nil {
			reason, _, _ := strings.Cut(err.Error(), "\n")
			msg.failed = append(msg.failed, entry.Name+": "+reason)
		} else {
			msg.done++
			if unused := pluginUnused(plugin.Path); unused != "" {
				msg.unused = append(msg.unused, plugin.Name+": "+unused)
			}
			if check, _ := pluginSkillCheck(plugin); len(check.found) > 0 {
				msg.careful = append(msg.careful, plugin.Name+": "+check.found[0])
			}
		}
		msg.next++
		return msg
	}
}

// installAllStep shows the progress and runs the next install, or reports.
func (m *model) installAllStep(msg installAllMsg) tea.Cmd {
	if msg.next < len(msg.entries) {
		if !m.busy { // the line is the turn's while one runs
			m.status = fmt.Sprintf("Installing plugins · %d of %d · %s", msg.next+1, len(msg.entries), msg.entries[msg.next].Name)
		}
		return installAllCmd(pluginConfigDir(), msg)
	}
	if !m.busy {
		m.status = ""
	}
	text := fmt.Sprintf("%d of %d plugins from %s are installed.", msg.done, len(msg.entries), msg.market.Name)
	if len(msg.failed) > 0 {
		text += fmt.Sprintf(" %d could not be installed:\n%s", len(msg.failed), strings.Join(msg.failed, "\n"))
	}
	if len(msg.unused) > 0 {
		text += "\n" + strings.Join(msg.unused, "\n")
	}
	if len(msg.careful) > 0 {
		text += "\nSkill check · Be careful with:\n- " + strings.Join(msg.careful, "\n- ") + "\nEach skill's own check is in /skills."
	}
	m.addBlock("notice", "Plugins installed", text)
	return nil
}
