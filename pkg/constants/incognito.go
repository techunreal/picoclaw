package constants

import "strings"

// IncognitoIDPrefix starts the IDs that the Web UI gives to incognito chats. A chat with
// such an ID is incognito even when nothing else says so: after a restart of the gateway,
// or when a page takes it for an ordinary chat.
const IncognitoIDPrefix = "incognito-"

// IsIncognitoID reports whether the ID of a chat of the Web UI, also with "pico:" before
// it, says that the chat is incognito.
func IsIncognitoID(id string) bool {
	return strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(id), "pico:"), IncognitoIDPrefix)
}
