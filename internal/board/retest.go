package board

import (
	"regexp"
	"strings"
)

// A retest is independent of transport success. Never convert a missing or
// contradictory verdict into a pass.
var verdictLine = regexp.MustCompile(`(?im)^\s*VERDICT:[ \t]*(PASS|FAIL|BLOCKED)[ \t\r]*$`)

func verdict(t Task) string {
	if !t.Spec.IsCheck() {
		return ""
	}
	if !t.Terminal() {
		return "PENDING"
	}
	if t.State != "completed" {
		return "BLOCKED"
	}
	matches := verdictLine.FindAllStringSubmatch(t.Result, 2)
	if len(matches) != 1 {
		return "BLOCKED"
	}
	return strings.ToUpper(matches[0][1])
}
