package agentfiles

import (
	"slices"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	maxDiffLines = 400
	maxDiffBytes = 64 << 10
	maxLineBytes = 4 << 10
	// maxComparedLines limits the slow comparison. More lines are shown as replaced.
	maxComparedLines = 2000

	opAdded   = "+"
	opRemoved = "-"
	opGap     = "@" // lines that stayed the same are left out here
)

// Line is an added or removed line, or a gap between two places.
type Line struct {
	Op   string `json:"op"`
	Text string `json:"text,omitempty"`
}

// diffLines returns the lines that differ. It has no lines around them: those can be text of
// another chat, and the list is stored with this one.
func diffLines(before, after []byte) []Line {
	a, b := splitLines(before), splitLines(after)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	var lines []Line
	add := func(op string, texts []string) {
		for _, text := range texts {
			lines = append(lines, Line{op, text})
		}
	}
	if len(a) > maxComparedLines || len(b) > maxComparedLines {
		add(opRemoved, a)
		add(opAdded, b)
		return lines
	}
	for _, step := range difflib.NewMatcherWithJunk(a, b, false, nil).GetOpCodes() {
		if step.Tag == 'e' {
			if len(lines) > 0 {
				lines = append(lines, Line{Op: opGap})
			}
			continue
		}
		add(opRemoved, a[step.I1:step.I2])
		add(opAdded, b[step.J1:step.J2])
	}
	if len(lines) > 0 && lines[len(lines)-1].Op == opGap {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func splitLines(content []byte) []string {
	text := strings.TrimSuffix(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// limitLines cuts a list that is too long to store and show.
func limitLines(lines []Line) ([]Line, bool) {
	lines = slices.Clone(lines)
	size, cut := 0, false
	for i := range lines {
		if len(lines[i].Text) > maxLineBytes {
			lines[i].Text = strings.ToValidUTF8(lines[i].Text[:maxLineBytes], "") + "…"
			cut = true
		}
		if size += len(lines[i].Text); i >= maxDiffLines || size > maxDiffBytes {
			return lines[:i], true
		}
	}
	return lines, cut
}
