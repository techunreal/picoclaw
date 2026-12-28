package memory

import (
	"context"
	"slices"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers"
)

// Compaction is a summary that the model reads in place of older messages. The messages
// themselves stay in the session.
type Compaction struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Summary   string    `json:"summary"`
	// Ranges are the positions of the messages in the history, each from its first to
	// before its second number. They are in order.
	Ranges [][2]int `json:"ranges"`
	// TokensBefore and TokensAfter are the sizes of the whole prompt.
	TokensBefore int `json:"tokens_before"`
	TokensAfter  int `json:"tokens_after"`
	// LeftOut is how many messages were left out because no summary could be written.
	LeftOut int `json:"left_out,omitempty"`
}

// CompactionView is what the chat shows of a summary.
type CompactionView struct {
	ID           string    `json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	Summary      string    `json:"summary"`
	TokensBefore int       `json:"tokens_before"`
	TokensAfter  int       `json:"tokens_after"`
	LeftOut      int       `json:"left_out,omitempty"`
}

// View returns what the chat shows of the summary.
func (c Compaction) View() CompactionView {
	return CompactionView{
		ID: c.ID, CreatedAt: c.CreatedAt, Summary: c.Summary,
		TokensBefore: c.TokensBefore, TokensAfter: c.TokensAfter, LeftOut: c.LeftOut,
	}
}

// end returns the position after the last message that the summary stands for.
func (c Compaction) end() int {
	if len(c.Ranges) == 0 {
		return 0
	}
	return c.Ranges[len(c.Ranges)-1][1]
}

// Remaining returns the messages that the model still reads, and their positions.
func (c Compaction) Remaining(history []providers.Message) ([]providers.Message, []int) {
	var rest []providers.Message
	var positions []int
	for i, msg := range history {
		if !slices.ContainsFunc(c.Ranges, func(r [2]int) bool { return i >= r[0] && i < r[1] }) {
			rest, positions = append(rest, msg), append(positions, i)
		}
	}
	return rest, positions
}

// Cover adds messages to the ranges.
func (c *Compaction) Cover(positions []int) {
	all := slices.Clone(positions)
	for _, r := range c.Ranges {
		for i := r[0]; i < r[1]; i++ {
			all = append(all, i)
		}
	}
	slices.Sort(all)
	c.Ranges = nil
	for _, i := range slices.Compact(all) {
		if last := len(c.Ranges) - 1; last >= 0 && c.Ranges[last][1] == i {
			c.Ranges[last][1]++
		} else {
			c.Ranges = append(c.Ranges, [2]int{i, i + 1})
		}
	}
}

// KeepCompactions returns the summaries that say nothing about messages after the first
// count ones. The others can contain an answer that was replaced.
func KeepCompactions(all []Compaction, count int) []Compaction {
	for i, c := range all {
		if c.end() > count {
			return slices.Clone(all[:i])
		}
	}
	return all
}

// AddCompaction stores a summary. The last one counts; the earlier ones are for the chat, and
// for going back to them when an answer is replaced.
func (s *JSONLStore) AddCompaction(_ context.Context, sessionKey string, c Compaction) error {
	l := s.sessionLock(sessionKey)
	l.Lock()
	defer l.Unlock()

	meta, err := s.readMeta(sessionKey)
	if err != nil {
		return err
	}
	meta.Compactions = append(meta.Compactions, c)
	meta.Summary = c.Summary
	return s.writeMeta(sessionKey, meta)
}

// Compactions returns the summaries of a session, oldest first.
func (s *JSONLStore) Compactions(_ context.Context, sessionKey string) ([]Compaction, error) {
	l := s.sessionLock(sessionKey)
	l.Lock()
	defer l.Unlock()
	meta, err := s.readMeta(sessionKey)
	return meta.Compactions, err
}

// keepCompactions drops the summaries of messages that are gone.
func (m *SessionMeta) keepCompactions(count int) {
	kept := KeepCompactions(m.Compactions, count)
	if len(kept) == len(m.Compactions) {
		return
	}
	m.Compactions, m.Summary = kept, ""
	if len(kept) > 0 {
		m.Summary = kept[len(kept)-1].Summary
	}
}
