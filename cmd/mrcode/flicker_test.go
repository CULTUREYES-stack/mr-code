package main

import (
	"strings"
	"testing"
	"time"
)

// TestOnlyChangedLinesRedraw covers that a long transcript does not re-render
// when nothing changes, and one new line costs one line of work. The build
// caches each block's rendered body, so repeated frames reuse it.
func TestOnlyChangedLinesRedraw(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 40
	// A long transcript, as a real session has.
	for i := 0; i < 200; i++ {
		m.blocks = append(m.blocks, transcriptBlock{
			kind: "assistant", title: "Mr. Code",
			body: "a paragraph of answer that was already rendered once",
			at:   time.Now(),
		})
	}
	m.refreshTranscript()
	first := m.transcript

	// Every block now has its rendered body cached.
	cached := 0
	for _, b := range m.blocks {
		if b.cacheOK {
			cached++
		}
	}
	if cached == 0 {
		t.Fatal("no block was cached: a long transcript re-renders every frame, which is the flicker")
	}

	// An unchanged frame produces the same bytes, without redoing the work: a
	// mark left in what is kept shows.
	m.refreshTranscript()
	if m.transcript != first {
		t.Fatal("an unchanged frame produced different output")
	}
	kept := m.blocks[0].cacheRender
	m.blocks[0].cacheRender = "KEPT"
	m.refreshTranscript()
	if !strings.Contains(m.transcript, "KEPT") {
		t.Fatal("an unchanged block was drawn again")
	}
	m.blocks[0].cacheRender = kept
	m.refreshTranscript()

	// One new block changes the output, and only near the end.
	m.addBlock("notice", "New", "one more line")
	changed := 0
	a, b := strings.Split(first, "\n"), strings.Split(m.transcript, "\n")
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			changed++
		}
	}
	if changed > 2 {
		t.Fatalf("adding one line changed %d earlier lines", changed)
	}
}
