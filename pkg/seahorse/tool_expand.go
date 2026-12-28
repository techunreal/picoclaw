package seahorse

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/sipeed/picoclaw/pkg/tools"
)

// ExpandTool recovers full message content by ID.
type ExpandTool struct {
	engine *RetrievalEngine
}

func NewExpandTool(engine *RetrievalEngine) *ExpandTool {
	return &ExpandTool{engine: engine}
}

func (t *ExpandTool) Name() string {
	return "short_expand"
}

func (t *ExpandTool) Description() string {
	return `Get full message content by ID.

Use when short_grep returns messages and you need complete content (not just snippet).

Parameters:
- message_ids (required): Array of message ID strings (from short_grep results)
- offset: Where to go on in long results of tools (nextOffset of the last call)

Returns message with:
- content: Full text content
- parts: Structured content
  - text: Full text
  - tool_use: name, arguments, toolCallId
  - tool_result: toolCallId and text; a long text comes in pieces, with nextOffset for the next one
  - media: description (type and size), and mediaUri when it is a file

Notes:
- A tool_result is what the tool returned at that time. Run the tool again when you need the present state.
- The data of images that the user sent is not returned.

Example:
  {"message_ids": ["10", "25"]}`
}

func (t *ExpandTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"message_ids": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Message IDs to expand (from short_grep results, e.g., [\"10\", \"25\"])",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Where to go on in long results of tools: nextOffset of the last call (default: 0)",
			},
		},
		"required": []string{"message_ids"},
	}
}

func (t *ExpandTool) Execute(ctx context.Context, args map[string]any) *tools.ToolResult {
	idsRaw, ok := args["message_ids"].([]any)
	if !ok || len(idsRaw) == 0 {
		return tools.ErrorResult(
			"Missing required 'message_ids' argument. " +
				"Example: {\"message_ids\": [\"10\", \"25\"]}")
	}

	// Parse message IDs
	messageIDs := make([]int64, 0, len(idsRaw))
	for _, id := range idsRaw {
		switch v := id.(type) {
		case string:
			var n int64
			if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
				return tools.ErrorResult(fmt.Sprintf("Invalid message_id %q: %v", v, err))
			}
			messageIDs = append(messageIDs, n)
		case float64:
			messageIDs = append(messageIDs, int64(v))
		}
	}

	offset := 0
	if value, ok := args["offset"].(float64); ok {
		offset = max(int(value), 0)
	}
	current, err := t.engine.ConversationOf(ctx, tools.ToolSessionKey(ctx))
	if err != nil {
		return tools.ErrorResult("Expand failed: " + err.Error())
	}

	result, err := t.engine.ExpandMessages(ctx, messageIDs)
	if err != nil {
		return tools.ErrorResult("Expand failed: " + err.Error())
	}

	// Build response with filtered parts
	messages := make([]map[string]any, 0, len(result.Messages))
	outsideText := false
	for _, msg := range result.Messages {
		outsideText = outsideText || fromOthers(msg.Role, msg.Content, msg.ConversationID, current)
		parts := make([]map[string]any, 0, len(msg.Parts))
		for _, p := range msg.Parts {
			part := map[string]any{"type": p.Type}
			switch p.Type {
			case "text":
				part["text"] = p.Text
			case "tool_use":
				part["name"] = p.Name
				part["arguments"] = p.Arguments
				part["toolCallId"] = p.ToolCallID
			case "tool_result":
				part["toolCallId"] = p.ToolCallID
				piece, next := pieceOf(p.Text, offset, expandedResult/len(result.Messages))
				part["text"] = piece
				if next > 0 {
					part["nextOffset"] = next
				}
			case "media":
				part["description"] = mediaNote(p)
				if !isDataURI(p.MediaURI) {
					part["mediaUri"] = p.MediaURI
				}
			}
			parts = append(parts, part)
		}

		content := msg.Content
		if msg.Role == "tool" && len(msg.Parts) > 0 {
			content = "" // it is in the parts
		}
		messages = append(messages, map[string]any{
			"id":             fmt.Sprintf("%d", msg.ID),
			"role":           msg.Role,
			"content":        content,
			"parts":          parts,
			"conversationId": msg.ConversationID,
		})
	}

	output := map[string]any{
		"success":    true,
		"tokenCount": result.TokenCount,
		"messages":   messages,
	}
	data, err := json.Marshal(output)
	if err != nil {
		return tools.ErrorResult(fmt.Sprintf("failed to marshal expand result: %v", err))
	}
	expanded := tools.NewToolResult(string(data))
	expanded.OutsideText = outsideText
	return expanded
}

// expandedResult is how many characters of tool results one call returns.
const expandedResult = 8000

// pieceOf returns the part of a text from offset on, and where the next one starts, or 0.
func pieceOf(text string, offset, limit int) (string, int) {
	runes := []rune(text)
	offset = min(offset, len(runes))
	limit = max(limit, 500)
	if len(runes)-offset <= limit {
		return string(runes[offset:]), 0
	}
	return string(runes[offset : offset+limit]), offset + limit
}
