package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// worktreeInfo describes one git worktree.
type worktreeInfo struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Writer string `json:"writer,omitempty"`
}

// worktreeManager creates, lists, and removes git worktrees so parallel
// writers never collide. Each writer gets its own worktree on its own branch.
type worktreeManager struct {
	root   string
	wtDir  string // parent directory for worktrees (defaults to <root>/.mrcode/worktrees)
}

func newWorktreeManager(root string) *worktreeManager {
	return &worktreeManager{
		root:  root,
		wtDir: filepath.Join(root, ".mrcode", "worktrees"),
	}
}

// worktrees lists all git worktrees for the project.
func (m *worktreeManager) worktrees(ctx context.Context) ([]worktreeInfo, error) {
	cmd := exec.CommandContext(ctx, "git", "worktree", "list", "--porcelain")
	cmd.Dir = m.root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	return parseWorktreeList(string(out)), nil
}

// parseWorktreeList parses `git worktree list --porcelain` output.
func parseWorktreeList(output string) []worktreeInfo {
	var result []worktreeInfo
	var current worktreeInfo
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if current.Path != "" {
				result = append(result, current)
				current = worktreeInfo{}
			}
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			current.Path = strings.TrimPrefix(line, "worktree ")
		} else if strings.HasPrefix(line, "HEAD ") {
			// HEAD line contains the commit or "detached"
		} else if strings.HasPrefix(line, "branch ") {
			current.Branch = strings.TrimPrefix(line, "branch ")
		}
	}
	if current.Path != "" {
		result = append(result, current)
	}
	return result
}

// create makes a new worktree on a new branch for the named writer.
func (m *worktreeManager) create(ctx context.Context, writer, branch string) (string, error) {
	if err := os.MkdirAll(m.wtDir, 0700); err != nil {
		return "", fmt.Errorf("create worktree dir: %w", err)
	}
	wtPath := filepath.Join(m.wtDir, writer)
	cmd := exec.CommandContext(ctx, "git", "worktree", "add", "-b", branch, wtPath)
	cmd.Dir = m.root
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("create worktree: %w\n%s", err, string(out))
	}
	return wtPath, nil
}

// remove deletes a worktree and its branch.
func (m *worktreeManager) remove(ctx context.Context, wtPath string) error {
	cmd := exec.CommandContext(ctx, "git", "worktree", "remove", "--force", wtPath)
	cmd.Dir = m.root
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("remove worktree: %w\n%s", err, string(out))
	}
	return nil
}

// branchForWriter returns the branch name for a writer.
func branchForWriter(writer string) string {
	return "mrcode-writer-" + strings.ReplaceAll(writer, "/", "-")
}

// worktreeTools returns agent tools for worktree management.
func (m *worktreeManager) worktreeTools() []agent.Tool {
	return []agent.Tool{
		tool("worktree_list", "List all git worktrees for the project, showing path, branch, and writer.", map[string]any{}, m.toolWorktreeList),
		tool("worktree_create", "Create a new worktree on a new branch for a named writer. Writers never collide because each gets its own worktree.", map[string]any{
			"writer": strSchema(),
			"branch": strSchema(),
		}, m.toolWorktreeCreate),
		tool("worktree_remove", "Remove a worktree by its path.", map[string]any{
			"path": strSchema(),
		}, m.toolWorktreeRemove),
	}
}

func (m *worktreeManager) toolWorktreeList(ctx context.Context, _ json.RawMessage) (agent.ToolResult, error) {
	list, err := m.worktrees(ctx)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var lines []string
	for _, wt := range list {
		line := "- " + wt.Path
		if wt.Branch != "" {
			line += " (" + wt.Branch + ")"
		}
		if wt.Writer != "" {
			line += " · writer: " + wt.Writer
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return agent.ToolResult{Content: "No worktrees."}, nil
	}
	return agent.ToolResult{Content: strings.Join(lines, "\n")}, nil
}

func (m *worktreeManager) toolWorktreeCreate(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Writer string `json:"writer"`
		Branch string `json:"branch"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Writer == "" {
		return agent.ToolResult{}, errors.New("writer is required")
	}
	branch := a.Branch
	if branch == "" {
		branch = branchForWriter(a.Writer)
	}
	path, err := m.create(ctx, a.Writer, branch)
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: "Created worktree at " + path + " on branch " + branch}, nil
}

func (m *worktreeManager) toolWorktreeRemove(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Path == "" {
		return agent.ToolResult{}, errors.New("path is required")
	}
	if err := m.remove(ctx, a.Path); err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: "Removed worktree " + a.Path}, nil
}
