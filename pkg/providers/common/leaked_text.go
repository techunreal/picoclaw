package common

import (
	"regexp"
	"strings"
)

// Cleanup of model markup that leaked into plain text. The web UI has the same
// algorithm in web/frontend/src/features/chat/leaked-text.ts; keep both in step
// and add new inputs to testdata/leaked_text_cases.json, which tests both.

var (
	thinkTagPattern      = regexp.MustCompile(`<(/?)think:[^<>\s]+>`)
	textToolNamePattern  = regexp.MustCompile(`^[ \t\r\n]*([A-Za-z0-9_][A-Za-z0-9_.:/-]*)[ \t\r\n]*`)
	textToolFirstPattern = regexp.MustCompile(`^<(?:arg_key|/tool_calls?):([^<>\s]+)>`)
	textToolGroupPattern = regexp.MustCompile(`^[ \t\r\n]*</tool_calls:[^<>\s]+>`)
)

// leakedSpan is a part of the text that needs special handling: quoted code, a
// complete tool block (call is set), or an unfinished tool block.
type leakedSpan struct {
	start, end int
	code       bool
	call       *ToolCall
}

type thinkTag struct {
	start, end int
	closing    bool
}

// cleanLeakedText returns the visible text and the complete tool calls in it.
func cleanLeakedText(text string) (string, []ToolCall) {
	text = strings.TrimSpace(text)
	if !hasLeakMarker(text) {
		return text, nil
	}
	clean, calls := stripTextToolBlocks(stripThinking(text))
	clean = strings.TrimSpace(clean)
	// Removing one leak can put another tag at the edge of the text. Repeat until
	// the result is stable; every pass that changes the text makes it shorter.
	for {
		next, _ := stripTextToolBlocks(stripThinking(clean))
		next = strings.TrimSpace(next)
		if next == clean {
			return clean, calls
		}
		clean = next
	}
}

func hasLeakMarker(text string) bool {
	return strings.Contains(text, "think:") || strings.Contains(text, textToolOpen)
}

// stripThinking removes drafts: a <think:ID>...</think:ID> block, or everything
// before a lone closing tag. When that would leave no visible text, only the
// tags are removed. Quoted tags are ignored.
func stripThinking(text string) string {
	for {
		tags := findThinkTags(text)
		opener, closer := -1, -1
		for i, tag := range tags {
			if !tag.closing {
				if opener < 0 {
					opener = i
				}
				continue
			}
			closer = i
			if opener >= 0 {
				break
			}
		}
		if closer < 0 {
			return text
		}
		end := tags[closer]
		if opener >= 0 && opener < closer {
			start := tags[opener]
			candidate := text[:start.start] + text[end.end:]
			if !hasVisibleText(candidate) {
				candidate = text[:start.start] + text[start.end:end.start] + text[end.end:]
			}
			text = candidate
			continue
		}
		if hasVisibleText(text[end.end:]) {
			text = text[end.end:]
		} else {
			text = text[:end.start] + text[end.end:]
		}
	}
}

func hasVisibleText(text string) bool {
	text, _ = stripTextToolBlocks(text)
	return strings.TrimSpace(thinkTagPattern.ReplaceAllString(text, "")) != ""
}

func findThinkTags(text string) []thinkTag {
	matches := thinkTagPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	spans := findLeakedSpans(text)
	var tags []thinkTag
	next := 0
	for _, match := range matches {
		start, end := match[0], match[1]
		for next < len(spans) && spans[next].end <= start {
			next++
		}
		if next < len(spans) && spans[next].start <= start &&
			(spans[next].code || spans[next].call != nil) {
			continue
		}
		if isQuotedThinkTag(text, start, end) {
			continue
		}
		tags = append(tags, thinkTag{start: start, end: end, closing: match[2] != match[3]})
	}
	return tags
}

// isQuotedThinkTag reports whether a tag is part of a sentence: it has blanks on
// both sides and other text on the same line in both directions.
func isQuotedThinkTag(text string, start, end int) bool {
	before := strings.TrimRight(text[:start], " \t")
	after := strings.TrimLeft(text[end:], " \t")
	if len(before) == start || len(after) == len(text)-end || before == "" || after == "" {
		return false
	}
	last, first := before[len(before)-1], after[0]
	return last != '\n' && last != '\r' && first != '\n' && first != '\r'
}

func stripTextToolBlocks(text string) (string, []ToolCall) {
	if !strings.Contains(text, textToolOpen) {
		return text, nil
	}
	var clean strings.Builder
	var calls []ToolCall
	position := 0
	for _, span := range findLeakedSpans(text) {
		if span.code {
			continue
		}
		clean.WriteString(text[position:span.start])
		position = span.end
		if span.call != nil {
			calls = append(calls, *span.call)
		}
	}
	clean.WriteString(text[position:])
	return clean.String(), calls
}

// findLeakedSpans scans from left to right, so markup inside code is never a
// tool block and backticks inside tool arguments never start code.
func findLeakedSpans(text string) []leakedSpan {
	var spans []leakedSpan
	for position := 0; position < len(text); {
		offset := strings.IndexAny(text[position:], "`[")
		if offset < 0 {
			break
		}
		position += offset
		if text[position] == '`' {
			end, closed := codeSpanEnd(text, position)
			if closed {
				spans = append(spans, leakedSpan{start: position, end: end, code: true})
			}
			position = end
			continue
		}
		if !strings.HasPrefix(text[position:], textToolOpen) {
			position++
			continue
		}
		end, call := parseTextToolBlock(text, position)
		if end < 0 {
			position += len(textToolOpen)
			continue
		}
		spans = append(spans, leakedSpan{start: position, end: end, call: call})
		position = end
	}
	return spans
}

// codeSpanEnd returns the end of the inline code or fenced block that starts
// with the backticks at start. An open fence runs to the end of the text. When
// the backticks do not start code, it returns the end of the backticks and false.
func codeSpanEnd(text string, start int) (int, bool) {
	contentStart := start + backtickRun(text, start)
	size := contentStart - start
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if index := strings.IndexByte(text[contentStart:], '\n'); index >= 0 {
		lineEnd = contentStart + index
	}
	if size >= 3 && strings.Trim(text[lineStart:start], " \t") == "" &&
		!strings.Contains(text[contentStart:lineEnd], "`") {
		for lineEnd < len(text) {
			fence := lineEnd + 1
			lineEnd = len(text)
			if index := strings.IndexByte(text[fence:], '\n'); index >= 0 {
				lineEnd = fence + index
			}
			line := strings.Trim(text[fence:lineEnd], " \t\r")
			if len(line) >= size && strings.Trim(line, "`") == "" {
				return lineEnd, true
			}
		}
		return len(text), true
	}
	for position := contentStart; position < lineEnd; {
		if text[position] != '`' {
			position++
			continue
		}
		run := backtickRun(text, position)
		position += run
		if run == size {
			return position, true
		}
	}
	return contentStart, false
}

func backtickRun(text string, start int) int {
	end := start
	for end < len(text) && text[end] == '`' {
		end++
	}
	return end - start
}

// parseTextToolBlock reads the block that opens at start and returns its end.
//   - A complete block also returns its call.
//   - An unfinished block returns a nil call. It is hidden but never executed,
//     because running half an edit would be unsafe.
//   - A mere mention such as "[tool_use: ...]" returns -1.
//
// Every tag must carry the block's own ID, taken from its first tag, so a block
// can never use the arguments of a later one.
func parseTextToolBlock(text string, start int) (int, *ToolCall) {
	position := start + len(textToolOpen)
	name := textToolNamePattern.FindStringSubmatch(text[position:])
	if name == nil {
		if strings.TrimSpace(text[position:]) == "" {
			return len(text), nil
		}
		return -1, nil
	}
	position += len(name[0])
	if position == len(text) {
		return len(text), nil
	}
	first := textToolFirstPattern.FindStringSubmatch(text[position:])
	if first == nil {
		if isCutOffTag(text[position:]) {
			return len(text), nil
		}
		return -1, nil
	}
	id := first[1]
	keyOpen, keyClose := "<arg_key:"+id+">", "</arg_key:"+id+">"
	valueOpen, valueClose := "<arg_value:"+id+">", "</arg_value:"+id+">"
	closings := []string{"</tool_call:" + id + ">", "</tool_calls:" + id + ">"}

	args := make(map[string]any)
	key := ""
	markupEnd := -1
	for {
		for position < len(text) && strings.IndexByte(" \t\r\n", text[position]) >= 0 {
			position++
		}
		rest := text[position:]
		for _, closing := range closings {
			if strings.HasPrefix(rest, closing) {
				end := position + len(closing)
				end += len(textToolGroupPattern.FindString(text[end:]))
				return end, &ToolCall{ID: id, Name: name[1], Arguments: args}
			}
		}
		switch {
		case strings.HasPrefix(rest, keyOpen):
			body := rest[len(keyOpen):]
			end := strings.Index(body, keyClose)
			if end < 0 {
				if !strings.ContainsAny(body, " \t\r\n") {
					return len(text), nil
				}
				return markupEnd, nil
			}
			key = strings.TrimSpace(body[:end])
			position += len(keyOpen) + end + len(keyClose)
			markupEnd = position
		case strings.HasPrefix(rest, valueOpen):
			body := rest[len(valueOpen):]
			end := strings.Index(body, valueClose)
			if end < 0 {
				return len(text), nil
			}
			if key != "" {
				args[key] = decodeTextToolValue(body[:end])
			}
			key = ""
			position += len(valueOpen) + end + len(valueClose)
			markupEnd = position
		default:
			if rest == "" || isCutOffTag(rest) {
				return len(text), nil
			}
			// Unknown text inside the block: continue at its next own tag, but
			// only when the block is closed before another one opens.
			own := rest
			if index := strings.Index(own, textToolOpen); index >= 0 {
				own = own[:index]
			}
			if firstIndex(own, closings...) < 0 {
				return markupEnd, nil
			}
			position += firstIndex(own, append(closings, keyOpen, valueOpen)...)
		}
	}
}

// isCutOffTag reports whether the text ends in the middle of a tag.
func isCutOffTag(rest string) bool {
	return strings.HasPrefix(rest, "<") && !strings.ContainsAny(rest, "> \t\r\n")
}

func firstIndex(text string, values ...string) int {
	first := -1
	for _, value := range values {
		if index := strings.Index(text, value); index >= 0 && (first < 0 || index < first) {
			first = index
		}
	}
	return first
}
