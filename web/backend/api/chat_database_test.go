package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/seahorse"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

func (e *deletionEnv) orphans() sessionpurge.Orphans {
	e.t.Helper()
	rec := e.request(http.MethodGet, "/api/backup/chat-database", "")
	var found sessionpurge.Orphans
	if err := json.Unmarshal(rec.Body.Bytes(), &found); err != nil || rec.Code != http.StatusOK {
		e.t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return found
}

func (e *deletionEnv) databaseKeys() map[string]int {
	e.t.Helper()
	stats, err := seahorse.ReadStats(context.Background(), filepath.Join(e.sessionsDir("main"), seahorse.DatabaseFile))
	if err != nil {
		e.t.Fatal(err)
	}
	return stats.Messages
}

// Every way in which a chat that still exists can be stored. None may count as orphaned.
func (e *deletionEnv) addLivingChats() []string {
	e.t.Helper()
	living := []string{
		e.addChat("main", "main", "alive"),
		e.addChat("research", "research", "alive"),
	}
	add := func(key string) { living = append(living, key) }

	// An agent folder that is on disk but no longer in the config.
	add(e.addChat("forgotten", "forgotten", "alive"))
	// A chat without metadata, and one in the format before JSONL.
	add("agent:main:telegram:direct:123/45")
	e.addSession("main", living[len(living)-1], nil, "alive")
	if err := os.Remove(filepath.Join(e.sessionsDir("main"), "agent_main_telegram_direct_123_45.meta.json")); err != nil {
		e.t.Fatal(err)
	}
	add("agent:main:discord:direct:9")
	writeTestFile(e.t, filepath.Join(e.sessionsDir("main"), "agent_main_discord_direct_9.json"),
		`{"key":"agent:main:discord:direct:9","messages":[{"role":"user","content":"alive"}]}`)
	e.addToDatabase(living[len(living)-1], "alive")
	// The database knows a chat by an older name.
	add("agent:main:slack:direct:u1")
	key := chatKey("main", "slack")
	store, err := memory.NewJSONLStore(e.sessionsDir("main"))
	if err != nil {
		e.t.Fatal(err)
	}
	scope, _ := json.Marshal(session.SessionScope{AgentID: "main", Channel: "slack"})
	_ = store.AddFullMessage(context.Background(), key, providers.Message{Role: "user", Content: "alive"})
	_ = store.UpsertSessionMeta(context.Background(), key, scope, []string{"agent:main:main", living[len(living)-1]})
	e.addToDatabase(living[len(living)-1], "alive")
	// The shared main session.
	add("agent:main:main")
	e.addToDatabase("agent:main:main", "alive")
	return living
}

func TestCleanChatDatabaseDeletesOnlyOrphans(t *testing.T) {
	e := newDeletionEnv(t)
	living := e.addLivingChats()
	for _, key := range []string{chatKey("main", "old"), chatKey("gone-agent", "old"), "agent:cron-1-abc"} {
		e.addToDatabase(key, deletedWord+strings.Repeat(" filler", 3000))
	}

	found := e.orphans()
	if found.Chats != 3 || found.Messages != 3 || found.Kept != len(living) || len(found.Problems) != 0 {
		t.Fatalf("found = %+v, want 3 orphans and %d kept", found, len(living))
	}
	if len(e.databaseKeys()) != len(living)+3 {
		t.Fatal("looking for orphans deleted something")
	}

	for body, status := range map[string]int{
		``: http.StatusBadRequest, `{}`: http.StatusBadRequest, `{"chats":2}`: http.StatusConflict,
	} {
		if rec := e.request(http.MethodPost, "/api/backup/chat-database/clean", body); rec.Code != status {
			t.Errorf("clean with %q = %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(e.databaseKeys()) != len(living)+3 {
		t.Fatal("something was deleted without agreement")
	}

	rec := e.request(http.MethodPost, "/api/backup/chat-database/clean", `{"chats":3}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clean = %d %s", rec.Code, rec.Body)
	}
	keys := e.databaseKeys()
	for _, key := range living {
		if keys[key] != 1 {
			t.Errorf("the living chat %s has %d messages, want 1", key, keys[key])
		}
	}
	if len(keys) != len(living) {
		t.Errorf("left = %v", keys)
	}
	if left := e.filesWith(deletedWord); len(left) > 0 {
		t.Errorf("orphaned text is still in %v", left)
	}
	if after := e.orphans(); after.Chats != 0 || after.FreeBytes != 0 || after.Bytes >= found.Bytes {
		t.Errorf("after = %+v, before = %+v", after, found)
	}
}

func TestCleanChatDatabaseStopsWhenItIsNotSure(t *testing.T) {
	for name, breakIt := range map[string]func(e *deletionEnv){
		"unreadable metadata": func(e *deletionEnv) {
			writeTestFile(e.t, filepath.Join(e.sessionsDir("research"), "broken.meta.json"), "{")
		},
		"missing agent folder": func(e *deletionEnv) {
			cfg, err := config.LoadConfig(e.configPath)
			if err != nil {
				e.t.Fatal(err)
			}
			cfg.Agents.List = append(cfg.Agents.List, config.AgentConfig{
				ID: "usb", Workspace: filepath.Join(e.home, "not-connected"),
			})
			if err := config.SaveConfig(e.configPath, cfg); err != nil {
				e.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDeletionEnv(t)
			e.addChat("research", "kept", "alive")
			e.addChat("main", "kept", "alive")
			e.addToDatabase("maybe", "maybe alive")
			breakIt(e)
			if found := e.orphans(); len(found.Problems) == 0 {
				t.Error("the page does not say what is wrong")
			}
			rec := e.request(http.MethodPost, "/api/backup/chat-database/clean", `{"chats":9}`)
			if rec.Code != http.StatusConflict {
				t.Errorf("clean = %d %s", rec.Code, rec.Body)
			}
			if e.databaseKeys()["maybe"] != 1 {
				t.Error("an uncertain record was deleted")
			}
		})
	}
}
