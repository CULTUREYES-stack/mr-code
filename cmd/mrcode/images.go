package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	_ "golang.org/x/image/webp"
)

// imageKB is the largest image sent; a bigger one is made smaller first.
var imageKB = 2048

var imageToken = regexp.MustCompile(`\[image: ([^\]\n]+)\]`)

func (m *model) imageDir() string { return filepath.Join(m.stateDir, "images") }

// imagesIn lists the attached images a message names that are still there.
func (m *model) imagesIn(text string) []string {
	var paths []string
	for _, match := range imageToken.FindAllStringSubmatch(text, -1) {
		path := filepath.Join(m.imageDir(), filepath.Base(match[1]))
		if _, err := os.Stat(path); err == nil && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// attachImage keeps an image with the chat and returns the token that
// names it in the message.
func (m *model) attachImage(data []byte, name string) (string, error) {
	if m.stateDir == "" {
		return "", errors.New("no project is open")
	}
	media := http.DetectContentType(data)
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}[media]
	if ext == "" {
		return "", errors.New("not a PNG, JPEG, GIF or WebP image")
	}
	if imageKB > 0 && len(data) > imageKB<<10 {
		smaller, err := shrinkImage(data, imageKB<<10)
		if err != nil {
			return "", fmt.Errorf("the image is larger than image_kb (%d KB) and could not be made smaller: %w", imageKB, err)
		}
		data, ext = smaller, ".jpg"
	}
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	base = strings.Map(func(r rune) rune {
		if r == ']' || r == '[' || r < 0x20 {
			return '-'
		}
		return r
	}, base)
	sum := sha256.Sum256(data)
	if base == "" {
		base = "image-" + hex.EncodeToString(sum[:3])
	}
	file := base + ext
	dir := m.imageDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, file)
	if old, err := os.ReadFile(path); err == nil && !bytes.Equal(old, data) {
		file = base + "-" + hex.EncodeToString(sum[:3]) + ext
		path = filepath.Join(dir, file)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return "[image: " + file + "]", nil
}

// keepPicture keeps a picture a step brought back and returns its file. The
// owner can open it, and the model sees it.
func (m *model) keepPicture(data []byte, name string) (string, error) {
	token, err := m.attachImage(data, name)
	if err != nil {
		return "", err
	}
	return m.imagesIn(token)[0], nil
}

// shrinkImage halves an image until its JPEG fits the limit.
func shrinkImage(data []byte, limit int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	// A JPEG has no clear parts: they are white, not black.
	solid := image.NewRGBA(img.Bounds())
	draw.Draw(solid, solid.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(solid, solid.Bounds(), img, img.Bounds().Min, draw.Over)
	img = solid
	for {
		var out bytes.Buffer
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 85}); err != nil {
			return nil, err
		}
		if out.Len() <= limit {
			return out.Bytes(), nil
		}
		b := img.Bounds()
		if b.Dx() < 64 || b.Dy() < 64 {
			return nil, errors.New("it stays too large")
		}
		half := image.NewRGBA(image.Rect(0, 0, b.Dx()/2, b.Dy()/2))
		for y := 0; y < b.Dy()/2; y++ {
			for x := 0; x < b.Dx()/2; x++ {
				var r, g, bl, a uint32
				for _, d := range [4][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
					cr, cg, cb, ca := img.At(b.Min.X+2*x+d[0], b.Min.Y+2*y+d[1]).RGBA()
					r, g, bl, a = r+cr/4, g+cg/4, bl+cb/4, a+ca/4
				}
				half.Set(x, y, color.RGBA64{uint16(r), uint16(g), uint16(bl), uint16(a)})
			}
		}
		img = half
	}
}

// pastedImagePath is the image file a paste or a drop names, if it does.
func pastedImagePath(text string) string {
	p := strings.TrimSpace(text)
	if strings.Contains(p, "\n") || len(p) > 4096 {
		return ""
	}
	p = strings.Trim(p, `'"`)
	if strings.HasPrefix(p, "file://") {
		if u, err := url.Parse(p); err == nil {
			p = u.Path
			if runtime.GOOS == "windows" {
				p = filepath.FromSlash(strings.TrimPrefix(p, "/")) // file:///C:/shot.png
			}
		}
	}
	p = strings.ReplaceAll(p, `\ `, " ")
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, "~/") {
		p = filepath.Join(home, p[2:])
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
	default:
		return ""
	}
	if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return p
}

// clipboardImage reads an image from the system clipboard with the tools
// the system already has; nil when there is none.
var clipboardImage = func() []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		tmp, err := os.CreateTemp("", "mrcode-clip-*.png")
		if err != nil {
			return nil
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		script := fmt.Sprintf("set f to open for access POSIX file %q with write permission\ntry\nwrite (the clipboard as «class PNGf») to f\nend try\nclose access f", tmp.Name())
		if exec.CommandContext(ctx, "osascript", "-e", script).Run() != nil {
			return nil
		}
		data, _ := os.ReadFile(tmp.Name())
		if len(data) == 0 {
			return nil
		}
		return data
	case "windows":
		tmp := filepath.Join(os.TempDir(), fmt.Sprintf("mrcode-clip-%d.png", os.Getpid()))
		defer os.Remove(tmp)
		script := "$i = Get-Clipboard -Format Image; if ($i) { $i.Save('" + strings.ReplaceAll(tmp, "'", "''") + "', [System.Drawing.Imaging.ImageFormat]::Png) }"
		_ = exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", "Add-Type -AssemblyName System.Drawing; "+script).Run()
		data, _ := os.ReadFile(tmp)
		return data
	default:
		for _, tool := range [][]string{{"wl-paste", "--type", "image/png"}, {"xclip", "-selection", "clipboard", "-t", "image/png", "-o"}} {
			if _, err := exec.LookPath(tool[0]); err != nil {
				continue
			}
			if data, err := exec.CommandContext(ctx, tool[0], tool[1:]...).Output(); err == nil && strings.HasPrefix(http.DetectContentType(data), "image/") {
				return data
			}
		}
		return nil
	}
}

// addImage attaches an image into the draft at the cursor.
func (m *model) addImage(data []byte, name string) bool {
	token, err := m.attachImage(data, name)
	if err != nil {
		m.status = "Image not attached: " + err.Error()
		return false
	}
	m.input.InsertString(token + " ")
	m.status = "Attached " + token
	return true
}

// learnImageModels notes which models the catalog says read no images. A
// model it says nothing about is tried once; a refusal notes it too.
func (m *model) learnImageModels(models []openai.Model) {
	if m.textOnly == nil {
		m.textOnly = &sync.Map{}
	}
	for _, entry := range models {
		if inputs := entry.Architecture.InputModalities; len(inputs) > 0 && !slices.Contains(inputs, "image") {
			m.textOnly.Store(entry.ID, true)
		}
	}
}

// modelReadsImages reports whether the chosen model takes images, as far as
// is known.
func (m *model) modelReadsImages() bool {
	if m.textOnly == nil {
		return true
	}
	_, found := m.textOnly.Load(m.modelName)
	return !found
}

// attachRefs turns "@image path" in a message into an attached image.
func (m *model) attachRefs(text string) string {
	return imageRefRe.ReplaceAllStringFunc(text, func(match string) string {
		at := imageRefRe.FindStringSubmatch(match)
		path := at[1] + at[2] + at[3]
		if !filepath.IsAbs(path) {
			path = filepath.Join(m.root, path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return match
		}
		token, err := m.attachImage(data, filepath.Base(path))
		if err != nil {
			return match
		}
		return token
	})
}
