package agent

import (
	"encoding/json"
	"strings"
	"sync/atomic"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

// outsideState knows whether the model has read text from the internet or an attached file
// in a chat. Someone else may have written that text, so changes are asked for from then on.
//
// It stays true for the whole chat, also after a summary and a restart. Files of the
// workspace and the output of ordinary commands do not count: every programming task
// would ask otherwise.
type outsideState struct {
	seenHere   atomic.Bool
	sessions   session.SessionStore
	sessionKey string
}

func newOutsideState(ts *turnState) *outsideState {
	state := &outsideState{}
	if ts.agent != nil && !ts.opts.NoHistory {
		state.sessions, state.sessionKey = ts.agent.Sessions, ts.sessionKey
	}
	return state
}

func (s *outsideState) store() session.OutsideContentStore {
	store, _ := s.sessions.(session.OutsideContentStore)
	return store
}

// seen asks the session every time: a sub-agent of an earlier answer may have read
// something in the meantime.
func (s *outsideState) seen() bool {
	if s == nil {
		return true
	}
	if s.seenHere.Load() {
		return true
	}
	if store := s.store(); store != nil {
		if seen, _ := store.SessionOutsideContent(s.sessionKey); seen {
			s.seenHere.Store(true)
		}
	}
	return s.seenHere.Load()
}

func (s *outsideState) mark() {
	if s == nil || s.seen() {
		return
	}
	s.seenHere.Store(true)
	s.save(true)
}

func (s *outsideState) save(seen bool) {
	store := s.store()
	if store == nil {
		return
	}
	if err := store.SetSessionOutsideContent(s.sessionKey, seen); err != nil {
		logger.WarnCF("agent", "Could not store that a chat has text from outside",
			map[string]any{"error": err.Error()})
	}
}

// checkHistory decides once for a chat from an older version. What a summary replaced can
// no longer be checked, so such a chat counts as one with text from outside.
func (s *outsideState) checkHistory() {
	store := s.store()
	if store == nil {
		return
	}
	if _, known := store.SessionOutsideContent(s.sessionKey); known {
		return
	}
	history := s.sessions.GetHistory(s.sessionKey)
	seen := strings.TrimSpace(s.sessions.GetSummary(s.sessionKey)) != "" || historyHasOutsideContent(history)
	s.save(seen)
}

func historyHasOutsideContent(history []providers.Message) bool {
	for _, msg := range history {
		if msg.Role == "user" && (len(msg.Media) > 0 || outside.HasTextFromOthers(msg.Content)) {
			return true
		}
		for _, call := range msg.ToolCalls {
			name, args := call.Name, call.Arguments
			if call.Function != nil {
				name, args = call.Function.Name, nil
				_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
			}
			if toolBringsOutsideContent(name, args) {
				return true
			}
		}
	}
	return false
}

// toolBringsOutsideContent reports whether the result of a call has text from the internet
// or from an MCP server.
func toolBringsOutsideContent(name string, args map[string]any) bool {
	switch name {
	case "web_search", "web_fetch", "browser", "find_skills":
		return true
	case "exec":
		for _, key := range []string{"command", "data"} {
			if text, _ := args[key].(string); permission.ReadsNetwork(text) {
				return true
			}
		}
		return false
	}
	return strings.HasPrefix(name, "mcp_")
}

// messageBringsOutsideContent reports whether a message of the user has a file. A voice
// message is what the user said.
func (al *AgentLoop) messageBringsOutsideContent(content string, media []string) bool {
	if outside.HasTextFromOthers(content) {
		return true
	}
	for _, ref := range media {
		if al.mediaStore != nil {
			if _, meta, err := al.mediaStore.ResolveWithMeta(ref); err == nil &&
				strings.HasPrefix(meta.ContentType, "audio/") {
				continue
			}
		}
		if !strings.HasPrefix(ref, "data:audio/") {
			return true
		}
	}
	return false
}
