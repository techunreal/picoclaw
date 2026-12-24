//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/seahorse"
)

// modelServer is an OpenAI-compatible model that keeps the whole body of every request.
// "call: <tool> <json>" makes it write a sentence and call the tool.
type modelServer struct {
	mu     sync.Mutex
	bodies []map[string]any
	calls  int
}

const beforeToolText = "SENTENCEBEFORETOOL"

var callPattern = regexp.MustCompile(`(?m)^call: (\w+) (\{.*\})$`)

func textOf(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	var all []string
	parts, _ := content.([]any)
	for _, part := range parts {
		if text, ok := part.(map[string]any)["text"].(string); ok {
			all = append(all, text)
		}
	}
	return strings.Join(all, "\n")
}

func (s *modelServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies = append(s.bodies, body)
	messages, _ := body["messages"].([]any)
	last, _ := messages[len(messages)-1].(map[string]any)
	answer := map[string]any{"role": "assistant", "content": "ANSWER"}
	reason := "stop"
	if last["role"] == "user" {
		var calls []any
		for _, call := range callPattern.FindAllStringSubmatch(textOf(last["content"]), -1) {
			s.calls++
			calls = append(calls, map[string]any{
				"id": fmt.Sprintf("call_%d", s.calls), "type": "function",
				"function": map[string]any{"name": call[1], "arguments": call[2]},
			})
		}
		if len(calls) > 0 {
			answer["content"], answer["tool_calls"], reason = beforeToolText, calls, "tool_calls"
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"index": 0, "finish_reason": reason, "message": answer}},
	})
}

type requestTest struct {
	*forgetTest
	server *modelServer
	typed  []string
}

func newRequestTest(t *testing.T) *requestTest {
	t.Helper()
	server := &modelServer{}
	web := httptest.NewServer(server)
	t.Cleanup(web.Close)
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	writeTestFile(t, filepath.Join(workspace, "note.txt"), "FILECONTENT")
	cfg := config.DefaultConfig()
	cfg.Session.Dimensions = []string{"chat"}
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Agents.Defaults.ModelName = "test-model"
	cfg.Agents.Defaults.ContextManager = "seahorse"
	f := &requestTest{
		forgetTest: startForgetTest(t, home, cfg, providers.NewHTTPProvider("key", web.URL, "")),
		server:     server,
	}
	return f
}

func (f *requestTest) requests() []map[string]any {
	f.server.mu.Lock()
	defer f.server.mu.Unlock()
	return append([]map[string]any(nil), f.server.bodies...)
}

// ask sends a message and returns the requests that it caused.
func (f *requestTest) ask(t *testing.T, text string, raw map[string]string, media ...string) []map[string]any {
	t.Helper()
	before := len(f.requests())
	f.typed = append(f.typed, text)
	if err := f.al.bus.PublishInbound(context.Background(), bus.InboundMessage{
		Context: bus.InboundContext{
			Channel: "pico", ChatID: "pico:chat", ChatType: "direct", SenderID: "pico:chat", Raw: raw,
		},
		Content: text, Media: media,
	}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "no answer to "+text, func() bool {
		requests := f.requests()
		if len(requests) == before {
			return false
		}
		messages := requests[len(requests)-1]["messages"].([]any)
		calling := callPattern.MatchString(text) && messages[len(messages)-1].(map[string]any)["role"] == "user"
		idle := true
		f.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
		return idle && !calling
	})
	return f.requests()[before:]
}

// expectClean looks at whole requests. The words may only be in what the user typed and in
// the field of an image.
func (f *requestTest) expectClean(t *testing.T, when string, requests []map[string]any, words ...string) {
	t.Helper()
	for _, request := range requests {
		var clean func(value any) any
		clean = func(value any) any {
			switch value := value.(type) {
			case map[string]any:
				copied := map[string]any{}
				for key, item := range value {
					if key != "image_url" {
						copied[key] = clean(item)
					}
				}
				return copied
			case []any:
				copied := make([]any, len(value))
				for i, item := range value {
					copied[i] = clean(item)
				}
				return copied
			case string:
				for _, typed := range f.typed {
					value = strings.ReplaceAll(value, typed, "")
				}
				return value
			}
			return value
		}
		data, _ := json.Marshal(clean(request))
		for _, word := range words {
			if at := strings.Index(string(data), word); at >= 0 {
				t.Errorf("%s: the request contains %q: %s", when, word, data[max(0, at-60):min(len(data), at+100)])
			}
		}
	}
}

// expectPairs checks that every tool call has its result right behind it, and the other
// way round. It returns the number of calls.
func expectPairs(t *testing.T, when string, request map[string]any) int {
	t.Helper()
	open := map[string]bool{}
	count := 0
	for _, item := range request["messages"].([]any) {
		msg := item.(map[string]any)
		if msg["role"] == "tool" {
			id, _ := msg["tool_call_id"].(string)
			if !open[id] {
				t.Errorf("%s: result %q has no call", when, id)
			}
			delete(open, id)
			continue
		}
		if len(open) > 0 {
			t.Errorf("%s: calls without a result: %v", when, open)
		}
		open = map[string]bool{}
		calls, _ := msg["tool_calls"].([]any)
		for _, call := range calls {
			open[call.(map[string]any)["id"].(string)] = true
			count++
		}
	}
	if len(open) > 0 {
		t.Errorf("%s: calls without a result at the end: %v", when, open)
	}
	return count
}

func imagesOf(request map[string]any) []string {
	var urls []string
	for _, item := range request["messages"].([]any) {
		parts, _ := item.(map[string]any)["content"].([]any)
		for _, part := range parts {
			if image, ok := part.(map[string]any)["image_url"].(map[string]any); ok {
				urls = append(urls, image["url"].(string))
			}
		}
	}
	return urls
}

func userTexts(request map[string]any) string {
	var all []string
	for _, item := range request["messages"].([]any) {
		if msg := item.(map[string]any); msg["role"] == "user" {
			all = append(all, textOf(msg["content"]))
		}
	}
	return strings.Join(all, "\n")
}

func (f *requestTest) sessionKey(t *testing.T) string {
	t.Helper()
	chat := f.chat("chat")
	if len(chat) != 1 {
		t.Fatalf("the chat has %d sessions", len(chat))
	}
	return chat[0].Meta.Key
}

// compact summarizes the whole chat and returns the requests for that.
func (f *requestTest) compact(t *testing.T, budget int) []map[string]any {
	t.Helper()
	before := len(f.requests())
	if err := f.al.contextManager.Compact(context.Background(), &CompactRequest{
		SessionKey: f.sessionKey(t), Reason: ContextCompressReasonRetry, Budget: budget,
	}); err != nil {
		t.Fatal(err)
	}
	return f.requests()[before:]
}

func (f *requestTest) database(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.home, "workspace", "sessions", seahorse.DatabaseFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

const imageQuestion = "what is in this PELICAN photo"

func randomImage(size int) string {
	data := make([]byte, size)
	_, _ = rand.Read(data)
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
}

func TestImageDataIsOnlyInTheImageField(t *testing.T) {
	f := newRequestTest(t)
	image := randomImage(150_000)
	expectImage := func(when string, request map[string]any) {
		t.Helper()
		if images := imagesOf(request); len(images) != 1 || images[0] != image {
			t.Errorf("%s: the model gets %d images, want the one of the user", when, len(images))
		}
		if !strings.Contains(userTexts(request), imageQuestion) {
			t.Errorf("%s: the question is missing: %.200q", when, userTexts(request))
		}
		f.expectClean(t, when, []map[string]any{request}, "base64", image[100:140])
	}

	expectImage("first turn", f.ask(t, imageQuestion, nil, image)[0])
	expectImage("regenerate", f.ask(t, imageQuestion, map[string]string{"regenerate": "true"}, image)[0])
	expectImage("next turn", f.ask(t, "and now?", nil)[0])

	db := f.database(t)
	var id int
	if err := db.QueryRow(`SELECT message_id FROM message_parts WHERE type = 'media'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{
		`call: short_grep {"pattern":"PELICAN"}`, `call: short_grep {"pattern":"%image%"}`,
		fmt.Sprintf(`call: short_expand {"message_ids":["%d"]}`, id),
	} {
		requests := f.ask(t, call, nil)
		last := requests[len(requests)-1]
		expectImage(call, last)
		messages := last["messages"].([]any)
		result := textOf(messages[len(messages)-1].(map[string]any)["content"])
		if !strings.Contains(result, imageQuestion) || strings.Contains(call, "expand") && !strings.Contains(result, "[image: image/jpeg, 146 KB]") {
			t.Errorf("%s: result = %.300s", call, result)
		}
	}

	// The index gets the text and a note, and the image is stored once.
	var content string
	var copies int
	if err := db.QueryRow(`SELECT content FROM messages_fts WHERE message_id = ?`, id).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if want := imageQuestion + "\n[image: image/jpeg, 146 KB]"; content != want {
		t.Errorf("index = %.200q, want %q", content, want)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM message_parts WHERE media_uri LIKE 'data:%'`).Scan(&copies); err != nil || copies != 1 {
		t.Errorf("the image is stored %d times, %v", copies, err)
	}

	summary := f.compact(t, 100)
	if len(summary) == 0 {
		t.Fatal("nothing was summarized")
	}
	f.expectClean(t, "summary", summary, "base64", image[100:140])
	if all := fmt.Sprint(summary); !strings.Contains(all, "PELICAN") || !strings.Contains(all, "[image: image/jpeg, 146 KB]") {
		t.Error("the summary does not know the image")
	}
}

// Records of older versions have the data in their text and miss the question. They are not
// changed, but the data does not get out.
func TestImageDataOfOldRecordsStaysInside(t *testing.T) {
	f := newRequestTest(t)
	image := randomImage(150_000)
	f.ask(t, imageQuestion, nil, image)
	db := f.database(t)
	old := "[media: " + image + " ()]"
	for _, change := range []string{
		`UPDATE messages SET content = ? WHERE message_id = (SELECT message_id FROM message_parts WHERE type = 'media')`,
	} {
		if _, err := db.Exec(change, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE message_parts SET text = '' WHERE type = 'media'`); err != nil {
		t.Fatal(err)
	}

	next := f.ask(t, "and now?", nil)[0]
	if images := imagesOf(next); len(images) != 1 || images[0] != image {
		t.Errorf("the model gets %d images", len(images))
	}
	all := []map[string]any{next}
	all = append(all, f.ask(t, `call: short_grep {"pattern":"%media%"}`, nil)...)
	all = append(all, f.ask(t, `call: short_expand {"message_ids":["1"]}`, nil)...)
	for range 4 {
		all = append(all, f.ask(t, "more", nil)...)
	}
	all = append(all, f.compact(t, 100)...)
	f.expectClean(t, "old record", all, "base64", image[100:140])

	var content string
	if err := db.QueryRow(`SELECT content FROM messages WHERE message_id = 1`).Scan(&content); err != nil || content != old {
		t.Errorf("the old record was changed: %.80q, %v", content, err)
	}
	// Reading the session file again takes the old record for the same message.
	key := f.sessionKey(t)
	history := f.al.GetRegistry().GetDefaultAgent().Sessions.GetHistory(key)
	if err := f.al.contextManager.(historyReconciler).ReconcileHistory(context.Background(), key, history); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT content FROM messages WHERE message_id = 1`).Scan(&content); err != nil || content != old {
		t.Errorf("the chat was rebuilt: %.80q, %v", content, err)
	}
}
