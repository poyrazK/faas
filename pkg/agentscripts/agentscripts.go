// Package agentscripts is how an agent run follows a script in place of its
// harness (ADR-20270101112736): the files and the command the run gets, and
// how it says where the script stopped. gregale_run.py is what the script
// imports.
//
// adr: 20270101112736
package agentscripts

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

//go:embed gregale_run.py
var helper []byte

const (
	dir        = "script"
	helperPath = dir + "/gregale_run.py"
	scriptPath = dir + "/script.py"

	// stopMark starts the line the helper ends a stopped script's log with.
	stopMark = "gregale-script-stopped: "
	// maxStepRunes and maxReasonBytes bound what is kept of that line, which
	// the guest wrote.
	maxStepRunes   = 80
	maxReasonBytes = 2000
)

var validName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidName reports whether name can name a script.
func ValidName(name string) bool { return validName.MatchString(name) }

// Command runs the script. -B: the input directory takes no bytecode.
func Command() []string {
	return []string{"python3", "-B", "/input/" + helperPath, "/input/" + scriptPath}
}

// Files are what Command needs under the run's input directory.
func Files(source string) []agentrunproto.File {
	return []agentrunproto.File{{Path: helperPath, Content: helper}, {Path: scriptPath, Content: []byte(source)}}
}

// Stop is where and why a script stopped.
type Stop struct {
	Step   string `json:"step"`
	Reason string `json:"reason"`
}

// ParseStop reads the end of a failed run's log. ok is false when it does not
// say why the script ended, for example because the VM ran out of memory. The
// line need not be the last: stdout and stderr reach agentd as two streams.
func ParseStop(log string) (stop Stop, ok bool) {
	at := strings.LastIndex("\n"+log, "\n"+stopMark)
	if at < 0 {
		return Stop{}, false
	}
	line, _, _ := strings.Cut(log[at+len(stopMark):], "\n")
	if json.Unmarshal([]byte(line), &stop) != nil {
		return Stop{}, false
	}
	stop.Step, stop.Reason = clean(stop.Step), clean(stop.Reason)
	if r := []rune(stop.Step); len(r) > maxStepRunes {
		stop.Step = string(r[:maxStepRunes])
	}
	for len(stop.Reason) > maxReasonBytes {
		_, size := utf8.DecodeLastRuneInString(stop.Reason)
		stop.Reason = stop.Reason[:len(stop.Reason)-size]
	}
	return stop, true
}

// clean drops what cannot be stored or would not show.
func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
}

// Message is the outcome message of a run whose script stopped.
func (s Stop) Message() string {
	switch {
	case s.Step == "":
		return "the script stopped: " + s.Reason
	case s.Reason == "":
		return "the script stopped at step " + s.Step
	}
	return "the script stopped at step " + s.Step + ": " + s.Reason
}
