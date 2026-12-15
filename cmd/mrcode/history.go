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

func conversationSearchTool(messages func() []provider.Message, stateDir string, currentPath func() string) agent.Tool {
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "search_conversation", Description: "Search earlier messages in this conversation and other saved conversations for this open project. Use when a request refers to earlier discussion or asks what was agreed. Results name their source session; this does not merge or change conversations. Read-only.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]string{"type": "string", "description": "Words or phrase to find in earlier conversation messages"}}, "required": []string{"query"}}}, Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Query) == "" {
			return agent.ToolResult{}, fmt.Errorf("enter words to search for in this conversation")
		}
		result := searchConversation(ctx, messages(), args.Query)
		saved := searchSavedSessions(ctx, stateDir, currentPath(), args.Query)
		if strings.HasPrefix(result, "No earlier messages matched") {
			result = saved
		} else if !strings.HasPrefix(saved, "No earlier messages matched") {
			result += "\nOther saved project conversations:\n" + saved
		}
		return agent.ToolResult{Content: result}, nil
	}}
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
