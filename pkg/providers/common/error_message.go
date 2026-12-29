package common

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// maxErrorBody is how much of the answer to a refused request is read. A server can repeat
	// the whole request, so the message can come after a long prompt.
	maxErrorBody = 1 << 20
	// maxErrorPreview is how much of a message people see.
	maxErrorPreview = 1000
	// maxPlainError is how much of an answer that is not JSON counts as the message.
	maxPlainError = 4000
	// htmlErrorPreview is enough to recognize a page.
	htmlErrorPreview = 128
)

// serverMessage is what a server said about a refused request. Nothing else of its answer is
// in it, because that can be a copy of the request, with everything that the user wrote.
type serverMessage struct {
	message string   // for people
	codes   []string // such as "context_length_exceeded"
	details []string // the kind of the error and the setting that it is about
}

// text is what an error is recognized by.
func (m serverMessage) text() string {
	parts := append([]string(nil), m.codes...)
	if m.message != "" {
		parts = append(parts, m.message)
	}
	text := strings.Join(parts, ": ")
	if len(m.details) > 0 {
		text += " (" + strings.Join(m.details, ", ") + ")"
	}
	return strings.TrimSpace(text)
}

// forPeople is the message, with the code when that says more than a number.
func (m serverMessage) forPeople() string {
	if m.message == "" {
		return m.text()
	}
	for _, code := range m.codes {
		if strings.ContainsFunc(code, func(r rune) bool { return r > '9' }) && !strings.Contains(m.message, code) {
			return fmt.Sprintf("%s (%s)", m.message, code)
		}
	}
	return m.message
}

// readServerMessage finds the message in the forms that servers use. It returns nothing when
// the body is JSON in another form.
func readServerMessage(value any, depth int) serverMessage {
	if depth > 5 {
		return serverMessage{}
	}
	switch value := value.(type) {
	case string:
		// Some servers pass on the JSON of another one as text.
		var inner any
		if text := strings.TrimSpace(value); strings.HasPrefix(text, "{") && json.Unmarshal([]byte(text), &inner) == nil {
			if found := readServerMessage(inner, depth+1); found.text() != "" {
				return found
			}
		}
		return serverMessage{message: strings.TrimSpace(value)}
	case []any:
		var all serverMessage
		var messages []string
		for _, item := range value[:min(len(value), 10)] {
			found := readServerMessage(item, depth+1)
			if found.message != "" {
				messages = append(messages, found.message)
			}
			all.codes, all.details = append(all.codes, found.codes...), append(all.details, found.details...)
		}
		all.message = strings.Join(messages, "; ")
		return all
	case map[string]any:
		return readErrorObject(value, depth)
	}
	return serverMessage{}
}

// withLowerNames makes "Message" and "message" the same. When an object has both, the one in
// small letters counts, unless it is empty.
func withLowerNames(object map[string]any) map[string]any {
	lower := make(map[string]any, len(object))
	for _, name := range slices.Sorted(maps.Keys(object)) { // capital letters come first
		if value := object[name]; value != nil && value != "" {
			lower[strings.ToLower(name)] = value
		}
	}
	return lower
}

func readErrorObject(object map[string]any, depth int) serverMessage {
	object = withLowerNames(object)
	var found serverMessage
	for _, name := range []string{"error", "message", "msg", "error_msg", "detail", "error_description", "errors"} {
		if object[name] == nil {
			continue
		}
		inner := readServerMessage(object[name], depth+1)
		if found.message == "" {
			found.message = inner.message
		}
		found.codes, found.details = append(found.codes, inner.codes...), append(found.details, inner.details...)
		if found.message != "" && name != "error" {
			break
		}
	}
	for _, name := range []string{"code", "error_code", "status"} {
		switch code := object[name].(type) {
		case string:
			if code != "" {
				found.codes = append(found.codes, code)
			}
		case float64:
			found.codes = append(found.codes, fmt.Sprintf("%.0f", code))
		}
	}
	for _, name := range []string{"type", "param"} {
		if detail, _ := object[name].(string); detail != "" {
			found.details = append(found.details, detail)
		}
	}
	// The place of a wrong setting, from servers that are written with FastAPI.
	if place, ok := object["loc"].([]any); ok {
		names := make([]string, 0, len(place))
		for _, part := range place {
			names = append(names, fmt.Sprint(part))
		}
		found.message = strings.Join(names, ".") + ": " + found.message
	}
	// OpenRouter only says "Provider returned error" and has the reason here.
	if metadata, ok := object["metadata"].(map[string]any); ok && metadata["raw"] != nil {
		raw := readServerMessage(metadata["raw"], depth+1)
		if raw.message != "" {
			found.message = strings.TrimPrefix(found.message+": "+raw.message, ": ")
		}
		found.codes, found.details = append(found.codes, raw.codes...), append(found.details, raw.details...)
	}
	return found
}

// setBody takes the message of the server out of the body of its answer.
func (e *HTTPError) setBody(body []byte, hide func(string) string) {
	complete := len(body) < maxErrorBody
	body = bytes.ToValidUTF8(bytes.TrimSpace(body), nil)
	e.hasText = true
	var value any
	switch err := json.Unmarshal(body, &value); {
	case err == nil:
		found := readServerMessage(value, 0)
		for _, code := range found.codes {
			if number, err := strconv.Atoi(code); err == nil && number >= 300 && number < 600 {
				e.code = number
				break
			}
		}
		e.text = hide(found.text())
		if e.text != "" {
			e.BodyPreview = preview(hide(found.forPeople()), maxErrorPreview)
			return
		}
	case complete || !bytes.HasPrefix(body, []byte("{")) && !bytes.HasPrefix(body, []byte("[")):
		e.text = cut(hide(string(body)), maxPlainError)
	}
	// Either JSON without a message, or it was too long to be read to its end. People can
	// look at it, but it may be a copy of the request.
	e.BodyPreview = preview(hide(string(body)), maxErrorPreview)
}

// Text is the whole message of the server and its code, for finding out what is wrong. It can
// be empty.
func (e *HTTPError) Text() string {
	if !e.hasText {
		return e.BodyPreview
	}
	return e.text
}

// cut keeps the first letters of a text and never a part of a letter.
func cut(text string, letters int) string {
	if len(text) <= letters {
		return text
	}
	for i := range text {
		if letters == 0 {
			return text[:i]
		}
		letters--
	}
	return text
}

func preview(text string, letters int) string {
	if text == "" {
		return "<empty>"
	}
	if short := cut(text, letters); short != text {
		return short + "..."
	}
	return text
}

// hideSecrets returns a function that takes the keys of a request out of a text. A server can
// repeat what was sent to it.
func hideSecrets(req *http.Request) func(string) string {
	var pairs []string
	hide := func(secret string) {
		if len(secret) >= 6 {
			pairs = append(pairs, secret, "[hidden]")
		}
	}
	for req != nil {
		for name, values := range req.Header {
			name = strings.ToLower(name)
			if !strings.Contains(name, "auth") && !strings.Contains(name, "key") && !strings.Contains(name, "token") &&
				!strings.Contains(name, "secret") && !strings.Contains(name, "cookie") {
				continue
			}
			for _, value := range values {
				if _, key, ok := strings.Cut(value, " "); ok { // "Bearer <key>"
					hide(strings.TrimSpace(key))
				}
				hide(value)
			}
		}
		if req.URL != nil {
			hide(req.URL.Query().Get("key"))
		}
		if req.Response == nil {
			break
		}
		req = req.Response.Request // the one that was redirected
	}
	return strings.NewReplacer(pairs...).Replace
}

// NewStreamError is an error that a server sends inside of an answer that began well. The
// status is 0 when the server gives none.
func NewStreamError(status int, raw []byte, req *http.Request) *HTTPError {
	e := &HTTPError{StatusCode: status, inStream: status == 0}
	e.setBody(raw, hideSecrets(req))
	return e
}

// statusError is an error with the status of the answer, which its text may not have.
type statusError struct {
	error
	status int
}

func (e statusError) HTTPStatusCode() int { return e.status }
func (e statusError) Unwrap() error       { return e.error }

// WithStatus keeps the status of an answer with an error that has a text of its own.
func WithStatus(status int, err error) error { return statusError{err, status} }

func readErrorBody(resp *http.Response) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil && len(body) == 0 {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	return body, nil
}

// trimToLetter takes an incomplete letter off the end.
func trimToLetter(text []byte) []byte {
	for n := 0; n < utf8.UTFMax && len(text) > 0; n++ {
		if r, size := utf8.DecodeLastRune(text); r != utf8.RuneError || size > 1 {
			break
		}
		text = text[:len(text)-1]
	}
	return text
}
