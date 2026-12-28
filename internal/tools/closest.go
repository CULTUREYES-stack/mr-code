package tools

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// largeProject is how many files make a project one where a search by words
// helps when the exact text is nowhere.
var largeProject = 400

var queryWord = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+|[0-9]+|[^\x00-\x7F]+`)

// Closest names the project's own files closest to these words, so new work in
// a large project begins from what is there.
func (p *Project) Closest(ctx context.Context, words string) string {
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

// part is a piece of a file and the direction its words point in, in whole
// numbers with their length beside them.
type part struct {
	line, end int
	at        []int8
	long      float32
}

// fileParts are the pieces of one file in one state.
type fileParts struct {
	stamp fileStamp
	parts []part
}

// partLines is how much of a file one piece holds. Pieces cut at declarations
// found no more in 80 questions, and cost a tree for each file.
const partLines = 30

func (p *Project) partsOf(ctx context.Context, name string, data []byte, stamp fileStamp) []part {
	p.outlines.mu.Lock()
	kept, ok := p.outlines.parts[name]
	p.outlines.mu.Unlock()
	if ok && kept.stamp == stamp {
		return kept.parts
	}
	lines := strings.Split(string(data), "\n")
	var parts []part
	for from := 0; from < len(lines) && ctx.Err() == nil; from += partLines {
		end := min(from+partLines, len(lines))
		if made, ok := openMeaning().part(strings.Join(lines[from:end], "\n")); ok {
			made.line, made.end = from+1, end
			parts = append(parts, made)
		}
	}
	if ctx.Err() == nil {
		p.outlines.mu.Lock()
		defer p.outlines.mu.Unlock()
		if p.outlines.parts == nil {
			p.outlines.parts = map[string]fileParts{}
		}
		p.outlines.parts[name] = fileParts{stamp, parts}
	}
	return parts
}

// Alike is how near two texts are in meaning, 1 for the same.
func Alike(a, b string) float32 {
	of, ok := openMeaning().part(a)
	if !ok {
		return 0
	}
	return of.likeness(openMeaning().of(b))
}

func (m *meaning) part(text string) (part, bool) {
	at := m.of(text)
	most := float32(0)
	for _, x := range at {
		most = max(most, x, -x)
	}
	if most == 0 {
		return part{}, false
	}
	made, long := part{at: make([]int8, len(at))}, 0.0
	for i, x := range at {
		made.at[i] = int8(math.Round(float64(x * 127 / most)))
		long += float64(made.at[i]) * float64(made.at[i])
	}
	made.long = float32(math.Sqrt(long))
	return made, true
}

func (a part) likeness(to []float32) float32 {
	sum := float32(0)
	for i, x := range a.at {
		sum += float32(x) * to[i]
	}
	return sum / a.long
}

// searchWords are the words of a query without their endings.
func searchWords(query string) []string {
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
	return words
}

// nearFile is a file close to a query, and its closest place.
type nearFile struct {
	name, said     string
	line, from, to int
	words          bool // it holds a word of the query
}

// closest names the files nearest to a query. It gives up after a few
// seconds: it is a help, never a wait.
func (p *Project) closest(ctx context.Context, root *os.Root, files []string, query string) string {
	if len(searchWords(query)) < 2 {
		return ""
	}
	ctx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	found, waiting := p.nearest(ctx, root, files, query, 8)
	if len(found) == 0 {
		return ""
	}
	said := "\nThe closest files, by words and by meaning:"
	if !slices.ContainsFunc(found, func(at nearFile) bool { return at.words }) {
		// Meaning always finds something nearest, near or not.
		found = found[:min(len(found), 3)]
		said = "\nNo file read holds these words. Closest by meaning alone, so they can be far off:"
	}
	for _, at := range found {
		said += fmt.Sprintf("\n%s:%d:%s", at.name, at.line, at.said)
	}
	if waiting > 0 {
		said += fmt.Sprintf("\n[%d files are still being read, so a closer one can be among them.]", waiting)
	}
	return said
}

// nearest finds the files closest to a query, by its words, the rare ones
// counting more, and by what it means. It reads the files as they are now;
// the reading is kept in memory only and nothing leaves this computer.
//
// With pieces, each piece of a file stands for itself, for reading a passage
// and not for finding a file.
func (p *Project) nearest(ctx context.Context, root *os.Root, files []string, query string, most int, pieces ...bool) (found []nearFile, waiting int) {
	words := searchWords(query)
	if len(words) == 0 {
		return nil, 0
	}
	type place struct {
		name        string
		times       []float64
		size, score float64
		like        float32
		best        part
	}
	var places []*place
	var mu sync.Mutex
	in, all, means := make([]float64, len(words)), 0.0, openMeaning().of(query)
	files = slices.Clone(files)
	add := func(at *place, text string) {
		at.times, at.size = make([]float64, len(words)), float64(len(text))
		lower, path := strings.ToLower(text), strings.ToLower(at.name)
		for i, word := range words {
			// A word in the file's own name says what the file is about.
			at.times[i] = float64(strings.Count(lower, word) + 5*strings.Count(path, word))
		}
		mu.Lock()
		defer mu.Unlock()
		for i, times := range at.times {
			if times > 0 {
				in[i]++
			}
		}
		all += at.size
		places = append(places, at)
	}
	left, reading := p.eachFile(ctx, root, files, runtime.GOMAXPROCS(0), nil, func(name string, data []byte, stamp fileStamp) {
		whole, lines := &place{name: name}, []string(nil)
		if len(pieces) > 0 {
			lines = strings.Split(string(data), "\n")
		}
		for _, piece := range p.partsOf(ctx, name, data, stamp) {
			like := piece.likeness(means)
			if lines != nil {
				add(&place{name: name, like: like, best: piece}, strings.Join(lines[piece.line-1:piece.end], "\n"))
			} else if like > whole.like {
				whole.like, whole.best = like, piece
			}
		}
		if lines == nil {
			add(whole, string(data))
		}
	})
	if waiting = left; errors.Is(reading, context.DeadlineExceeded) {
		// The rest is read behind, so the next search has it.
		p.readBehind(&p.outlines.behind, 4, files, nil, func(ctx context.Context, name string, data []byte, stamp fileStamp) {
			p.partsOf(ctx, name, data, stamp)
		})
	}
	if len(places) == 0 {
		return nil, waiting
	}
	// BM25: a rare word counts more, repeating it counts less each time, and
	// a long file needs more of them than a short one.
	rare, middle := make([]float64, len(words)), max(all, 1)/float64(len(places))
	for i := range words {
		rare[i] = math.Log(1 + (float64(len(places))-in[i]+0.5)/(in[i]+0.5))
	}
	for _, at := range places {
		for w, times := range at.times {
			at.score += rare[w] * times * 2.2 / (times + 1.2*(0.25+0.75*at.size/middle))
		}
	}
	// Two orders, one by words and one by meaning, become one: a file high in
	// either comes up, one high in both comes first.
	joined := map[*place]float64{}
	join := func(order func(a, b *place) int, counts func(*place) bool) {
		slices.SortFunc(places, func(a, b *place) int {
			return cmp.Or(order(a, b), cmp.Compare(a.name, b.name), cmp.Compare(a.best.line, b.best.line))
		})
		for i, at := range places[:min(len(places), 50)] {
			if counts(at) {
				joined[at] += 1 / float64(60+i)
			}
		}
	}
	join(func(a, b *place) int { return cmp.Compare(b.score, a.score) }, func(at *place) bool { return at.score > 0 })
	join(func(a, b *place) int { return cmp.Compare(b.like, a.like) }, func(at *place) bool { return at.like > 0 })
	places = slices.DeleteFunc(places, func(at *place) bool { return joined[at] == 0 })
	slices.SortStableFunc(places, func(a, b *place) int {
		return cmp.Or(cmp.Compare(joined[b], joined[a]), cmp.Compare(a.name, b.name), cmp.Compare(a.best.line, b.best.line))
	})
	for _, at := range places[:min(len(places), most)] {
		if len(pieces) > 0 {
			found = append(found, nearFile{name: at.name, from: at.best.line, to: at.best.end})
			continue
		}
		text, err := root.ReadFile(at.name)
		if err != nil {
			continue
		}
		number, best, top := 0, "", 0.0
		for i, line := range strings.Split(string(text), "\n") {
			held, low := 0.0, strings.ToLower(line)
			for w, word := range words {
				if strings.Contains(low, word) {
					held += rare[w]
				}
			}
			// The piece closest in meaning is where its words count most.
			if at.best.line <= i+1 && i+1 <= at.best.end && strings.TrimSpace(line) != "" {
				held = 2*held + 0.01
			}
			if held > top {
				number, best, top = i+1, strings.TrimSpace(line), held
			}
		}
		if number == 0 {
			continue
		}
		if len(best) > 160 {
			best = strings.ToValidUTF8(best[:160], "") + " …"
		}
		found = append(found, nearFile{name: at.name, said: best, line: number, words: at.score > 0})
	}
	return found, waiting
}

// readBehind goes on reading a project too large for one wait, on one in share
// of the processors so the computer stays free.
func (p *Project) readBehind(busy *atomic.Bool, share int, files []string, known func(name string, stamp fileStamp) bool, do func(ctx context.Context, name string, data []byte, stamp fileStamp)) {
	if !busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer busy.Store(false)
		root, err := os.OpenRoot(p.Root)
		if err != nil {
			return
		}
		defer root.Close()
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
		defer stop()
		_, _ = p.eachFile(ctx, root, files, max(1, runtime.GOMAXPROCS(0)/share), known, func(name string, data []byte, stamp fileStamp) { do(ctx, name, data, stamp) })
	}()
}

//go:embed meaning.bin
var meaningFile string

// meaning turns words into numbers that lie close when they mean alike. It is
// potion-code-16M-v2 and runs on this computer.
type meaning struct {
	words  map[string]int32
	scale  []float32
	number string
	size   int
}

var openMeaning = sync.OnceValue(func() *meaning {
	head := []byte(meaningFile[:12])
	rows, size, long := int(binary.LittleEndian.Uint32(head)), int(binary.LittleEndian.Uint32(head[4:])), int(binary.LittleEndian.Uint32(head[8:]))
	m := &meaning{words: make(map[string]int32, rows), scale: make([]float32, rows), size: size}
	rest := meaningFile[12+long:]
	i := int32(0)
	for word := range strings.SplitSeq(meaningFile[12:12+long], "\n") {
		m.words[word] = i
		m.scale[i] = math.Float32frombits(binary.LittleEndian.Uint32([]byte(rest[4*i : 4*i+4])))
		i++
	}
	m.number = rest[4*rows:]
	return m
})

// tokens splits text as the model learned it.
func (m *meaning) tokens(text string) []int32 {
	var out []int32
	var word []rune
	end := func() {
		if len(word) == 0 {
			return
		}
		defer func() { word = word[:0] }()
		if len(word) > 100 {
			return
		}
		from := len(out)
		for start := 0; start < len(word); {
			found := false
			for stop := len(word); stop > start; stop-- {
				piece := string(word[start:stop])
				if start > 0 {
					piece = "##" + piece
				}
				if id, ok := m.words[piece]; ok {
					out, start, found = append(out, id), stop, true
					break
				}
			}
			if !found {
				out = out[:from]
				return
			}
		}
	}
	for _, r := range norm.NFD.String(text) {
		switch {
		case r == 0 || r == 0xFFFD || unicode.Is(unicode.Mn, r):
		case unicode.IsSpace(r):
			end()
		case unicode.Is(unicode.C, r):
		case r < 128 && (unicode.IsPunct(r) || unicode.IsSymbol(r)) || unicode.IsPunct(r) || unicode.Is(unicode.Han, r):
			end()
			word = append(word, r)
			end()
		default:
			word = append(word, []rune(strings.ToLower(string(r)))...)
		}
	}
	end()
	return out
}

// of is the direction text points in, of length one.
func (m *meaning) of(text string) []float32 {
	sum := make([]float32, m.size)
	for _, id := range m.tokens(text) {
		row, scale := m.number[int(id)*m.size/2:(int(id)+1)*m.size/2], m.scale[id]
		for i := range row {
			// Two numbers from -7 to 7 share a byte.
			sum[2*i] += float32(int(row[i]>>4)-8) * scale
			sum[2*i+1] += float32(int(row[i]&15)-8) * scale
		}
	}
	long := 0.0
	for _, x := range sum {
		long += float64(x) * float64(x)
	}
	if long = math.Sqrt(long); long > 0 {
		for i := range sum {
			sum[i] /= float32(long)
		}
	}
	return sum
}
