package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A screenshot a command saved is seen as a picture, in the project or
// outside it, alone or among other files.
func TestAPictureFileIsSeen(t *testing.T) {
	p, asked := lookProject(t)
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	outside := filepath.Join(t.TempDir(), "shot.png")
	for _, file := range []string{filepath.Join(p.Root, "shot.png"), outside} {
		if err := os.WriteFile(file, png, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(p.Root, "a.txt"), []byte("words"), 0o600)
	for _, path := range []string{"shot.png", outside} {
		raw, _ := json.Marshal(pathArgs{Path: path})
		if result, err := p.read(t.Context(), raw); err != nil || result.IsError || len(result.Images) != 1 || !strings.Contains(result.Content, "Picture: ") {
			t.Fatalf("%s: %v %+v", path, err, result)
		}
	}
	if len(*asked) != 1 {
		t.Fatalf("a picture outside the project asks once: %q", *asked)
	}
	result, err := p.batchReadTool().Call(t.Context(), json.RawMessage(`{"paths":["a.txt","shot.png"]}`))
	if err != nil || len(result.Images) != 1 || !strings.Contains(result.Content, "words") {
		t.Fatalf("%v %+v", err, result)
	}
	if _, err := p.ReadMention(t.Context(), "shot.png", 0, 0); err == nil {
		t.Fatal("a mention holds text only; pictures are attached their own way")
	}
}
