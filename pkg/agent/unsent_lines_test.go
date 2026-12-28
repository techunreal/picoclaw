package agent

import (
	"regexp"

	"github.com/sipeed/picoclaw/pkg/providers"
)

var sentLine = regexp.MustCompile(`(^|\n\n)\[Sent on [^\]]*\]`)

// unsent removes the lines that say when a message was sent.
func unsent(text string) string { return sentLine.ReplaceAllString(text, "") }

func unsentAll(messages []providers.Message) []providers.Message {
	plain := append([]providers.Message(nil), messages...)
	for i := range plain {
		plain[i].Content = unsent(plain[i].Content)
	}
	return plain
}
