package permission

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// Decision is the user's answer to a question.
type Decision string

const (
	AllowOnce Decision = "once"
	// AllowAnswer covers a kind until the answer in the chat is finished.
	AllowAnswer Decision = "answer"
	// AllowChat covers the commands of a chat until the gateway ends.
	AllowChat Decision = "chat"
	// AllowAlways covers exactly this command, or this website.
	AllowAlways Decision = "always"
	Deny        Decision = "deny"
)

// Field is a part of what the user decides on. PicoClaw makes them from the call. The
// agent's own explanation is not among them, because the agent may have been tricked.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Question is an action that waits for the user.
type Question struct {
	ID        string  `json:"id"`
	Kind      Kind    `json:"kind"`
	Action    string  `json:"action"` // what the dialog says, such as "command"
	Reason    string  `json:"reason"` // "outside", "restricted" or "website"
	Fields    []Field `json:"fields"`
	AgentID   string  `json:"agent_id"`
	AgentName string  `json:"agent_name,omitempty"`
	Channel   string  `json:"channel"`
	ChatID    string  `json:"chat_id"`
	SubAgent  bool    `json:"sub_agent,omitempty"`
	// Incognito chats exist only on the page that opened them. No other page can open one.
	Incognito bool  `json:"incognito,omitempty"`
	CreatedAt int64 `json:"created_at"`
	// Decisions that this question offers.
	Decisions []Decision `json:"decisions"`

	// SessionKey is the chat's session. The page does not need it.
	SessionKey string `json:"-"`
	// Background questions do not hold up the chat, so a new message leaves them.
	Background bool `json:"background,omitempty"`
	// Needed is asked again when the mode or a permission changed.
	Needed func() bool `json:"-"`
}

// Answer is a decision. Kinds are the kinds that AllowAnswer covers; the kind of the
// question is always one of them.
type Answer struct {
	Decision  Decision `json:"decision"`
	Kinds     []Kind   `json:"kinds,omitempty"`
	Withdrawn bool     `json:"-"`
}

func (a Answer) Allowed() bool { return !a.Withdrawn && a.Decision != Deny }

type waiting struct {
	question Question
	answer   chan Answer
}

type answered struct {
	question Question
	decision Decision
	at       time.Time
}

// Questions are the actions that wait for the user. They are in memory: they end with the
// turn that asked.
type Questions struct {
	mu       sync.Mutex
	waiting  []*waiting
	answered map[string]answered
}

func NewQuestions() *Questions { return &Questions{answered: map[string]answered{}} }

// Ask waits for the answer, without a time limit. asked is called when the question can
// already be answered.
func (q *Questions) Ask(ctx context.Context, question Question, asked func()) (Answer, error) {
	question.ID, question.CreatedAt = newID(), time.Now().UnixMilli()
	w := &waiting{question: question, answer: make(chan Answer, 1)}
	q.mu.Lock()
	q.waiting = append(q.waiting, w)
	q.mu.Unlock()
	defer q.take(func(other *waiting) bool { return other == w })
	if asked != nil {
		asked()
	}
	select {
	case answer := <-w.answer:
		return answer, nil
	case <-ctx.Done():
		return Answer{Decision: Deny}, ctx.Err()
	}
}

// List returns the questions, the oldest first.
func (q *Questions) List() []Question {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := make([]Question, 0, len(q.waiting))
	for _, w := range q.waiting {
		list = append(list, w.question)
	}
	return list
}

func (q *Questions) take(match func(*waiting) bool) []*waiting {
	q.mu.Lock()
	defer q.mu.Unlock()
	var taken []*waiting
	q.waiting = slices.DeleteFunc(q.waiting, func(w *waiting) bool {
		if match(w) {
			taken = append(taken, w)
			return true
		}
		return false
	})
	return taken
}

// rememberAnswers is how long a second device learns what the first one answered.
const rememberAnswers = 10 * time.Minute

// Resolve answers a question. The first answer counts: for a later one, decision is the
// earlier decision and first is false. known is false when there is no such question.
func (q *Questions) Resolve(id string, answer Answer) (question Question, decision Decision, first, known bool) {
	q.mu.Lock()
	for key, old := range q.answered {
		if time.Since(old.at) > rememberAnswers {
			delete(q.answered, key)
		}
	}
	i := slices.IndexFunc(q.waiting, func(w *waiting) bool { return w.question.ID == id })
	if i < 0 {
		old, ok := q.answered[id]
		q.mu.Unlock()
		return old.question, old.decision, false, ok
	}
	w := q.waiting[i]
	if !slices.Contains(w.question.Decisions, answer.Decision) {
		q.mu.Unlock()
		return w.question, "", false, false
	}
	q.waiting = slices.Delete(q.waiting, i, i+1)
	q.answered[id] = answered{w.question, answer.Decision, time.Now()}
	q.mu.Unlock()
	w.answer <- answer
	return w.question, answer.Decision, true, true
}

// Withdraw ends the questions that hold up a chat, because the user wrote something new.
func (q *Questions) Withdraw(sessionKey string) {
	for _, w := range q.take(func(w *waiting) bool {
		return !w.question.Background && w.question.SessionKey == sessionKey
	}) {
		w.answer <- Answer{Decision: Deny, Withdrawn: true}
	}
}

// Recheck allows the questions that need no answer any more, after the user changed the
// mode or allowed more.
func (q *Questions) Recheck() {
	// Needed reads other state, so it is not called under the lock.
	var free []string
	for _, question := range q.List() {
		if question.Needed != nil && !question.Needed() {
			free = append(free, question.ID)
		}
	}
	for _, w := range q.take(func(w *waiting) bool { return slices.Contains(free, w.question.ID) }) {
		w.answer <- Answer{Decision: AllowOnce}
	}
}

// chat is what the user allowed for one chat. It is in memory only.
type chat struct {
	sessionKey string // empty until the user allowed something in a question
	commands   bool
	nextAnswer bool
}

// Chats has the permissions of single chats.
type Chats struct {
	mu    sync.Mutex
	chats map[string]chat
}

func NewChats() *Chats { return &Chats{chats: map[string]chat{}} }

func chatKey(channel, chatID string) string { return channel + " " + strings.TrimSpace(chatID) }

func (c *Chats) change(channel, chatID string, apply func(*chat)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := chatKey(channel, chatID)
	state := c.chats[key]
	apply(&state)
	if state.commands || state.nextAnswer {
		c.chats[key] = state
	} else {
		delete(c.chats, key)
	}
}

// AllowCommands allows the commands of a chat.
func (c *Chats) AllowCommands(channel, chatID, sessionKey string) {
	c.change(channel, chatID, func(s *chat) { s.commands, s.sessionKey = true, sessionKey })
}

func (c *Chats) RevokeCommands(channel, chatID string) {
	c.change(channel, chatID, func(s *chat) { s.commands = false })
}

// SetNextAnswer says that the next answer in a chat does not ask.
func (c *Chats) SetNextAnswer(channel, chatID string, on bool) {
	c.change(channel, chatID, func(s *chat) { s.nextAnswer = on })
}

// TakeNextAnswer reports whether the answer that starts now does not ask.
func (c *Chats) TakeNextAnswer(channel, chatID string) bool {
	on := false
	c.change(channel, chatID, func(s *chat) { on, s.nextAnswer = s.nextAnswer, false })
	return on
}

func (c *Chats) Get(channel, chatID string) (commands, nextAnswer bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.chats[chatKey(channel, chatID)]
	return state.commands, state.nextAnswer
}

// Forget drops what was allowed in deleted chats.
func (c *Chats) Forget(sessionKeys []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, state := range c.chats {
		if state.sessionKey != "" && slices.Contains(sessionKeys, state.sessionKey) {
			delete(c.chats, key)
		}
	}
}

// ForgetChat drops what was allowed in a chat that was closed.
func (c *Chats) ForgetChat(channel, chatID string) {
	c.change(channel, chatID, func(s *chat) { *s = chat{} })
}
