package agent

import (
	"slices"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// sentInfoRule explains the lines of withSentInfo. It never changes, and so the start of the
// prompt stays the same.
const sentInfoRule = "PicoClaw ends the messages of the user with a line that says when they were sent, " +
	"and in group chats by whom. The time of the newest message is the current time. " +
	"The user did not write these lines. Do not write such lines yourself."

// withSentInfo adds to every message of the user when it was sent. The text comes only from
// what is stored with the message, so it is the same in every request, also after a restart:
// a model can keep what it has already read. Messages without a time stay as they are.
func withSentInfo(messages []providers.Message) []providers.Message {
	var stamped []providers.Message
	for i, msg := range messages {
		info := sentInfo(msg)
		if info == "" {
			continue
		}
		if stamped == nil {
			stamped = slices.Clone(messages)
		}
		stamped[i].Content = strings.TrimPrefix(msg.Content+"\n\n"+info, "\n\n")
	}
	if stamped == nil {
		return messages
	}
	return stamped
}

func sentInfo(msg providers.Message) string {
	if msg.Role != "user" || msg.CreatedAt == nil || msg.CreatedAt.IsZero() {
		return ""
	}
	info := "[Sent on " + msg.CreatedAt.Local().Format("2006-01-02 15:04 (Monday)")
	if sender := cleanName(msg.Sender); sender != "" {
		info += " by " + sender
	}
	return info + "]"
}

// messageSender names who wrote a message in a chat that several people can use. The names
// are made up by strangers.
func messageSender(channel, id, displayName string) string {
	if channel == "pico" || constants.IsInternalChannel(channel) {
		return "" // it is always the user
	}
	id, displayName = cleanName(strings.TrimSpace(id)), cleanName(strings.TrimSpace(displayName))
	switch {
	case displayName == "":
		return id
	case id == "":
		return displayName
	}
	return displayName + " (ID: " + id + ")"
}

// sentNow gives a message its time. The clock reading that only this process understands is
// left out, because the stored message does not have it.
func sentNow(msg providers.Message) providers.Message {
	if msg.CreatedAt == nil {
		now := time.Now().Round(0)
		msg.CreatedAt = &now
	}
	return msg
}
