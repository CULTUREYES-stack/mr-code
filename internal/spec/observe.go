package spec

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Result is what a measurement must show.
type Result struct {
	Exact   bool
	Within  float64 // how far a number may be from the reference
	Percent bool    // Within is a part of the reference, in percent
	Of      string  // the file that holds the reference; "" is the files before the task
	Faster  float64 // the least part of the time that must be gone, in percent
	GPU     bool
}

var (
	withinRule = regexp.MustCompile(`(?i)^within (\d+(?:\.\d+)?)\s*(%?)(?: of (\S+))?$`)
	exactRule  = regexp.MustCompile(`(?i)^exactly(?: (\S+))?$`)
	fasterRule = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)\s*% faster$`)
	gpuRule    = regexp.MustCompile(`(?i)^on the gpu$`)
)

// ReadResult reads a task's result line: "within 0.5% of ref.txt, 20% faster,
// on the GPU".
func ReadResult(line string) (Result, error) {
	var r Result
	compared := false
	for _, part := range strings.Split(line, ",") {
		part = strings.Join(strings.Fields(strings.ReplaceAll(part, "`", "")), " ")
		if found := withinRule.FindStringSubmatch(part); found != nil {
			r.Within, _ = strconv.ParseFloat(found[1], 64)
			r.Percent, r.Of, compared = found[2] != "", found[3], true
		} else if found := exactRule.FindStringSubmatch(part); found != nil {
			r.Exact, r.Of, compared = true, found[1], true
		} else if found := fasterRule.FindStringSubmatch(part); found != nil {
			r.Faster, _ = strconv.ParseFloat(found[1], 64)
		} else if gpuRule.MatchString(part) {
			r.GPU = true
		} else {
			return r, fmt.Errorf("%q is not \"exactly\", \"within 0.5%%\", either one with a reference (\"exactly ref.txt\", \"within 0.5%% of ref.txt\"), \"20%% faster\" or \"on the GPU\"", part)
		}
	}
	switch {
	case !compared:
		return r, errors.New("it does not say how close the output must stay: \"exactly\" or \"within 0.5%\"")
	case r.Faster < 0 || r.Faster >= 100:
		return r, errors.New("faster is a part of the time, under 100%")
	}
	return r, nil
}

// ReadAnswer splits an answers line into its address and the words it must
// answer with. A program that ends by itself has no address: its line says
// what it prints.
func ReadAnswer(line string) (address, says string, err error) {
	if words, ok := strings.CutPrefix(strings.TrimSpace(strings.ReplaceAll(line, "`", "")), "prints "); ok {
		if says = strings.Trim(strings.TrimSpace(words), "\""); says == "" {
			return "", "", fmt.Errorf("%q does not say which words it must print", line)
		}
		return "", says, nil
	}
	address, says, _ = strings.Cut(strings.TrimSpace(strings.ReplaceAll(line, "`", "")), " ")
	says = strings.Trim(strings.TrimSpace(says), "\"")
	target, bad := url.Parse(address)
	switch {
	case bad != nil || target.Scheme != "http" && target.Scheme != "https" || target.Host == "":
		return "", "", fmt.Errorf("%q does not begin with an address such as http://localhost:8080/health, or with \"prints\"", line)
	case says == "":
		return "", "", fmt.Errorf("%q does not say which words the address must answer with", line)
	}
	return address, says, nil
}

// observedFault says what is missing for a task to be seen running or
// measured.
func (t Task) observedFault() error {
	switch {
	case openQuote(t.Runs) || strings.Contains(t.Runs, "```"):
		return errors.New("runs: is not one whole command")
	case openQuote(t.Measure) || strings.Contains(t.Measure, "```"):
		return errors.New("measure: is not one whole command")
	case (t.Runs == "") != (len(t.Answers) == 0):
		return errors.New("runs: and answers: go together: the command that starts it, and an address with the words it must answer with, or \"prints\" and the words")
	case (t.Measure == "") != (t.Result == ""):
		return errors.New("measure: and result: go together: the command, and what its comparison must show")
	case (t.Runs != "" || t.Measure != "") && t.Check == "":
		return errors.New("runs: and measure: come beside a check:, never instead of it")
	}
	prints := 0
	for _, line := range t.Answers {
		address, _, err := ReadAnswer(line)
		if err != nil {
			return fmt.Errorf("answers: %w", err)
		}
		if address == "" {
			prints++
		}
	}
	if prints > 0 && prints < len(t.Answers) {
		return errors.New("answers: is either addresses, of what stays running, or \"prints\", of what ends by itself; give the other a task of its own")
	}
	if t.Result == "" {
		return nil
	}
	want, err := ReadResult(t.Result)
	if err != nil {
		return fmt.Errorf("result: %w", err)
	}
	if want.Of != "" && len(t.Touches) == 0 {
		return fmt.Errorf("touches: is missing, so the task may change any file, the reference %s too; name the files it changes", want.Of)
	}
	if want.Of != "" && t.AllowsPath(want.Of) {
		return fmt.Errorf("reference %s is a file the task itself may change, so it would compare the work with itself; take it from what was there before, or from an earlier task", want.Of)
	}
	return nil
}

// Observed is how a task is seen working beside its check, as the plan writes
// it, or "".
func (t Task) Observed() string {
	var lines []string
	if t.Runs != "" {
		lines = append(lines, "runs: "+t.Runs)
	}
	for _, line := range t.Answers {
		lines = append(lines, "answers: "+line)
	}
	if t.Measure != "" {
		lines = append(lines, "measure: "+t.Measure, "result: "+t.Result)
	}
	return strings.Join(lines, "\n")
}
