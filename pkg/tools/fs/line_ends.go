package fstools

import (
	"fmt"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	lf   = "\n"
	crlf = "\r\n"
)

func withLF(text string) string { return strings.ReplaceAll(text, crlf, lf) }

// replaceEditContent replaces the only place that has oldText. When the exact text is not
// there, CRLF and LF count as the same; nothing else does. The lines that stay keep their
// bytes, and new lines end as the lines around them do.
func replaceEditContent(content []byte, oldText, newText string) ([]byte, error) {
	text := string(content)
	start, end, err := findEditPlace(text, oldText)
	if err != nil {
		return nil, err
	}
	// The place can begin or end between the two characters of a line end.
	if start > 0 && text[start-1:min(start+1, end)] == crlf {
		start--
	}
	if end > start && end < len(text) && text[end-1:end+1] == crlf {
		end++
		newText += lf
	}
	return []byte(text[:start] + newLines(text, start, end, withLF(newText), newText) + text[end:]), nil
}

func findEditPlace(text, oldText string) (start, end int, err error) {
	count := strings.Count(text, oldText)
	if count == 1 {
		start = strings.Index(text, oldText)
		return start, start + len(oldText), nil
	}
	if count == 0 {
		plain, oldText := withLF(text), withLF(oldText)
		if count = strings.Count(plain, oldText); count == 1 {
			at := strings.Index(plain, oldText)
			return offsetWithCRLF(text, at), offsetWithCRLF(text, at+len(oldText)), nil
		}
	}
	if count == 0 {
		return 0, 0, fmt.Errorf("old_text not found in file. Make sure it matches exactly")
	}
	return 0, 0, fmt.Errorf("old_text appears %d times. Please provide more context to make it unique", count)
}

// offsetWithCRLF finds in text what is at offset in withLF(text).
func offsetWithCRLF(text string, offset int) int {
	at := 0
	for {
		next := strings.Index(text[at:], crlf)
		if next < 0 || next >= offset {
			return at + offset
		}
		at += next + len(crlf)
		offset -= next + len(lf)
	}
}

// newLines returns what replaces text[start:end]: plain, which has only LF, with the line
// ends of the file. A file without any line end says nothing about them, so it gets given.
func newLines(text string, start, end int, plain, given string) string {
	switch windows := strings.Count(text, crlf); {
	case !strings.Contains(text, lf):
		return given
	case windows == 0:
		return plain
	case windows == strings.Count(text, lf):
		return strings.ReplaceAll(plain, lf, crlf)
	}

	// The file has both. A line that stays keeps its own, a new one gets that of its place.
	was := strings.SplitAfter(text[start:end], lf)
	offsets, old := make([]int, len(was)), make([]string, len(was))
	for i, offset := 0, start; i < len(was); i++ {
		offsets[i], old[i] = offset, withLF(was[i])
		offset += len(was[i])
	}
	lines := strings.SplitAfter(plain, lf)
	var out strings.Builder
	for _, step := range difflib.NewMatcherWithJunk(old, lines, false, nil).GetOpCodes() {
		for i, line := range lines[step.J1:step.J2] {
			if step.Tag == 'e' {
				out.WriteString(was[step.I1+i])
				continue
			}
			place := max(min(step.I1+i, step.I2-1), 0)
			out.WriteString(strings.ReplaceAll(line, lf, lineEndAt(text, offsets[place])))
		}
	}
	return out.String()
}

// lineEndAt returns how the line at offset ends. The last line can have no end; then the
// one before it counts.
func lineEndAt(text string, offset int) string {
	at := strings.Index(text[offset:], lf)
	if at >= 0 {
		at += offset
	} else {
		at = strings.LastIndex(text[:offset], lf)
	}
	if at > 0 && text[at-1] == '\r' {
		return crlf
	}
	return lf
}
