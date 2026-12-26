package spec

import (
	"strings"
	"testing"
)

func TestATaskSaysHowItIsSeenWorking(t *testing.T) {
	task := func(lines string) Spec {
		return Parse("## Tasks\n- [ ] **1** Serve\n      touches: main.go\n      scope: The service\n      runs the health page.\n      result is a page, answers with ok,\n      measure the time.\n" + lines)
	}
	plain := task("      check: go test ./...\n")
	if got := plain.Tasks[0]; got.Observed() != "" || !strings.Contains(got.Scope, "answers with ok") {
		t.Fatalf("a scope became a command: %+v", got)
	}
	whole := task("      check: go test ./...\n      runs: `go run .`\n      answers: http://localhost:8080/health ok\n      answers: http://localhost:8080/ \"Good day\"\n      measure: go run ./bench\n      result: within 0.5% of ref.txt, 20% faster, on the GPU\n")
	if err := whole.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := whole.Tasks[0]; got.Observed() != "runs: go run .\nanswers: http://localhost:8080/health ok\nanswers: http://localhost:8080/ \"Good day\"\nmeasure: go run ./bench\nresult: within 0.5% of ref.txt, 20% faster, on the GPU" {
		t.Fatalf("%s", got.Observed())
	}
	if want, _ := ReadResult(whole.Tasks[0].Result); want != (Result{Within: 0.5, Percent: true, Of: "ref.txt", Faster: 20, GPU: true}) {
		t.Errorf("%+v", want)
	}
	if want, err := ReadResult("exactly ref.txt"); err != nil || want != (Result{Exact: true, Of: "ref.txt"}) {
		t.Errorf("%+v %v", want, err)
	}
	if address, says, _ := ReadAnswer(whole.Tasks[0].Answers[1]); address != "http://localhost:8080/" || says != "Good day" {
		t.Errorf("%q %q", address, says)
	}
	for lines, why := range map[string]string{
		"check: x\n      runs: go run .\n":                                           "go together",
		"check: x\n      answers: http://localhost:1/ ok\n":                          "go together",
		"check: x\n      measure: x\n":                                               "go together",
		"check: x\n      result: exactly\n":                                          "go together",
		"runs: go run .\n      answers: http://localhost:1/ ok\n":                    "never instead",
		"check: x\n      runs: go run .\n      answers: localhost ok\n":              "address such as",
		"check: x\n      runs: go run .\n      answers: http://localhost:1/health\n": "which words",
		"check: x\n      runs: sh -c 'go\n      answers: http://localhost:1/ ok\n":   "not one whole command",
		"check: x\n      measure: x\n      result: 20% faster\n":                     "how close",
		"check: x\n      measure: x\n      result: exactly, much faster\n":           "much faster",
		"check: x\n      measure: x\n      result: exactly, 100% faster\n":           "under 100%",
		"check: x\n      measure: x\n      result: exactly main.go\n":                "with itself",
	} {
		if err := task("      " + lines).Validate(); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v, want %q", lines, err, why)
		}
	}
}
