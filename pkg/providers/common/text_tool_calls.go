package common

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Some OpenAI-compatible models (notably free models behind a gateway) send
// tool calls as plain text instead of structured tool_calls. The shape looks
// like:
//
//	[tool_use: edit_file<arg_key:ID>path</arg_key:ID><arg_value:ID>...</arg_value:ID></tool_call:ID></tool_calls:ID>
//
// This file recognizes that shape so it never reaches the chat transcript and
// the tool is executed instead.
const textToolOpen = "[tool_use:"

var textNumberPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?$`)

// NormalizeThinkTags removes inline thinking drafts. Some models put a draft
// followed by </think:ID> and then repeat the final answer; only the text after
// the last closing tag is visible.
func NormalizeThinkTags(content string) string {
	return strings.TrimSpace(stripThinking(content))
}

// NormalizeTextToolCalls strips textual tool calls from Content and turns them
// into structured ToolCalls when the provider did not send any.
func NormalizeTextToolCalls(response *LLMResponse) {
	if response == nil {
		return
	}
	clean, calls := cleanLeakedText(response.Content)
	makeToolCallIDsUnique(calls)
	response.Content = clean
	if len(calls) == 0 {
		return
	}
	if len(response.ToolCalls) == 0 {
		response.ToolCalls = calls
		if strings.TrimSpace(response.FinishReason) == "" ||
			strings.EqualFold(response.FinishReason, "stop") {
			response.FinishReason = "tool_calls"
		}
	}
}

// VisibleStreamContent hides an in-progress textual tool call or thinking draft
// from the live stream while keeping visible prose.
func VisibleStreamContent(accumulated string) string {
	if !hasLeakMarker(accumulated) {
		return strings.TrimRight(accumulated, " \t\r\n")
	}
	visible := stripThinking(accumulated)
	for _, tag := range findThinkTags(visible) {
		if !tag.closing {
			visible = visible[:tag.start]
			break
		}
	}
	visible, _ = cleanLeakedText(visible)
	return visible
}

// ParseTextToolCalls returns the visible text and the parsed tool calls. An
// unfinished block is removed from the visible text but does not create a call.
func ParseTextToolCalls(content string) (string, []ToolCall) {
	if !strings.Contains(content, textToolOpen) {
		return content, nil
	}
	clean, calls := stripTextToolBlocks(content)
	makeToolCallIDsUnique(calls)
	return strings.TrimSpace(clean), calls
}

// makeToolCallIDsUnique renumbers repeated IDs. Tool results are matched to
// calls by ID, so two calls in one response must not share it.
func makeToolCallIDsUnique(calls []ToolCall) {
	used := make(map[string]bool, len(calls))
	for i := range calls {
		id := calls[i].ID
		for suffix := 2; used[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", calls[i].ID, suffix)
		}
		used[id] = true
		calls[i].ID = id
	}
}

func decodeTextToolValue(value string) any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return value
	}
	first := trimmed[0]
	if first != '{' && first != '[' && trimmed != "true" && trimmed != "false" &&
		trimmed != "null" && !textNumberPattern.MatchString(trimmed) {
		return value
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
		return decoded
	}
	return value
}
