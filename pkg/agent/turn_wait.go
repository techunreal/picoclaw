package agent

import (
	"context"
	"sync"
	"time"
)

// slot is a place among the turns that may work at the same time. A turn that waits for
// the user gives it back, or one question would hold up all other chats.
type slot struct {
	mu     sync.Mutex
	places chan struct{}
	held   bool
}

func newSlot(places chan struct{}) *slot { return &slot{places: places} }

func (s *slot) acquire(ctx context.Context) error {
	if s == nil {
		return nil
	}
	select {
	case s.places <- struct{}{}:
		s.mu.Lock()
		s.held = true
		s.mu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release may be called again, and when the slot was not taken back after a wait.
func (s *slot) release() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held {
		s.held = false
		<-s.places
	}
}

type workerSlotKey struct{}

func withWorkerSlot(ctx context.Context, s *slot) context.Context {
	return context.WithValue(ctx, workerSlotKey{}, s)
}

func workerSlotFrom(ctx context.Context) *slot {
	s, _ := ctx.Value(workerSlotKey{}).(*slot)
	return s
}

// workTime is the time limit of a sub-agent. It does not run while the user is asked.
type workTime struct {
	mu      sync.Mutex
	left    time.Duration
	since   time.Time
	timer   *time.Timer
	paused  int
	expired func()
}

// withWorkTime is context.WithTimeout with a limit that can be paused. The cause of the
// context is context.DeadlineExceeded when the time is over.
func withWorkTime(parent context.Context, limit time.Duration) (context.Context, context.CancelFunc, *workTime) {
	ctx, cancel := context.WithCancelCause(parent)
	w := &workTime{left: limit, since: time.Now()}
	w.expired = func() { cancel(context.DeadlineExceeded) }
	w.timer = time.AfterFunc(limit, w.expired)
	return ctx, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.timer.Stop()
		cancel(context.Canceled)
	}, w
}

func (w *workTime) pause() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.paused++; w.paused == 1 && w.timer.Stop() {
		w.left -= time.Since(w.since)
	}
}

func (w *workTime) resume() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.paused--; w.paused == 0 {
		w.since = time.Now()
		w.timer = time.AfterFunc(max(w.left, 0), w.expired)
	}
}

// blockedTurns returns the turn and those that stand still until it goes on: the turn that
// waits for the result of a sub-agent, up to the chat. A sub-agent in the background holds
// up nobody.
func (ts *turnState) blockedTurns() []*turnState {
	turns := []*turnState{ts}
	for !ts.background && ts.parentTurnState != nil {
		ts = ts.parentTurnState
		turns = append(turns, ts)
	}
	return turns
}

// holdsUpChat reports whether the chat gets no answer until this turn goes on.
func (ts *turnState) holdsUpChat() bool {
	turns := ts.blockedTurns()
	return turns[len(turns)-1].parentTurnState == nil
}

// standAside lets others work while the turn waits for the user. The returned function
// takes everything back, and waits for a free place if it has to.
func (ts *turnState) standAside() (goOn func(ctx context.Context) error) {
	turns := ts.blockedTurns()
	var locks []*sync.RWMutex
	for _, turn := range turns {
		turn.workTime.pause()
		if turn.holdsModel.Load() {
			lock := turn.agent.modelStateMutex()
			lock.RUnlock()
			locks = append(locks, lock)
		}
		turn.slot.release()
	}
	return func(ctx context.Context) error {
		var err error
		for i := len(turns) - 1; i >= 0 && err == nil; i-- { // the chat first
			if turns[i].slot != nil {
				err = turns[i].slot.acquire(ctx)
			}
		}
		lockTogether(locks)
		for _, turn := range turns {
			turn.workTime.resume()
		}
		return err
	}
}

// lockTogether takes read locks of which several can be the same one. Taking them one
// after another could wait for a writer that waits for the first.
func lockTogether(locks []*sync.RWMutex) {
	for {
		taken := 0
		for taken < len(locks) && locks[taken].TryRLock() {
			taken++
		}
		if taken == len(locks) {
			return
		}
		for _, lock := range locks[:taken] {
			lock.RUnlock()
		}
		time.Sleep(time.Millisecond)
	}
}
