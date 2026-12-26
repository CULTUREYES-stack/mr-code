package tools

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// largeProject is how many files make a project one where a search by words
// helps when the exact text is nowhere.
var largeProject = 400

var queryWord = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+|[0-9]+|[^\x00-\x7F]+`)

// Closest names the project's own files that hold most of these words, so new
// work in a large project begins from what is there. It gives up after a few
// seconds: it is a help, never a wait.
func (p *Project) Closest(ctx context.Context, words string) string {
	ctx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	files, err := p.Files(ctx)
	if err != nil || len(files) <= largeProject {
		return ""
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return ""
	}
	defer root.Close()
	return p.closest(ctx, root, files, words)
}

// closest names the files that hold most of a query's words, the rare ones
// counting more, for a large project where the exact text is nowhere. It
// reads the files as they are now and nothing leaves this computer.
func (p *Project) closest(ctx context.Context, root *os.Root, files []string, query string) string {
	var words []string
	for _, word := range queryWord.FindAllString(query, -1) {
		word = strings.ToLower(word)
		for _, end := range []string{"ing", "ed", "es", "s"} {
			if len(word)-len(end) >= 4 && strings.HasSuffix(word, end) {
				word = strings.TrimSuffix(word, end)
				break
			}
		}
		if len(word) > 2 && !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	if len(words) < 2 {
		return ""
	}
	type place struct {
		name        string
		times       []float64
		size, score float64
	}
	var places []place
	in, all := make([]float64, len(words)), 0.0
	for _, name := range files {
		if ctx.Err() != nil {
			return ""
		}
		if isSecret(name) || p.linksToPrivate(name) {
			continue
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes() {
			continue
		}
		data, err := root.ReadFile(name)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			continue
		}
		at := place{name: name, times: make([]float64, len(words)), size: float64(len(data))}
		lower, path, holds := strings.ToLower(string(data)), strings.ToLower(name), false
		for i, word := range words {
			// A word in the file's own name says what the file is about.
			if at.times[i] = float64(strings.Count(lower, word) + 5*strings.Count(path, word)); at.times[i] > 0 {
				in[i]++
				holds = true
			}
		}
		all += at.size
		if holds {
			places = append(places, at)
		}
	}
	// BM25: a rare word counts more, repeating it counts less each time, and
	// a long file needs more of them than a short one.
	rare, middle := make([]float64, len(words)), all/float64(len(files))
	for i := range words {
		rare[i] = math.Log(1 + (float64(len(files))-in[i]+0.5)/(in[i]+0.5))
	}
	for i := range places {
		at := &places[i]
		for w, times := range at.times {
			at.score += rare[w] * times * 2.2 / (times + 1.2*(0.25+0.75*at.size/middle))
		}
	}
	slices.SortStableFunc(places, func(a, b place) int { return cmp.Compare(b.score, a.score) })
	var out strings.Builder
	for _, at := range places[:min(len(places), 8)] {
		data, _ := root.ReadFile(at.name)
		number, best, most := 1, "", 0.0
		for i, line := range strings.Split(string(data), "\n") {
			held, low := 0.0, strings.ToLower(line)
			for w, word := range words {
				if strings.Contains(low, word) {
					held += rare[w]
				}
			}
			if held > most {
				number, best, most = i+1, strings.TrimSpace(line), held
			}
		}
		if len(best) > 160 {
			best = strings.ToValidUTF8(best[:160], "") + " …"
		}
		fmt.Fprintf(&out, "\n%s:%d:%s", at.name, number, best)
	}
	if out.Len() == 0 {
		return ""
	}
	return "\nThe files that hold most of its words, not checked for meaning:" + out.String()
}
