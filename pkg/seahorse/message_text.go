package seahorse

import (
	"fmt"
	"strings"
)

// A message with parts has two texts. The own text is what its author wrote; it is the
// only one that goes back to a model as the content of the message. The readable text also
// describes the parts; it is for the search index, search results and summaries.
//
// The own text is stored in the first part, which no version compares when it reads the
// session file again. The content column holds the readable text of the version that wrote
// it, so both texts are always made from the parts.

// StoreContentInParts keeps the content of a message that also has parts.
func (m *Message) StoreContentInParts() {
	if len(m.Parts) > 0 && m.Content != "" && ownText(m.Parts) == "" {
		m.Parts[0].Text = m.Content
	}
}

func ownText(parts []MessagePart) string {
	var texts []string
	for _, part := range parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// setParts gives a loaded message its parts and the matching content.
func (m *Message) setParts(parts []MessagePart) {
	m.Parts = parts
	if len(parts) == 0 {
		return
	}
	m.Content = ownText(parts)
	for _, part := range parts {
		if part.Type == "tool_use" || part.Type == "tool_result" {
			m.Content = partsToReadableContent(parts)
			return
		}
	}
}

func (m *Message) readableText() string {
	if len(m.Parts) == 0 {
		return m.Content
	}
	return partsToReadableContent(m.Parts)
}

// partsToReadableContent derives the readable text from message parts.
func partsToReadableContent(parts []MessagePart) string {
	var lines []string
	for _, p := range parts {
		switch p.Type {
		case "tool_use":
			lines = append(lines, fmt.Sprintf("[tool_use: %s, args: %s]", p.Name, p.Arguments))
		case "tool_result":
			lines = append(lines, fmt.Sprintf("[tool_result for %s: %s]", p.ToolCallID, p.Text))
		case "media":
			if p.Text != "" {
				lines = append(lines, p.Text)
			}
			lines = append(lines, mediaNote(p))
		default:
			if p.Text != "" {
				lines = append(lines, p.Text)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// mediaNote says what a media part is without its data, for example
// "[image: image/jpeg, 2.9 MB]".
func mediaNote(part MessagePart) string {
	mimeType, size := part.MimeType, ""
	if header, data, ok := strings.Cut(part.MediaURI, ","); ok && isDataURI(part.MediaURI) {
		if mimeType == "" {
			mimeType, _, _ = strings.Cut(header[len("data:"):], ";")
		}
		bytes := len(data)
		if strings.HasSuffix(strings.ToLower(header), ";base64") {
			bytes = len(strings.TrimRight(data, "=")) * 3 / 4
		}
		size = formatSize(bytes)
	}
	kind, _, _ := strings.Cut(mimeType, "/")
	switch kind {
	case "image", "audio", "video":
	default:
		kind = "media"
	}
	var details []string
	for _, detail := range []string{mimeType, size} {
		if detail != "" {
			details = append(details, detail)
		}
	}
	if len(details) == 0 {
		return "[" + kind + "]"
	}
	return "[" + kind + ": " + strings.Join(details, ", ") + "]"
}

func isDataURI(uri string) bool {
	return len(uri) >= len("data:") && strings.EqualFold(uri[:len("data:")], "data:")
}

func formatSize(bytes int) string {
	switch {
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20))
	case bytes >= 1<<10:
		return fmt.Sprintf("%d KB", bytes>>10)
	}
	return fmt.Sprintf("%d bytes", bytes)
}
