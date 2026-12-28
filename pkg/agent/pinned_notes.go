package agent

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
)

// pinnedNotes keeps the daily notes of a chat as they were when it began. With automatic
// notes every answer in any chat adds a line, and the notes come before the history: the
// model would have to read every chat again from there. A chat gets the new notes when its
// history is summarized, on a new day, and when text in them was changed or removed.
type pinnedNotes struct {
	mu    sync.Mutex
	chats map[string]notesOfDay // by session key
	now   func() time.Time      // replaced in tests
}

type notesOfDay struct {
	day   string
	files map[string]string // by path, also of files that did not exist
	text  string
}

func newPinnedNotes() *pinnedNotes {
	return &pinnedNotes{chats: make(map[string]notesOfDay), now: time.Now}
}

// read returns the daily notes for a chat, or the present ones without a session key.
func (p *pinnedNotes) read(memory *MemoryStore, sessionKey string) string {
	now := p.now()
	current := notesOfDay{day: now.Format("20060102"), files: make(map[string]string)}
	var texts []string
	complete := true
	for offset := range recentDailyNoteDays {
		path := memory.dailyNotePath(now.AddDate(0, 0, -offset))
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			complete = false // Windows refuses it while another program looks at a new file
		}
		current.files[path] = string(data)
		if len(data) > 0 {
			texts = append(texts, string(data))
		}
	}
	current.text = strings.Join(texts, "\n\n---\n\n")
	if sessionKey == "" {
		return current.text
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	pinned, ok := p.chats[sessionKey]
	if ok && (pinned.stillIn(current) || !complete && pinned.day == current.day) {
		return pinned.text
	}
	if !complete {
		return current.text
	}
	for key, other := range p.chats {
		if other.day != current.day {
			delete(p.chats, key)
		}
	}
	p.chats[sessionKey] = current
	return current.text
}

// stillIn reports whether the notes only got more text at their end since then.
func (n notesOfDay) stillIn(current notesOfDay) bool {
	if n.day != current.day {
		return false
	}
	for path, text := range n.files {
		if !strings.HasPrefix(current.files[path], text) {
			return false
		}
	}
	return true
}

// release lets a chat read the present notes with its next message.
func (p *pinnedNotes) release(sessionKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.chats, sessionKey)
}
