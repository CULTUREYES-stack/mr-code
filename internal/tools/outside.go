package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// SavedOutputs starts the path the model reads a saved tool output by.
const SavedOutputs = ".mrcode/artifacts/"

const (
	// ReadFolderAction is the step that asks to look in a folder outside the
	// open project.
	ReadFolderAction = "Read another folder"
	// OutsideLine starts the approval line naming the folder outside the open
	// project that a step changes. Undo does not cover it.
	OutsideLine = "Outside the open project: "
)

var errOwnerDeclined = errors.New("the owner said no to that folder; go on without it, or say why it is needed")

// otherFolder finds the folder a path outside the open project belongs to, as
// a project of its own, so every rule of the open project (protected and
// private files, links, sizes) holds there too. It returns nil for a path
// inside the open project.
func (p *Project) otherFolder(name string) (*Project, string, error) {
	path := strings.TrimSpace(name)
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", err
		}
		path = filepath.Join(home, path[1:])
	}
	if !filepath.IsAbs(path) {
		if clean := filepath.Clean(path); clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, "", nil
		}
		path = filepath.Join(p.Root, path)
	}
	path = realPath(filepath.Clean(path))
	if within(p.Root, path) {
		return nil, "", nil
	}
	if secretPlace(path) {
		return nil, "", errors.New("blocked: that place holds keys and logins")
	}
	folder := path
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		folder = filepath.Dir(folder)
	}
	for {
		info, err := os.Stat(folder)
		if err == nil && info.IsDir() {
			break
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) || filepath.Dir(folder) == folder {
			return nil, "", fmt.Errorf("%s was not found", path)
		}
		folder = filepath.Dir(folder)
	}
	// A file deep in a project asks for that project once, not folder by folder.
	for up := folder; !LaunchFolder(up); up = filepath.Dir(up) {
		if isDir(filepath.Join(up, ".git")) {
			folder = up
			break
		}
	}
	other, err := NewProject(folder, nil)
	if err != nil {
		return nil, "", err
	}
	other.Launch, other.elsewhere = LaunchFolder(other.Root), true
	rel, err := filepath.Rel(other.Root, path)
	return other, rel, err
}

// Outside reports a path that leads out of the open project.
func (p *Project) Outside(name string) bool {
	other, _, err := p.otherFolder(name)
	return other != nil && err == nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// realPath resolves links in the part of a path that exists.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if parent := filepath.Dir(path); parent != path {
		return filepath.Join(realPath(parent), filepath.Base(path))
	}
	return path
}

// secretPlace reports a path in a folder that holds keys and logins.
func secretPlace(path string) bool {
	if savedKeys(path) {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	for _, place := range secretPaths(home) {
		if within(strings.ToLower(place), strings.ToLower(path)) {
			return true
		}
	}
	return false
}

// secretsUnder reports, for names under root, those in a place that holds keys
// and logins.
func secretsUnder(root string) func(name string) bool {
	low := strings.ToLower(root)
	var places []string
	if home, err := os.UserHomeDir(); err == nil {
		for _, place := range secretPaths(home) {
			if place = strings.ToLower(place); within(low, place) {
				places = append(places, place)
			}
		}
	}
	state := strings.ToLower(resolvedPath(mrcodeState()))
	ours := state != "" && (within(low, state) || within(state, low))
	return func(name string) bool {
		full := filepath.Join(low, strings.ToLower(filepath.FromSlash(name)))
		return ours && savedKeys(full) || slices.ContainsFunc(places, func(place string) bool { return within(place, full) })
	}
}

// readOther asks the owner before a read leaves the open project. It returns
// nil when the path is inside it.
func (p *Project) readOther(ctx context.Context, name string) (*Project, string, error) {
	other, rel, err := p.otherFolder(name)
	if other == nil || err != nil {
		return nil, "", err
	}
	if chatsOf(filepath.Join(other.Root, rel)) != "" {
		// The owner just opened these chats with their own card.
		return other, rel, nil
	}
	if p.Added(other.Root) {
		// The owner added this folder with /add-dir: reading it asks nothing.
		return other, rel, nil
	}
	if p.ApproveCommand == nil {
		return nil, "", errors.New("reading another folder needs the owner's approval")
	}
	ok, err := p.ApproveCommand(ctx, ReadFolderAction, "Folder: "+other.Root)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", errOwnerDeclined
	}
	return other, rel, nil
}

// readThere runs a read in the folder outside the open project that args.path
// names, or reports that the path is inside the project.
func (p *Project) readThere(ctx context.Context, name string, raw json.RawMessage, run func(*Project, json.RawMessage) (agent.ToolResult, error)) (agent.ToolResult, bool, error) {
	other, rel, err := p.readOther(ctx, name)
	if err != nil {
		return agent.ToolResult{Content: err.Error(), IsError: true}, true, nil
	}
	if other == nil {
		return agent.ToolResult{}, false, nil
	}
	other.KeepPicture = p.KeepPicture
	result, err := run(other, withPath(raw, rel))
	if err == nil && !result.IsError {
		result.Content = "In " + other.Root + " (outside the open project; give full paths to read more there):\n" + result.Content
	}
	return result, true, err
}

func withPath(raw json.RawMessage, path string) json.RawMessage {
	args := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &args)
	for key := range args {
		if strings.EqualFold(key, "path") {
			delete(args, key)
		}
	}
	args["path"], _ = json.Marshal(path)
	out, _ := json.Marshal(args)
	return out
}

// editThere changes a file outside the open project. The card names the whole
// path and the folder, and says that undo does not cover it.
func (p *Project) editThere(ctx context.Context, other *Project, rel string, raw json.RawMessage) (agent.ToolResult, error) {
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("writes disabled: no owner approval handler configured")
	}
	if other.Launch {
		return agent.ToolResult{Content: "Files directly in the home folder, or above it, are not changed. Choose a folder inside it.", IsError: true}, nil
	}
	full := filepath.Join(other.Root, rel)
	other.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
		_, rest, _ := strings.Cut(detail, "\n")
		return p.ApproveCommand(ctx, action, "Path: "+full+"\n"+OutsideLine+other.Root+"\n"+rest)
	}
	result, err := other.edit(ctx, withPath(raw, rel))
	if err == nil && !result.IsError {
		result.Content += " in " + other.Root + ", outside the open project. /undo does not cover it."
	}
	return result, err
}

// commandFolders checks the folders outside the project that a command says
// it changes.
func (p *Project) commandFolders(names []string) ([]string, error) {
	var folders []string
	for _, name := range names {
		other, rel, err := p.otherFolder(name)
		if err != nil {
			return nil, err
		}
		if other == nil {
			continue
		}
		folder := filepath.Join(other.Root, rel)
		if info, err := os.Stat(folder); err == nil && !info.IsDir() {
			folder = filepath.Dir(folder)
		}
		if !writableFolder(folder) {
			return nil, fmt.Errorf("%s is the home folder or above it; name the folder inside it that the command changes", folder)
		}
		folders = append(folders, folder)
	}
	if len(folders) > 0 && p.SandboxImage != "" {
		return nil, errors.New("commands run in a container that holds only the project, so they cannot change another folder")
	}
	return folders, nil
}

// SetAdded keeps the folders added with /add-dir: they are read without
// asking. A change in one still asks.
func (p *Project) SetAdded(folders []string) {
	list := make([]string, 0, len(folders))
	for _, folder := range folders {
		list = append(list, realPath(filepath.Clean(folder)))
	}
	p.added.Store(&list)
}

// Added reports whether path is in a folder the owner added.
func (p *Project) Added(path string) bool {
	list := p.added.Load()
	if list == nil {
		return false
	}
	path = realPath(filepath.Clean(path))
	for _, folder := range *list {
		if within(folder, path) {
			return true
		}
	}
	return false
}
