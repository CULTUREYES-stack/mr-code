package tools

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// StandIns puts a made-up key of the same shape in the place of every real one
// in a copy of the project, so a command tried there can act on no account.
// It returns the files that held each, by its stand-in.
// shortcut: files over 4 MB and packages the copy links to stay as they are.
func (p *Project) StandIns(dir string) (map[string][]string, error) {
	if !HideFoundKeys {
		return nil, nil
	}
	p.secrets.learnEnv(p.Root)
	guarded := p.secrets.guarded(true)
	public := map[string]bool{}
	p.secrets.mu.Lock()
	for name, value := range p.secrets.private {
		public[value] = public[value] || publicWord.MatchString(name)
	}
	p.secrets.mu.Unlock()
	made := map[string][]string{}
	err := filepath.WalkDir(dir, func(full string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, full)
		rel = filepath.ToSlash(rel)
		linked := d.Type()&os.ModeSymlink != 0
		if linked && !p.Private(rel) || !linked && !d.Type().IsRegular() {
			return nil
		}
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
			return nil
		}
		data, err := os.ReadFile(full)
		if err != nil || bytes.Contains(data[:min(len(data), 8000)], []byte{0}) {
			return nil
		}
		text := string(data)
		keys := shapedKeys(text)
		for _, value := range guarded {
			if !everydayValue.MatchString(value) && strings.Contains(text, value) {
				keys = append(keys, value)
			}
		}
		slices.SortFunc(keys, func(a, b string) int { return len(b) - len(a) })
		for _, key := range slices.Compact(keys) {
			if public[key] || !strings.Contains(text, key) {
				continue
			}
			other := standIn(key)
			text = strings.ReplaceAll(text, key, other)
			if !slices.Contains(made[other], rel) {
				made[other] = append(made[other], rel)
			}
		}
		if text == string(data) {
			return nil
		}
		if linked {
			// The link leads to the owner's own file.
			if err := os.Remove(full); err != nil {
				return err
			}
		}
		return os.WriteFile(full, []byte(text), info.Mode().Perm()|0o600)
	})
	return made, err
}

// standIn is a made-up key of the same length and shape: what names its kind
// (sk_live_, a PEM header) stays, and the rest comes from its hash.
func standIn(key string) string {
	out := []byte(key)
	from, to := strings.LastIndexAny(key[:min(len(key), 12)], "_-.:")+1, len(key)
	if strings.HasPrefix(key, "-----BEGIN") {
		from, to = strings.Index(key, "\n")+1, strings.LastIndex(key, "-----END")
	}
	sum := sha256.Sum256([]byte("stand-in " + key))
	for i := from; i < to; i++ {
		if n := i - from; n > 0 && n%len(sum) == 0 {
			sum = sha256.Sum256(sum[:])
		}
		random := sum[(i-from)%len(sum)]
		switch c := out[i]; {
		case c >= '0' && c <= '9':
			out[i] = '0' + random%10
		case c >= 'a' && c <= 'z':
			out[i] = 'a' + random%26
		case c >= 'A' && c <= 'Z':
			out[i] = 'A' + random%26
		}
	}
	return string(out)
}
