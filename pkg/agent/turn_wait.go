package agent

import (
	"context"
	"slices"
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
		var slots []*slot
		for _, turn := range slices.Backward(turns) { // the chat first
			slots = append(slots, turn.slot)
		}
		err := takeTogether(ctx, slots, locks)
		if err != nil {
			// The turn was stopped. It still gives its locks back when it ends.
			_ = takeTogether(context.Background(), nil, locks)
		}
		for _, turn := range turns {
			turn.workTime.resume()
		}
		return err
	}
}

// takeTogether takes places and read locks, all or none. It never holds one of them while it
// waits for another: the writer that keeps a lock may itself wait for a turn that needs the
// place, or that has the same lock. Several of the locks can be the same one.
func takeTogether(ctx context.Context, slots []*slot, locks []*sync.RWMutex) error {
	release := func(slots []*slot) {
		for _, s := range slots {
			s.release()
		}
	}
	for {
		for i, s := range slots {
			if err := s.acquire(ctx); err != nil {
				release(slots[:i])
				return err
			}
		}
		taken := 0
		for taken < len(locks) && locks[taken].TryRLock() {
			taken++
		}
		if taken == len(locks) {
			return nil
		}
		for _, lock := range locks[:taken] {
			lock.RUnlock()
		}
		release(slots)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

// modelHeldFor reports whether a turn that stands still until this one ends keeps the model
// of the agent as it is. Then this turn must not lock it again: when a change of the model
// waits for that turn, Go gives nobody else a read lock, and they would all wait for good.
func (ts *turnState) modelHeldFor(agent *AgentInstance) bool {
	return slices.ContainsFunc(ts.blockedTurns()[1:], func(turn *turnState) bool {
		return turn.holdsModel.Load() && turn.agent.modelStateMutex() == agent.modelStateMutex()
	})
}

// holdModel keeps the model of the agent as it is until the sub-agent ends. While it waits
// for a change of the model, its work time stands still and others can have its place.
func (ts *turnState) holdModel(ctx context.Context, agent *AgentInstance) error {
	if ts.modelHeldFor(agent) {
		return nil
	}
	lock := agent.modelStateMutex()
	if !lock.TryRLock() {
		ts.workTime.pause()
		defer ts.workTime.resume()
		ts.slot.release()
		if err := takeTogether(ctx, []*slot{ts.slot}, []*sync.RWMutex{lock}); err != nil {
			return err
		}
	}
	ts.holdsModel.Store(true)
	return nil
}

// releaseModel may be called again.
func (ts *turnState) releaseModel() {
	if ts.holdsModel.CompareAndSwap(true, false) {
		ts.agent.modelStateMutex().RUnlock()
	}
}
