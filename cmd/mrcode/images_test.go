package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

func pngOf(t *testing.T, size int, noise bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for x := 0; x < size; x++ {
		for y := 0; y < size; y++ {
			c := color.RGBA{200, 30, 90, 255}
			if noise {
				c = color.RGBA{uint8(rand.Intn(256)), uint8(rand.Intn(256)), uint8(rand.Intn(256)), 255}
			}
			img.Set(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func imageModel(t *testing.T) *model {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.input.Focus()
	return &m
}

// A pasted or dropped image path, the clipboard's image, and "@image path"
// all attach the image and show its token; the message's images are found
// again from the token.
func TestImagePaste(t *testing.T) {
	m := imageModel(t)
	file := filepath.Join(m.root, "My shot.png")
	if err := os.WriteFile(file, pngOf(t, 8, false), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{file, strings.ReplaceAll(file, " ", `\ `), "'" + file + "'", fileURL(file)} {
		m.input.Reset()
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(form), Paste: true})
		if got := m.input.Value(); got != "[image: My shot.png] " {
			t.Fatalf("%q gave %q", form, got)
		}
	}
	text := m.input.Value() + "what is this?"
	if images := m.imagesIn(text); len(images) != 1 {
		t.Fatalf("images %v", images)
	}
	m.input.Reset()
	old := clipboardImage
	defer func() { clipboardImage = old }()
	clipboardImage = func() []byte { return pngOf(t, 9, false) }
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	if got := m.input.Value(); !strings.HasPrefix(got, "[image: pasted") {
		t.Fatalf("clipboard gave %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("plain words"), Paste: true})
	if !strings.HasSuffix(m.input.Value(), "plain words") {
		t.Fatal("text paste lost")
	}
	if err := os.WriteFile(filepath.Join(m.root, "My shot.png"), pngOf(t, 8, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.attachRefs(`look at @image 'My shot.png' and @"My shot.png".`); strings.Count(got, "[image: My shot.png") != 2 || strings.Contains(got, "@") {
		t.Fatalf("a quoted name with a space: %q", got)
	}
	if err := os.WriteFile(filepath.Join(m.root, "a.png"), pngOf(t, 8, false), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.attachRefs("what is in @a.png, and who is me@a.org?"); got != "what is in [image: a.png], and who is me@a.org?" {
		t.Fatalf("@a.png: %q", got)
	}
	if got := m.attachRefs("look at @image a.png please"); got != "look at [image: a.png] please" {
		t.Fatalf("ref gave %q", got)
	}
}

// A large image is made smaller; a file that is not an image is refused.
func TestImageSizes(t *testing.T) {
	m := imageModel(t)
	defer func(v int) { imageKB = v }(imageKB)
	imageKB = 64
	token, err := m.attachImage(pngOf(t, 600, true), "big")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(m.imagesIn(token)[0])
	if len(data) > 64<<10 || http.DetectContentType(data) != "image/jpeg" {
		t.Fatalf("%d bytes, %s", len(data), http.DetectContentType(data))
	}
	if _, err := m.attachImage([]byte("just words"), "x.png"); err == nil {
		t.Fatal("a text file attached as an image")
	}
}

// A model that cannot read images is named before sending, and the message
// stays in the prompt.
func TestImageModelCheck(t *testing.T) {
	m := imageModel(t)
	m.modelName = "text-only"
	entry := openai.Model{ID: "text-only"}
	entry.Architecture.InputModalities = []string{"text"}
	m.learnImageModels([]openai.Model{entry, {ID: "unknown"}})
	token, err := m.attachImage(pngOf(t, 8, false), "a.png")
	if err != nil {
		t.Fatal(err)
	}
	m.sendMessage(token + " what is this?")
	if m.busy || !strings.Contains(m.input.Value(), token) {
		t.Fatalf("sent to a model without images; input %q", m.input.Value())
	}
	if m.modelName = "unknown"; !m.modelReadsImages() {
		t.Fatal("image model refused")
	}
}

// A large WebP is made smaller like any other image.
func TestLargeWebP(t *testing.T) {
	m := imageModel(t)
	defer func(v int) { imageKB = v }(imageKB)
	imageKB = 1
	pixel, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatal(err)
	}
	// Camera details after the picture make the file large.
	details := append([]byte("EXIF"), binary.LittleEndian.AppendUint32(nil, 4096)...)
	file := append(append(pixel, details...), make([]byte, 4096)...)
	binary.LittleEndian.PutUint32(file[4:], uint32(len(file)-8))
	token, err := m.attachImage(file, "photo.webp")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(m.imagesIn(token)[0])
	if len(data) > 1<<10 || http.DetectContentType(data) != "image/jpeg" {
		t.Fatalf("%d bytes, %s", len(data), http.DetectContentType(data))
	}
}

// A picture with clear parts, made smaller as a JPEG, has them white.
func TestAClearPictureTurnsWhite(t *testing.T) {
	var clear bytes.Buffer
	if err := png.Encode(&clear, image.NewNRGBA(image.Rect(0, 0, 100, 100))); err != nil {
		t.Fatal(err)
	}
	small, err := shrinkImage(clear.Bytes(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := image.Decode(bytes.NewReader(small))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := got.At(50, 50).RGBA(); r < 0xf000 {
		t.Fatalf("the clear part is dark: %x", r)
	}
}
