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
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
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
	if text := textOf(last["content"]); strings.Contains(text, "please fail") {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":{"message":"cannot answer %s"}}`, text)
		return
	}
	answer := map[string]any{"role": "assistant", "content": "ANSWER"}
	if strings.Contains(textOf(last["content"]), summaryHeadings) {
		answer["content"] = "## Done so far\nSUMMARYTEXT"
	}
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
		calling := callPattern.MatchString(text)
		for _, request := range requests[before:] {
			messages := request["messages"].([]any)
			calling = calling && messages[len(messages)-1].(map[string]any)["role"] != "tool"
		}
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
// compact summarizes the chat as /compact does and returns the requests for that.
func (f *requestTest) compact(t *testing.T) []map[string]any {
	t.Helper()
	before := len(f.requests())
	key := f.sessionKey(t)
	opts := processOptions{Dispatch: DispatchRequest{SessionKey: key}}
	normalizeProcessOptionsInPlace(&opts)
	if _, _, err := f.al.compactChat(context.Background(), f.al.agentForSession(key), opts, ""); err != nil {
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

	summary := f.compact(t)
	if len(summary) == 0 {
		t.Fatal("nothing was summarized")
	}
	f.expectClean(t, "summary", summary, "base64", image[100:140])
	if !strings.Contains(userTexts(summary[0]), "PELICAN") {
		t.Error("the summary does not know the question about the image")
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
	all = append(all, f.compact(t)...)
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

var wrappers = []string{"[tool_use:", "[tool_result for", "base64"}

const readNote = `call: read_file {"path":"note.txt"}`

func messagesWithRole(request map[string]any, role string) []map[string]any {
	var found []map[string]any
	for _, item := range request["messages"].([]any) {
		if msg := item.(map[string]any); msg["role"] == role {
			found = append(found, msg)
		}
	}
	return found
}

func TestToolCallsGoBackAsTheModelWroteThem(t *testing.T) {
	f := newRequestTest(t)
	first := f.ask(t, readNote, nil)
	result := messagesWithRole(first[len(first)-1], "tool")[0]["content"]
	if !strings.Contains(textOf(result), "FILECONTENT") {
		t.Fatalf("the tool said %q", result)
	}
	expect := func(when string, request map[string]any) {
		t.Helper()
		call, answer := messagesWithRole(request, "assistant")[0], messagesWithRole(request, "tool")[0]
		if call["content"] != beforeToolText {
			t.Errorf("%s: the model wrote %q", when, call["content"])
		}
		function := call["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)
		if function["name"] != "read_file" || function["arguments"] != `{"path":"note.txt"}` {
			t.Errorf("%s: call = %v", when, function)
		}
		if answer["content"] != result {
			t.Errorf("%s: result = %q, want %q", when, answer["content"], result)
		}
		if expectPairs(t, when, request) == 0 {
			t.Errorf("%s: no tool call", when)
		}
		f.expectClean(t, when, []map[string]any{request}, wrappers...)
	}
	expect("next turn", f.ask(t, "and now?", nil)[0])
	expect("regenerate", f.ask(t, "and now?", map[string]string{"regenerate": "true"})[0])

	// The search still knows the name, the arguments, the sentence and the result.
	for _, word := range []string{"read_file", "note.txt", beforeToolText, "FILECONTENT"} {
		results, err := f.al.contextManager.(*seahorseContextManager).engine.GetRetrieval().
			Grep(context.Background(), seahorse.GrepInput{Pattern: word})
		if err != nil || len(results.Messages) == 0 {
			t.Errorf("%s is not found: %v", word, err)
		}
	}
	search := f.ask(t, `call: short_grep {"pattern":"FILECONTENT"}`, nil)
	expand := f.ask(t, `call: short_expand {"message_ids":["1","2","3","4","5","6"]}`, nil)
	all := append(append(search, expand...), f.compact(t)...)
	f.expectClean(t, "search, expand and summary", all, wrappers...)
	if summary := fmt.Sprint(all[len(all)-1]); !strings.Contains(summary, "read_file") || !strings.Contains(summary, "FILECONTENT") {
		t.Error("the summary does not know the tool call")
	}
}

// The database of an older version words a tool call differently. The model reads what the
// session has, and the database only for the search.
func TestToolCallsOfOldRecords(t *testing.T) {
	f := newRequestTest(t)
	f.ask(t, readNote, nil)
	db := f.database(t)
	for _, change := range []string{
		`UPDATE message_parts SET text = '' WHERE type = 'tool_use'`,
		`UPDATE messages SET content = (SELECT '[tool_use: ' || name || ', args: ' || arguments || ']' FROM message_parts p
			WHERE p.message_id = messages.message_id) WHERE message_id IN (SELECT message_id FROM message_parts WHERE type = 'tool_use')`,
		`UPDATE messages SET content = (SELECT '[tool_result for ' || tool_call_id || ': ' || text || ']' FROM message_parts p
			WHERE p.message_id = messages.message_id) WHERE message_id IN (SELECT message_id FROM message_parts WHERE type = 'tool_result')`,
	} {
		if result, err := db.Exec(change); err != nil {
			t.Fatal(err)
		} else if changed, _ := result.RowsAffected(); changed != 1 {
			t.Fatalf("%d records changed", changed)
		}
	}
	next := f.ask(t, "and now?", nil)[0]
	if content := messagesWithRole(next, "assistant")[0]["content"]; content != beforeToolText {
		t.Errorf("the content of the old call is %q", content)
	}
	if content := textOf(messagesWithRole(next, "tool")[0]["content"]); !strings.Contains(content, "FILECONTENT") {
		t.Errorf("result = %q", content)
	}
	expectPairs(t, "old records", next)
	all := append([]map[string]any{next}, f.ask(t, `call: short_grep {"pattern":"FILECONTENT"}`, nil)...)
	all = append(all, f.ask(t, `call: short_expand {"message_ids":["1","2","3"]}`, nil)...)
	all = append(all, f.compact(t)...)
	f.expectClean(t, "old records", all, wrappers...)

	// The session file is the same chat: nothing is rebuilt.
	key := f.sessionKey(t)
	history := f.al.GetRegistry().GetDefaultAgent().Sessions.GetHistory(key)
	if err := f.al.contextManager.(historyReconciler).ReconcileHistory(context.Background(), key, history); err != nil {
		t.Fatal(err)
	}
	var old int
	if err := db.QueryRow(`SELECT COUNT(*) FROM messages WHERE content LIKE '[tool_%'`).Scan(&old); err != nil || old != 2 {
		t.Errorf("%d old records are left, want 2 (%v)", old, err)
	}
}

func TestStoredTokensMatchWhatTheModelGets(t *testing.T) {
	f := newRequestTest(t)
	f.ask(t, imageQuestion, nil, randomImage(50_000))
	f.ask(t, readNote+"\n"+readNote, nil)
	f.ask(t, "and now?", nil)
	got, err := f.al.contextManager.Assemble(context.Background(), &AssembleRequest{
		SessionKey: f.sessionKey(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, msg := range got.History {
		want += EstimateMessageTokens(msg)
	}
	var stored int
	if err := f.database(t).QueryRow(`SELECT SUM(token_count) FROM context_items`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != want || len(got.History) != 9 {
		t.Errorf("stored = %d tokens, the model gets %d messages with %d", stored, len(got.History), want)
	}
}

func TestToolCallsKeepTheirResultsWhenTheContextIsCut(t *testing.T) {
	f := newRequestTest(t)
	for range 20 {
		f.ask(t, readNote+"\n"+readNote, nil)
	}
	key := f.sessionKey(t)
	agent := f.al.GetRegistry().GetDefaultAgent()
	check := func(when string) {
		t.Helper()
		request := f.ask(t, "and now?", nil)[0]
		if expectPairs(t, when, request) == 0 {
			t.Errorf("%s: no tool call is left", when)
		}
		f.expectClean(t, when, []map[string]any{request}, wrappers...)
		// The answer to the last question is written again.
		request = f.ask(t, "and now?", map[string]string{"regenerate": "true"})[0]
		expectPairs(t, when+", regenerated", request)
		f.expectClean(t, when+", regenerated", []map[string]any{request}, wrappers...)
	}
	check("whole history")
	// Every possible place for the cut.
	history := agent.Sessions.GetHistory(key)
	places := map[int]bool{}
	for window := 3000; window < 60000; window += 370 {
		small := *agent
		small.ContextWindow, small.MaxTokens = window, 1000
		job := &compactionJob{
			ts: &turnState{agent: &small}, history: history, turnStart: len(history), room: small.contextRoom(),
		}
		chosen := job.choose()
		places[len(chosen)] = true
		var rest []providers.Message
		for i, msg := range history {
			if !slices.Contains(chosen, i) {
				rest = append(rest, msg)
			}
		}
		if sent := sanitizeHistoryForProvider(rest); len(sent) != len(rest) || len(rest) == 0 || rest[0].Role != "user" {
			t.Fatalf("window %d: %d messages stay, but %d can be sent", window, len(rest), len(sent))
		}
	}
	if len(places) < 2 {
		t.Errorf("the cut is always at %v", places)
	}
	f.compact(t)
	var summaries int
	if err := f.database(t).QueryRow(`SELECT COUNT(*) FROM summaries`).Scan(&summaries); err != nil || summaries == 0 {
		t.Fatalf("%d summaries, %v", summaries, err)
	}
	check("after a summary")
}

type silentStreamer struct{}

func (silentStreamer) Update(context.Context, string) error   { return nil }
func (silentStreamer) Finalize(context.Context, string) error { return nil }
func (silentStreamer) Cancel(context.Context)                 {}

type silentStreams struct{}

func (silentStreams) GetStreamer(context.Context, string, string, string) (bus.Streamer, bool) {
	return silentStreamer{}, true
}

// A provider can repeat the question in its error. The log must not get it from an incognito
// chat, neither directly nor through the runtime events.
func TestIncognitoErrorsAreNotLogged(t *testing.T) {
	for _, incognito := range []bool{true, false} {
		t.Run(fmt.Sprint(incognito), func(t *testing.T) {
			f := newRequestTest(t)
			f.al.bus.(*bus.MessageBus).SetStreamDelegate(silentStreams{})
			if err := logger.EnableFileLogging(filepath.Join(f.home, "gateway.log")); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(logger.DisableFileLogging)
			raw := map[string]string{}
			if incognito {
				raw["incognito"] = "true"
			}
			f.ask(t, "please fail "+secretQuestion, raw)
			if len(f.requests()) < 2 {
				t.Errorf("incognito = %v: the stream was not tried first", incognito)
			}
			waitUntil(t, "the event of the error is not logged", func() bool {
				return len(filesContaining(t, f.home, "agent.error")) > 0
			})
			if found := filesContainingSecrets(t, f.home); (len(found) == 0) != incognito {
				t.Errorf("incognito = %v: the question is in %v", incognito, found)
			}
		})
	}
}
