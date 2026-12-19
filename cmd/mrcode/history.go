package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// otherChatsAction asks before the owner's other projects' chats are read:
// each project keeps its own unless the owner says yes.
const otherChatsAction = "Search your other projects' chats"

func conversationSearchTool(messages func() []provider.Message, stateDir string, currentPath func() string, ask func(context.Context, string, string) (bool, error)) agent.Tool {
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "search_conversation", Description: "Search earlier messages in this conversation and other saved conversations for this open project.\n- Use when a request refers to earlier discussion or asks what was agreed.\n- Results name their source session; this does not merge or change conversations.\n- Set everywhere to true to search the owner's Mr.\n- Code conversations in their other projects too, when the work was moved here from another folder or the owner points to a talk you cannot find here.\n- Read-only.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]string{"type": "string", "description": "Words or phrase to find in earlier conversation messages"}, "everywhere": map[string]string{"type": "boolean", "description": "Also search the conversations of the owner's other projects"}}, "required": []string{"query"}}}, Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct {
			Query      string `json:"query"`
			Everywhere bool   `json:"everywhere"`
		}
		if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Query) == "" {
			return agent.ToolResult{}, fmt.Errorf("enter words to search for in this conversation")
		}
		result := searchConversation(ctx, messages(), args.Query)
		saved := searchSavedSessions(ctx, stateDir, currentPath(), args.Query)
		if imported := searchSavedSessions(ctx, importedDir(stateDir), "", args.Query); !strings.HasPrefix(imported, "No earlier messages matched") && strings.TrimSpace(imported) != "" {
			if strings.HasPrefix(saved, "No earlier messages matched") {
				saved = ""
			}
			saved += "\nChats imported from other agents (read one whole with read_imported_chat):\n" + imported
		}
		if strings.HasPrefix(result, "No earlier messages matched") {
			result = saved
		} else if !strings.HasPrefix(saved, "No earlier messages matched") {
			result += "\nOther saved project conversations:\n" + saved
		}
		const none = "No earlier messages matched"
		if args.Everywhere {
			if ask == nil {
				return agent.ToolResult{Content: result + "\nThe other projects' chats were not searched: that needs the owner's yes, and there is no one to ask here."}, nil
			}
			ok, err := ask(ctx, otherChatsAction, fmt.Sprintf("Words: %q · what is found there goes to the model you use", args.Query))
			if err != nil {
				return agent.ToolResult{}, err
			}
			if !ok {
				return agent.ToolResult{Content: result + "\nThe owner kept the other projects' chats closed."}, nil
			}
			for _, p := range everyProject() {
				if p.box == stateDir || ctx.Err() != nil {
					continue
				}
				if there := searchSavedSessions(ctx, p.box, "", args.Query); !strings.HasPrefix(there, none) && strings.TrimSpace(there) != "" {
					if strings.HasPrefix(result, none) {
						result = ""
					}
					result += "\nIn the project " + p.folder + ":\n" + there
				}
			}
		} else if strings.HasPrefix(result, none) {
			result += " Set everywhere to true to look in the owner's other projects."
		}
		return agent.ToolResult{Content: result}, nil
	}}
}

// askOwner asks the owner through the project's approval card.
func (m *model) askOwner(ctx context.Context, action, detail string) (bool, error) {
	if m.project == nil || m.project.ApproveCommand == nil {
		return false, nil
	}
	return m.project.ApproveCommand(ctx, action, detail)
}

func searchConversation(ctx context.Context, messages []provider.Message, query string) string {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return "Enter words from the earlier conversation to search."
	}
	var matches []string
	for i := len(messages) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			break
		}
		message := messages[i]
		if message.Role != "user" && message.Role != "assistant" || message.Note || message.Rejected {
			continue
		}
		body := strings.ToLower(message.Content)
		matched := true
		for _, term := range terms {
			if !strings.Contains(body, term) {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		text := strings.Join(strings.Fields(message.Content), " ")
		if len(text) > 900 {
			at := strings.Index(strings.ToLower(text), terms[0])
			start := max(0, at-300)
			text = text[start:min(len(text), start+900)] + " …"
		}
		matches = append(matches, fmt.Sprintf("Message %d (%s): %s", i+1, message.Role, text))
		if len(matches) == 8 {
			break
		}
	}
	if len(matches) == 0 {
		return "No earlier messages matched all those words. Try a shorter or different phrase."
	}
	var out strings.Builder
	for i := len(matches) - 1; i >= 0; i-- {
		fmt.Fprintln(&out, matches[i])
	}
	return out.String()
}

func searchSavedSessions(ctx context.Context, dir, currentPath, query string) string {
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "No earlier messages matched those words in this project's saved conversations."
	}
	if err != nil {
		return "Saved conversations could not be opened."
	}
	var sessions []os.FileInfo
	for _, entry := range files {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "session-") || filepath.Ext(entry.Name()) != ".json" || filepath.Join(dir, entry.Name()) == currentPath {
			continue
		}
		if info, err := entry.Info(); err == nil {
			sessions = append(sessions, info)
		}
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ModTime().After(sessions[j].ModTime()) })
	terms := strings.Fields(strings.ToLower(query))
	var out strings.Builder
	count := 0
	for _, info := range sessions {
		file, err := os.Open(filepath.Join(dir, info.Name()))
		if err != nil {
			continue
		}
		decoder := json.NewDecoder(file)
		_, err = decoder.Token()
		index := 0
		for err == nil && decoder.More() && count < 4 {
			if err := ctx.Err(); err != nil {
				file.Close()
				return out.String()
			}
			var message provider.Message
			if err = decoder.Decode(&message); err != nil {
				break
			}
			index++
			if message.Role != "user" && message.Role != "assistant" || message.Note || message.Rejected {
				continue
			}
			body := strings.ToLower(message.Content)
			matched := true
			for _, term := range terms {
				if !strings.Contains(body, term) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
			text := strings.Join(strings.Fields(message.Content), " ")
			if len(text) > 900 {
				at := strings.Index(strings.ToLower(text), terms[0])
				start := max(0, at-300)
				text = text[start:min(len(text), start+900)] + " …"
			}
			fmt.Fprintf(&out, "Saved session %s · message %d (%s): %s\n", strings.TrimSuffix(info.Name(), ".json"), index, message.Role, text)
			count++
		}
		file.Close()
		if count >= tools.Limits.SearchMatches {
			break
		}
		if err != nil && !errors.Is(err, io.EOF) {
			continue
		}
	}
	if count == 0 {
		return "No earlier messages matched those words in this project's saved conversations. Try a shorter or different phrase."
	}
	return out.String()
}
