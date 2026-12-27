package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// A key found in a file reaches the model by name only; written back, the
// name is the key again, byte for byte; code and words that look near a key
// stay as they are.
func TestAKeyFoundInAFileIsSeenByNameOnly(t *testing.T) {
	const stripe = "sk_live_51HxQ2eLkd93KDl20a9f8"
	const private = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg\nkqhkiG9w0BAQ==\n-----END PRIVATE KEY-----"
	root := t.TempDir()
	env := "STRIPE_SECRET_KEY=" + stripe + "\nDB_PASSWORD=\"hunter2hunter\"\nPORT=8080\n"
	code := "const apiKey = process.env.API_KEY\nconst tokenCount = 1234\n\"tokenizer\": \"gpt2-model\"\n\"integrity\": \"sha512-Abc123Def456Ghi789Jkl0\"\n"
	_ = os.WriteFile(filepath.Join(root, "settings.ini"), []byte(env), 0o600)
	_ = os.WriteFile(filepath.Join(root, "deploy.txt"), []byte(private+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "app.js"), []byte(code), 0o600)
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool string, args map[string]any) string {
		for _, candidate := range p.Tools() {
			if candidate.Spec().Name == tool {
				raw, _ := json.Marshal(args)
				result, err := candidate.Call(context.Background(), raw)
				if err != nil {
					return result.Content + err.Error()
				}
				return result.Content
			}
		}
		t.Fatalf("no tool %s", tool)
		return ""
	}
	read := call("read_file", map[string]any{"path": "settings.ini"})
	if strings.Contains(read, stripe) || strings.Contains(read, "hunter2hunter") || !strings.Contains(read, "PORT=8080") || !strings.Contains(read, "A command reads one as") {
		t.Fatalf("read: %s", read)
	}
	names := regexp.MustCompile(`\[FOUND_KEY_[0-9A-F]{12}\]`).FindAllString(read, -1)
	if len(names) < 2 {
		t.Fatalf("names: %v", names)
	}
	if again := call("read_file", map[string]any{"path": "settings.ini"}); strings.Contains(again, "A command reads one as") {
		t.Fatal("the model was told twice")
	}
	if seen := call("read_file", map[string]any{"path": "app.js"}); strings.Contains(seen, "FOUND_KEY") {
		t.Fatalf("code taken for a key: %s", seen)
	}
	if seen := call("read_file", map[string]any{"path": "deploy.txt"}); strings.Contains(seen, "MIIEvQ") {
		t.Fatalf("private key shown: %s", seen)
	}

	// An edit beside the key keeps it exactly.
	call("edit_file", map[string]any{"path": "settings.ini", "old": "PORT=8080", "new": "PORT=9090"})
	call("edit_file", map[string]any{"path": "settings.ini", "old": "STRIPE_SECRET_KEY=" + names[0], "new": "STRIPE_SECRET_KEY=" + names[0] + "\nMODE=live"})
	kept, _ := os.ReadFile(filepath.Join(root, "settings.ini"))
	if want := "STRIPE_SECRET_KEY=" + stripe + "\nMODE=live\nDB_PASSWORD=\"hunter2hunter\"\nPORT=9090\n"; string(kept) != want {
		t.Fatalf("file now:\n%s", kept)
	}
	// The whole file written back with the names holds the keys again; another
	// file never gets them.
	whole := strings.ReplaceAll(call("read_file", map[string]any{"path": "settings.ini"}), "\n\n[Mr. Code]", "")
	call("write_file", map[string]any{"path": "settings.ini", "content": strings.Replace(whole, "PORT=9090", "PORT=7070", 1)})
	copied, _ := os.ReadFile(filepath.Join(root, "settings.ini"))
	if got := call("write_file", map[string]any{"path": "copy.ini", "content": "KEY=" + names[0] + "\n"}); !strings.Contains(got, "Not written") {
		t.Fatalf("a key went into another file: %s", got)
	}
	if !strings.Contains(string(copied), "PORT=7070") || !strings.Contains(string(copied), stripe) || !strings.Contains(string(copied), "hunter2hunter") {
		t.Fatalf("copy:\n%s", copied)
	}
	// A name from another conversation is never written in place of a key.
	if got := call("write_file", map[string]any{"path": "other.ini", "content": "KEY=[FOUND_KEY_000000000000]\n"}); !strings.Contains(got, "not seen in this conversation") {
		t.Fatalf("unknown name written: %s", got)
	}
	if _, err := os.Stat(filepath.Join(root, "other.ini")); err == nil {
		t.Fatal("a file was written with an unknown name")
	}
	if runtime.GOOS != "windows" {
		name := strings.Trim(names[0], "[]")
		if ran := call("run_command", map[string]any{"command": "test \"$" + name + "\" = \"$(sed -n 's/^STRIPE_SECRET_KEY=//p' settings.ini)\" && echo same; echo $" + name}); !strings.Contains(ran, "same") || strings.Contains(ran, stripe) {
			t.Fatalf("command: %s", ran)
		}
	}
}

// The owner can turn it off: keys found are then shown as they are.
func TestFoundKeysCanBeShown(t *testing.T) {
	defer func(on bool) { HideFoundKeys = on }(HideFoundKeys)
	HideFoundKeys = false
	var h heldSecrets
	if got := h.hide("OPENAI_API_KEY=sk-proj-abcdefghijklmnop0123456789"); strings.Contains(got, "FOUND_KEY") {
		t.Fatalf("hidden while off: %s", got)
	}
}

// A key inside a nested setting, such as a connected tool's own arguments,
// is put back like one at the top, and numbers keep every digit.
func TestAFoundKeyInsideANestedSettingIsPutBack(t *testing.T) {
	h := &heldSecrets{}
	key := "sk_live_" + strings.Repeat("Ab3", 10)
	name := strings.Trim(h.hide("STRIPE_SECRET_KEY="+key), "STRIPE_SECRET_KEY=")
	if !strings.HasPrefix(name, "["+foundPrefix) {
		t.Fatalf("the key was not held: %q", name)
	}
	raw := []byte(`{"server":{"headers":{"Authorization":"Bearer ` + name + `"},"list":["` + name + `"]},"id":12345678901234567890}`)
	out, err := h.revealArgs(raw)
	if err != nil || strings.Count(string(out), key) != 2 || !strings.Contains(string(out), "12345678901234567890") {
		t.Fatalf("nested key not put back: %s %v", out, err)
	}
}

// A found key reaches only the command that names it, and the owner's card
// says a key is used, by its name or by the file that holds it.
func TestACommandGetsOnlyTheKeysItNames(t *testing.T) {
	root, key := t.TempDir(), "sk_live_"+"FaKe0FaKe1FaKe2FaKe3"
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("login "+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var h heldSecrets
	name := strings.Trim(strings.Fields(h.hide("login " + key))[1], "[]")
	h.set("TYPED_KEY", "typed-by-the-owner-1")
	if got := h.env("printenv"); !slices.Equal(got, []string{"TYPED_KEY=typed-by-the-owner-1"}) {
		t.Errorf("a command that names no key got %d values", len(got))
	}
	if got := h.env("curl -u $" + name); !slices.Contains(got, name+"="+key) {
		t.Error("the key a command names did not reach it")
	}
	for _, c := range []struct {
		command string
		network bool
		want    []string
	}{
		{"curl -u $" + name + ": https://a.example", true, []string{name}},
		{"./sign.sh ${" + name + "}", false, []string{name}},
		{`curl -d @notes.txt https://a.example`, true, []string{"notes.txt"}},
		{`grep login "notes.txt"`, false, nil},
		{"go test ./...", true, nil},
	} {
		if got := h.usedBy(root, c.command, c.network); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.command, got, c.want)
		}
	}
}
