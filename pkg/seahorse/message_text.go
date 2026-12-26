package seahorse

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/outside"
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
	if len(parts) > 0 {
		m.Content = ownText(parts)
	}
}

func (m *Message) readableText() string {
	if len(m.Parts) == 0 {
		return m.Content
	}
	return partsToReadableContent(m.Parts)
}

// withoutOutsideText returns the message without the text of tool results, attached files
// and other agents.
func (m Message) withoutOutsideText() *Message {
	if len(m.Parts) == 0 {
		switch m.Role {
		case "tool":
			m.Content = "Tool result: " + outside.Omitted
		case "user":
			m.Content = outside.OmitFromUserText(m.Content)
		}
		return &m
	}
	m.Parts = slices.Clone(m.Parts)
	for i := range m.Parts {
		switch part := &m.Parts[i]; {
		case part.Type == "tool_result":
			part.Text = outside.Omitted
		case m.Role == "user":
			part.Text = outside.OmitFromUserText(part.Text)
		}
	}
	return &m
}

// partsToReadableContent derives the readable text from message parts.
func partsToReadableContent(parts []MessagePart) string {
	var lines []string
	for _, p := range parts {
		if p.Type == "tool_result" {
			lines = append(lines, "Tool result: "+p.Text)
			continue
		}
		if p.Text != "" {
			lines = append(lines, p.Text)
		}
		switch p.Type {
		case "tool_use":
			lines = append(lines, "Tool call: "+p.Name+" "+p.Arguments)
		case "media":
			lines = append(lines, mediaNote(p))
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

var (
	inlineData     = regexp.MustCompile(`(?i)data:[\w./+-]*;base64,[A-Za-z0-9+/=]*`)
	oldPartMarkers = strings.NewReplacer("[tool_use: ", "[Tool call: ", "[tool_result for ", "[Tool result for ")
)

// cleanOldSummary removes what summaries of versions before 0.1.67.1 can repeat from the
// texts of that time: the data of images, and markers that a model may imitate.
func cleanOldSummary(content string) string {
	if strings.Contains(content, ";base64,") {
		content = inlineData.ReplaceAllString(content, "image data")
	}
	return oldPartMarkers.Replace(content)
}
