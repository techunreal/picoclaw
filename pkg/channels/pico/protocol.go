package pico

import (
	"strings"
	"time"
)

// Protocol message types.
const (
	// TypeMessageSend is sent from client to server.
	TypeMessageSend = "message.send"
	TypeMediaSend   = "media.send"
	TypePing        = "ping"

	// TypeMessageCreate is sent from server to client.
	TypeMessageCreate = "message.create"
	TypeMessageUpdate = "message.update"
	TypeMessageDelete = "message.delete"
	TypeMediaCreate   = "media.create"
	TypeTypingStart   = "typing.start"
	TypeTypingStop    = "typing.stop"
	// TypeTurnState reports whether a turn is running for the session. It is sent
	// on connect and on every change.
	TypeTurnState = "turn.state"
	// TypeFilesChanged has the changes of an answer in memory, agent files and skills. It is
	// sent when the answer ends, and when a change is undone.
	TypeFilesChanged = "files.changed"
	// TypeCompactionState tells whether the chat is being summarized ("running"), will be
	// after the answer ("waiting"), or neither. A new connection only gets the first two.
	TypeCompactionState = "compaction.state"
	// TypeCompactionDone has the summary that the model reads from now on.
	TypeCompactionDone = "compaction.done"
	// TypeCompactionNotice has a text for the user when no summary could be made.
	TypeCompactionNotice = "compaction.notice"
	// TypeServerWait tells why a request waits before it is sent again: "busy",
	// "graphics_card", or "" when it no longer waits.
	TypeServerWait = "server.wait"
	// TypeContextUsage has the values of the context meter without a message. With
	// "unless_known" they are older than what a running answer may have sent.
	TypeContextUsage = "context.usage"
	TypeError        = "error"
	TypePong         = "pong"

	PayloadKeyContent     = "content"
	PayloadKeyThought     = "thought"
	PayloadKeyKind        = "kind"
	PayloadKeyPlaceholder = "placeholder"
	PayloadKeyToolCalls   = "tool_calls"
	PayloadKeyModelName   = "model_name"
	PayloadKeyUsage       = "usage"
	PayloadKeyActive      = "active"
	// PayloadKeyStopped marks the answer of a turn that the user stopped.
	PayloadKeyStopped = "stopped"

	// PayloadKeyReplay marks a message that a new connection gets because it came too
	// late for the original. The page may know the text already.
	PayloadKeyReplay = "replay"

	MessageKindThought   = "thought"
	MessageKindToolCalls = "tool_calls"
)

// PicoMessage is the wire format for all Pico Protocol messages.
type PicoMessage struct {
	Type      string         `json:"type"`
	ID        string         `json:"id,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	Timestamp int64          `json:"timestamp,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
}

// newMessage creates a PicoMessage with the given type and payload.
func newMessage(msgType string, payload map[string]any) PicoMessage {
	return PicoMessage{
		Type:      msgType,
		Timestamp: time.Now().UnixMilli(),
		Payload:   payload,
	}
}

func isThoughtPayload(payload map[string]any) bool {
	kind, _ := payload[PayloadKeyKind].(string)
	if strings.EqualFold(strings.TrimSpace(kind), MessageKindThought) {
		return true
	}

	// Keep pico_client inbound-compatible with legacy servers that still send
	// the pre-kind boolean thought marker.
	thought, _ := payload[PayloadKeyThought].(bool)
	return thought
}

func newErrorWithPayload(code, message string, extra map[string]any) PicoMessage {
	payload := map[string]any{
		"code":    code,
		"message": message,
	}
	for key, value := range extra {
		payload[key] = value
	}
	return newMessage(TypeError, payload)
}

// newError creates an error PicoMessage.
func newError(code, message string) PicoMessage {
	return newErrorWithPayload(code, message, nil)
}
