package browsersession

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// running has the requests of every signed-in browser, chat connections included, so
// that they end together with the sign-in.
type running struct {
	mu       sync.Mutex
	requests map[string]map[*request]struct{}
}

type request struct {
	cancel     context.CancelFunc
	controller *http.ResponseController
}

type callerKey struct{}

// Caller is the browser that sent a request.
type Caller struct {
	Session
	request *request
}

// CallerOf returns who sent a request that went through Track.
func CallerOf(ctx context.Context) (Caller, bool) {
	caller, ok := ctx.Value(callerKey{}).(Caller)
	return caller, ok
}

// NewCaller is for a request that does not go through Track.
func NewCaller(session Session) Caller { return Caller{Session: session} }

// Track ties a request to its sign-in. done has to be called when it was answered.
func (s *Store) Track(w http.ResponseWriter, r *http.Request, session Session) (tracked *http.Request, done func()) {
	ctx, cancel := context.WithCancel(r.Context())
	entry := &request{cancel: cancel, controller: http.NewResponseController(w)}
	tracked = r.WithContext(context.WithValue(ctx, callerKey{}, Caller{Session: session, request: entry}))
	s.running.add(session.ID, entry)
	if !s.exists(session.ID) {
		// Signed out since the request was checked.
		s.running.end(session.ID, nil)
	}
	return tracked, func() {
		s.running.remove(session.ID, entry)
		cancel()
	}
}

func (s *Store) exists(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.findLocked(func(session storedSession) bool { return session.ID == id }) >= 0
}

func (r *running) add(id string, entry *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests == nil {
		r.requests = map[string]map[*request]struct{}{}
	}
	if r.requests[id] == nil {
		r.requests[id] = map[*request]struct{}{}
	}
	r.requests[id][entry] = struct{}{}
}

func (r *running) remove(id string, entry *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.requests[id], entry)
	if len(r.requests[id]) == 0 {
		delete(r.requests, id)
	}
}

// end stops the requests of a browser, except the one that asked for it.
func (r *running) end(id string, keep *request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for entry := range r.requests[id] {
		if entry == keep {
			continue
		}
		entry.cancel()
		// Not everything that answers a request looks at its context. The lock keeps this
		// away from a later request on the same connection.
		past := time.Unix(1, 0)
		_ = entry.controller.SetReadDeadline(past)
		_ = entry.controller.SetWriteDeadline(past)
	}
}
