package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

const namePrompt = "Name this conversation the way a person names a folder for it." +
	"\n- 3 to 7 words, in the language the owner writes in, saying what this conversation's work is (its goal, or the plan it carries out)." +
	"\n- The project is already known, so do not repeat its name." +
	"\n- It must tell this conversation apart from the project's other conversations listed below." +
	"\n- Do not quote the owner's first sentence." +
	"\n- Answer with the name only."

// maybeName names the conversation from its meaning after the owner's first
// message, and again after the third, when the subject is clearer. A name the
// owner chose, or one given when a plan was approved, stays.
func (m *model) maybeName() {
	owner := 0
	for _, msg := range m.messages {
		if msg.Role == "user" && !msg.Note && !msg.Summary && strings.TrimSpace(msg.Content) != "" {
			owner++
		}
	}
	if owner == 1 || owner == 3 {
		m.nameChat("", "")
	}
}

// nameFromPlan names the conversation when the owner approves a plan: the
// plan says best what the work is. A name the owner chose stays.
func (m *model) nameFromPlan(blueprint []byte) {
	m.nameChat(string(blueprint), "plan")
}

// nameChat asks the session's own model for the name, with the conversation,
// the plan when one was just approved, and the names of the project's other
// conversations, so each name says what sets its conversation apart. mark is
// written under the name: "plan" keeps it until the next plan. Without a model
// the plan's title is the name.
func (m *model) nameChat(plan, mark string) {
	if m.sessionPath == "" {
		return
	}
	path := strings.TrimSuffix(m.sessionPath, ".json") + ".name"
	if _, byOwner := readName(path); byOwner || mark == "" && nameKept(path) {
		return
	}
	save := func(name string) {
		if name == "" {
			return
		}
		if _, byOwner := readName(path); byOwner || mark == "" && nameKept(path) {
			return
		}
		if mark != "" {
			name += "\n" + mark
		}
		_ = writeState(path, []byte(name), false)
	}
	title := ""
	for _, line := range strings.Split(plan, "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
			title = cleanName(t)
			break
		}
	}
	m.spend.onChat(m.sessionPath)
	if over, _ := m.spend.reached(); over != "" || m.client == nil || m.modelName == "" {
		save(title)
		return
	}
	var b strings.Builder
	if others := m.otherChatNames(path); len(others) > 0 {
		b.WriteString("The project's other conversations:\n- " + strings.Join(others, "\n- ") + "\n\n")
	}
	if plan != "" {
		if len(plan) > 6000 {
			plan = strings.ToValidUTF8(plan[:6000], "") + "…"
		}
		b.WriteString("The plan the owner just approved in this conversation:\n" + plan + "\n\n")
	}
	b.WriteString("This conversation:\n")
	var talk strings.Builder
	for _, msg := range m.messages {
		if msg.Note || msg.Summary || (msg.Role != "user" && msg.Role != "assistant") || strings.TrimSpace(msg.Content) == "" {
			continue
		}
		if msg.Role == "user" {
			talk.WriteString("[owner] ")
		} else {
			talk.WriteString("[reply] ")
		}
		text := msg.Content
		if len(text) > 1500 {
			text = text[:1500] + "…"
		}
		talk.WriteString(strings.ToValidUTF8(text, "") + "\n")
	}
	conversation := talk.String()
	if len(conversation) > 12000 {
		conversation = strings.ToValidUTF8(conversation[:6000]+"\n…\n"+conversation[len(conversation)-6000:], "")
	}
	b.WriteString(conversation)
	client, model, request, payer := m.provider(), m.modelName, b.String(), m.spend.payer()
	go func() {
		ctx, cancel := context.WithTimeout(openai.WithUsage(context.Background(), payer), time.Minute)
		defer cancel()
		name := askName(ctx, client, model, request)
		if name == "" {
			name = title
		}
		save(name)
	}()
}

func askName(ctx context.Context, client provider.Provider, model, request string) string {
	stream, err := client.Stream(ctx, provider.Request{Model: model, Messages: []provider.Message{{Role: "system", Content: namePrompt}, {Role: "user", Content: request}}})
	if err != nil {
		return ""
	}
	defer stream.Close()
	var reply strings.Builder
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return ""
			}
			break
		}
		reply.WriteString(event.TextDelta)
	}
	return cleanName(reply.String())
}

// otherChatNames lists the names of this project's other conversations.
func (m *model) otherChatNames(own string) []string {
	paths, _ := filepath.Glob(filepath.Join(filepath.Dir(own), "session-*.name"))
	var names []string
	for _, p := range paths {
		if p == own {
			continue
		}
		if name, _ := readName(p); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// cleanName keeps the first line of the model's answer, without quotes or
// markdown, at most 60 characters.
func cleanName(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimPrefix(strings.TrimLeft(line, "*#_ "), "Name:")
	line = strings.Trim(line, "\"'`*#_ .")
	line = strings.Join(strings.Fields(line), " ")
	if utf8.RuneCountInString(line) > 60 {
		line = string([]rune(line)[:60]) + "…"
	}
	return line
}

// nameKept says a name is not the model's guess: the owner chose it, or it is
// the approved plan's.
func nameKept(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, mark, _ := strings.Cut(string(data), "\n")
	mark = strings.TrimSpace(mark)
	return mark == "owner" || mark == "plan"
}

// readName reads a conversation's name; the second line "owner" marks a
// name the owner chose, "plan" one taken from the approved plan.
func readName(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	name, mark, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(name), strings.TrimSpace(mark) == "owner"
}
