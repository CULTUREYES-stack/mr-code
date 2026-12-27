package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"os"
	"path/filepath"
	"time"
)

type logEntry struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Details string `json:"details"`
	Error   string `json:"error,omitempty"`
}

var logPath string

func openLog(dir string) error {
	logPath = filepath.Join(dir, "mrcode.log")
	if info, err := os.Stat(logPath); err == nil && info.Size() > int64(logMB)<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	return os.MkdirAll(dir, 0700)
}

// logHide keeps keys out of the log; the open project sets it at the start.
var logHide = func(text string) string { return text }

func logEvent(kind, details string, err error) {
	if logPath == "" {
		return
	}
	entry := logEntry{
		Time:    time.Now().UTC().Format(time.RFC3339),
		Kind:    kind,
		Details: details,
	}
	if err != nil {
		entry.Error = err.Error()
	}
	entry.Details, entry.Error = logHide(entry.Details), logHide(entry.Error)
	data, _ := json.Marshal(entry)
	data = append(data, '\n')
	f, openErr := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if openErr != nil {
		return
	}
	defer f.Close()
	f.Write(data)
}

// failedRead is the reason a read or a search failed, for the log. What a
// command printed stays out of it.
func failedRead(name string, r agent.ToolResult) error {
	if !readTools[name] || name == "shell_output" {
		return nil
	}
	return errors.New(cutWords(firstLineOf(r.Content)))
}

// logReply records how a model's reply ended, so a long or empty one can be
// explained afterwards. It holds sizes and counts, never the words.
func logReply(r agent.ReplyEnd) {
	logEvent("reply", fmt.Sprintf("model=%s served_by=%s finish=%s first=%s took=%s tokens_in=%d cached=%d tokens_out=%d thinking_bytes=%d text_bytes=%d calls=%d",
		r.Model, r.ServedBy, r.Finish, r.First.Round(time.Second/10), r.Took.Round(time.Second/10), r.Usage.PromptTokens, r.Usage.CachedTokens, r.Usage.CompletionTokens, r.Thinking, r.Text, r.Calls), r.Err)
}
