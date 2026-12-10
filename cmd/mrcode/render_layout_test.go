package main

import (
	"fmt"
	"testing"
	"time"
)

// TestShowRenderedBlocks prints how each block type actually looks, so the
// design can be judged from the screen rather than assumed from the code.
func TestShowRenderedBlocks(t *testing.T) {
	m := testModel()
	m.width = 76
	m.blocks = []transcriptBlock{
		{kind: "user", title: "You", body: "make the test pass", at: time.Now()},
		{kind: "assistant", title: "Mr. Code", body: "I'll run the suite first.\n\nRunning it now.", at: time.Now()},
		{kind: "tool", title: "run_command  command=go test ./...", toolState: "Done", body: "ok  \tpkg 0.2s", at: time.Now(), started: time.Now(), ended: time.Now()},
		{kind: "tool", title: "edit_file  path=main.go", toolState: "Failed", body: "ERROR: no match", at: time.Now(), started: time.Now(), ended: time.Now()},
		{kind: "notice", title: "Approval saved", body: "cmd — further steps here will not ask.", at: time.Now()},
		{kind: "notice", title: "Project diff", body: "diff --git a/x b/x\n@@ -1,2 +1,3 @@\n keep\n-old line\n+new line\n+another", at: time.Now()},
	}
	m.refreshTranscript()
	fmt.Println(m.transcript)
}
