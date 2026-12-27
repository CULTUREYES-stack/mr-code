package tools

import (
	"os"
	"testing"
	"time"
)

func TestParseStat(t *testing.T) {
	id, parent, cpu, ok := parseStat("4242 (my (odd) prog) R 17 4242 4242 0 -1 4194560 120 0 0 0 250 30 40 10 20 0 1 0 100 0 0")
	if !ok || id != 4242 || parent != 17 || cpu != 3300*time.Millisecond {
		t.Fatalf("%d %d %v %v", id, parent, cpu, ok)
	}
	if _, _, ok := treeCPU(os.Getpid()); !ok {
		t.Fatal("this test's own processor time was not read")
	}
}
