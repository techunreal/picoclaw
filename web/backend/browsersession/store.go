// Package browsersession keeps one sign-in per browser for the launcher's page. The disk
// only has hashes of the keys, so nobody can sign in with what is stored there.
package browsersession

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	// FileName is the file in the PicoClaw home that has the sign-ins.
	FileName = "launcher-sessions.json"
	// SharedKeyFileName had the one key of all browsers until 0.1.69.
	SharedKeyFileName = "launcher-session.key"

	// MaxUnused is how long a browser stays signed in without being used. Browsers do
	// not keep a cookie for longer either.
	MaxUnused = 400 * 24 * time.Hour
	// sharedKeyLifetime is how long the shared key can still be exchanged for a sign-in.
	sharedKeyLifetime = 31 * 24 * time.Hour
	// exchangeWindow collects the requests that a page sends while it loads.
	exchangeWindow = time.Minute
	renewCookieAge = 24 * time.Hour
	saveUsedEvery  = time.Minute

	fileVersion = 1
	filePerm    = 0o600
	keyBytes    = 32
)

// ErrNotFound means that the browser is not signed in any more.
var ErrNotFound = errors.New("this browser is not signed in any more")

// Session is a signed-in browser as it is shown to the user. It has no key and no hash.
type Session struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Browser      string    `json:"browser"`
	System       string    `json:"system"`
	Device       string    `json:"device"`
	IP           string    `json:"ip"`
	ThisComputer bool      `json:"this_computer"`
	CreatedAt    time.Time `json:"created_at"`
	LastUsedAt   time.Time `json:"last_used_at"`
}

// Overview is everything the list of signed-in browsers shows.
type Overview struct {
	Sessions []Session
	// SharedKeyUntil is set while browsers may exist that still have the shared key.
	SharedKeyUntil time.Time
	// AutoSignIn tells whether opening PicoClaw signs the browser of this computer in.
	AutoSignIn bool
}

// Keys are the cookies that a browser gets. Session signs it in; Browser only
// recognizes it, so that it keeps its name and its place in the list.
type Keys struct {
	Session string
	Browser string
}

type storedSession struct {
	ID          string `json:"id"`
	SessionHash string `json:"session_hash"`
	BrowserHash string `json:"browser_hash"`
	Browser     string `json:"browser"`
	System      string `json:"system"`
	Device      string `json:"device"`
	IP          string `json:"ip"`
	// ThisComputer is set once the browser was used on the computer that runs PicoClaw.
	ThisComputer bool      `json:"this_computer"`
	Automatic    bool      `json:"automatic,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastUsedAt   time.Time `json:"last_used_at"`
	CookieAt     time.Time `json:"cookie_at"`
}

// storedName survives signing out. Only browsers that got a name are remembered.
type storedName struct {
	BrowserHash string    `json:"browser_hash"`
	Name        string    `json:"name"`
	LastUsedAt  time.Time `json:"last_used_at"`
}

type sharedKey struct {
	Hash  string    `json:"hash"`
	Until time.Time `json:"until"`
}

type storedState struct {
	Version  int             `json:"version"`
	Sessions []storedSession `json:"sessions"`
	Names    []storedName    `json:"names,omitempty"`
	// SharedKey is the hash of the old key while it can be exchanged.
	SharedKey *sharedKey `json:"shared_key,omitempty"`
	// SeenSharedKey is the hash of the last key file that was taken over. The same file
	// must not count again when it could not be deleted.
	SeenSharedKey string `json:"seen_shared_key,omitempty"`
	AutoSignInOff bool   `json:"auto_sign_in_off,omitempty"`
}

type exchange struct {
	keys Keys
	id   string
	at   time.Time
}

// Store has the sign-ins of all browsers.
type Store struct {
	mu        sync.Mutex
	path      string
	state     storedState
	savedAt   time.Time
	unsaved   bool
	exchanges map[string]exchange
	onAutoOff func()
	now       func() time.Time

	running running
}

// Open reads the sign-ins from the PicoClaw home. PicoClaw always starts: when the
// file cannot be used, every browser has to sign in again with the password.
func Open(home string) *Store {
	return open(home, time.Now)
}

func open(home string, now func() time.Time) *Store {
	s := &Store{
		path:      filepath.Join(home, FileName),
		state:     storedState{Version: fileVersion},
		exchanges: map[string]exchange{},
		now:       now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := readState(s.path)
	switch {
	case err == nil:
		s.state = state
	case !errors.Is(err, os.ErrNotExist):
		logger.ErrorC("web", fmt.Sprintf(
			"The list of signed-in browsers cannot be read, so all of them have to sign in again: %v", err))
		// Whether the user had signed out on this computer is not known any more.
		s.state.AutoSignInOff = true
	}
	usable := err == nil || errors.Is(err, os.ErrNotExist)
	changed := s.takeSharedKeyLocked(filepath.Join(home, SharedKeyFileName), usable)
	changed = s.dropOldLocked() || changed
	if changed || !usable {
		if err := s.saveLocked(); err != nil {
			logger.ErrorC("web", fmt.Sprintf("Cannot save the list of signed-in browsers: %v", err))
			return s
		}
	}
	// The key itself may only go once its hash is safe.
	removeSharedKeyFile(filepath.Join(home, SharedKeyFileName))
	return s
}

func readState(path string) (storedState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return storedState{}, err
	}
	var state storedState
	if err := json.Unmarshal(data, &state); err != nil {
		return storedState{}, err
	}
	if state.Version != fileVersion {
		return storedState{}, fmt.Errorf("unknown version %d", state.Version)
	}
	for _, session := range state.Sessions {
		if session.ID == "" || !isHash(session.SessionHash) {
			return storedState{}, errors.New("damaged entry")
		}
	}
	if state.SharedKey != nil && !isHash(state.SharedKey.Hash) {
		return storedState{}, errors.New("damaged shared key")
	}
	return state, nil
}

// takeSharedKeyLocked takes over the key that all browsers shared until 0.1.69. When
// PicoClaw went back to 0.1.69 in between, that version made a new key; whatever was
// signed out or changed there must not be undone by older entries of this version.
func (s *Store) takeSharedKeyLocked(path string, usable bool) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	key := strings.TrimSpace(string(data))
	hash := hashKey(key)
	if hash == s.state.SeenSharedKey {
		return false
	}
	s.state.SeenSharedKey = hash
	s.state.Sessions = nil
	s.state.SharedKey = nil
	if usable && isKey(key) {
		s.state.SharedKey = &sharedKey{Hash: hash, Until: s.now().Add(sharedKeyLifetime)}
	}
	return true
}

func removeSharedKeyFile(path string) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	if err := os.Remove(path); err != nil {
		logger.WarnC("web", fmt.Sprintf("Cannot delete the old session key: %v", err))
	}
}

func (s *Store) dropOldLocked() bool {
	now := s.now()
	oldest := now.Add(-MaxUnused)
	sessions, names := len(s.state.Sessions), len(s.state.Names)
	s.state.Sessions = slices.DeleteFunc(s.state.Sessions, func(session storedSession) bool {
		return session.LastUsedAt.Before(oldest)
	})
	s.state.Names = slices.DeleteFunc(s.state.Names, func(name storedName) bool {
		return name.LastUsedAt.Before(oldest)
	})
	changed := len(s.state.Sessions) != sessions || len(s.state.Names) != names
	if s.state.SharedKey != nil && !now.Before(s.state.SharedKey.Until) {
		s.state.SharedKey = nil
		changed = true
	}
	return changed
}

func (s *Store) saveLocked() error {
	s.state.Version = fileVersion
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	s.savedAt = s.now()
	if err := fileutil.WriteFileAtomic(s.path, append(data, '\n'), filePerm); err != nil {
		s.unsaved = true
		return err
	}
	s.unsaved = false
	return nil
}

// Flush writes what was only noted in memory, such as when a browser was last used.
func (s *Store) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.unsaved {
		return
	}
	if err := s.saveLocked(); err != nil {
		logger.WarnC("web", fmt.Sprintf("Cannot save the list of signed-in browsers: %v", err))
	}
}

// Check finds the browser that a key belongs to and notes that it was used. The keys
// that it returns have to be sent as cookies; they are empty when nothing changed.
// Without canSetCookies nothing is renewed.
func (s *Store) Check(got Keys, client Client, canSetCookies bool) (Session, Keys, bool) {
	if got.Session == "" {
		return Session{}, Keys{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	hash := hashKey(got.Session)
	index := s.findLocked(func(session storedSession) bool { return session.SessionHash == hash })
	if index < 0 {
		return s.exchangeSharedKeyLocked(hash, client)
	}

	session := &s.state.Sessions[index]
	if now.Sub(session.LastUsedAt) > MaxUnused {
		s.state.Sessions = slices.Delete(s.state.Sessions, index, index+1)
		s.saveOrWarnLocked()
		return Session{}, Keys{}, false
	}
	s.noteUseLocked(session, client)
	var send Keys
	if canSetCookies && now.Sub(session.CookieAt) >= renewCookieAge {
		send = Keys{Session: got.Session}
		if got.Browser != "" && hashKey(got.Browser) == session.BrowserHash {
			send.Browser = got.Browser
		}
		session.CookieAt = now
		s.saveOrWarnLocked()
	} else if now.Sub(s.savedAt) >= saveUsedEvery {
		s.dropOldLocked()
		s.saveOrWarnLocked()
	}
	index = s.findLocked(func(session storedSession) bool { return session.SessionHash == hash })
	return s.showLocked(s.state.Sessions[index]), send, true
}

func (s *Store) noteUseLocked(session *storedSession, client Client) {
	now := s.now()
	session.LastUsedAt = now
	session.IP = client.IP
	session.ThisComputer = session.ThisComputer || client.ThisComputer
	for index := range s.state.Names {
		if s.state.Names[index].BrowserHash == session.BrowserHash {
			s.state.Names[index].LastUsedAt = now
		}
	}
	s.unsaved = true
}

// exchangeSharedKeyLocked gives a browser that was signed in before the update its own
// key. A page sends many requests at once while it loads, all with the old cookie, so
// the same browser gets the same answer for a moment.
func (s *Store) exchangeSharedKeyLocked(hash string, client Client) (Session, Keys, bool) {
	now := s.now()
	shared := s.state.SharedKey
	if shared == nil || shared.Hash != hash || !now.Before(shared.Until) {
		return Session{}, Keys{}, false
	}
	for from, done := range s.exchanges {
		if now.Sub(done.at) >= exchangeWindow {
			delete(s.exchanges, from)
		}
	}
	if done, ok := s.exchanges[client.fingerprint()]; ok {
		index := s.findLocked(func(session storedSession) bool { return session.ID == done.id })
		if index < 0 {
			// It was signed out meanwhile, so its old cookie must not bring it back.
			return Session{}, Keys{}, false
		}
		s.noteUseLocked(&s.state.Sessions[index], client)
		return s.showLocked(s.state.Sessions[index]), done.keys, true
	}
	session, keys := s.addLocked(client, "", false)
	s.exchanges[client.fingerprint()] = exchange{keys: keys, id: session.ID, at: now}
	s.saveOrWarnLocked()
	return session, keys, true
}

// SignIn adds the browser after the password was right. The browser takes the place of
// its older entry.
func (s *Store) SignIn(got Keys, client Client) (Session, Keys) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client.ThisComputer {
		s.state.AutoSignInOff = false
	}
	if got.Session != "" {
		hash := hashKey(got.Session)
		s.removeLocked(nil, func(session storedSession) bool { return session.SessionHash == hash })
	}
	session, keys := s.addLocked(client, got.Browser, false)
	s.saveOrWarnLocked()
	return session, keys
}

// SignInAutomatically adds the browser that PicoClaw opened itself on this computer.
// A browser that forgets its cookies does not get a new entry every time.
func (s *Store) SignInAutomatically(got Keys, client Client) (Session, Keys, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.AutoSignInOff {
		return Session{}, Keys{}, false
	}
	client.ThisComputer = true
	s.removeLocked(nil, func(session storedSession) bool {
		return session.Automatic && session.Browser == client.Browser && session.System == client.System
	})
	session, keys := s.addLocked(client, got.Browser, true)
	s.saveOrWarnLocked()
	return session, keys, true
}

func (s *Store) addLocked(client Client, browserKey string, automatic bool) (Session, Keys) {
	if !isKey(browserKey) {
		browserKey = newKey()
	}
	keys := Keys{Session: newKey(), Browser: browserKey}
	browserHash := hashKey(browserKey)
	s.removeLocked(nil, func(session storedSession) bool { return session.BrowserHash == browserHash })
	now := s.now()
	added := storedSession{
		ID:           newKey()[:16],
		SessionHash:  hashKey(keys.Session),
		BrowserHash:  browserHash,
		Browser:      client.Browser,
		System:       client.System,
		Device:       client.Device,
		IP:           client.IP,
		ThisComputer: client.ThisComputer,
		Automatic:    automatic,
		CreatedAt:    now,
		LastUsedAt:   now,
		CookieAt:     now,
	}
	s.state.Sessions = append(s.state.Sessions, added)
	return s.showLocked(added), keys
}

// Find returns the browser of a key without noting that it was used.
func (s *Store) Find(got Keys) (Session, bool) {
	if got.Session == "" {
		return Session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := hashKey(got.Session)
	index := s.findLocked(func(session storedSession) bool { return session.SessionHash == hash })
	if index < 0 {
		return Session{}, false
	}
	return s.showLocked(s.state.Sessions[index]), true
}

// SignOut ends one sign-in, which can be the one of the caller. The error is ErrNotFound
// or tells that the browser would be signed in again after the next start.
func (s *Store) SignOut(id string, caller Caller) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := s.removeLocked(caller.request, func(session storedSession) bool { return session.ID == id })
	if len(removed) == 0 {
		return ErrNotFound
	}
	if removed[0].ThisComputer || (id == caller.ID && caller.ThisComputer) {
		s.autoSignInOffLocked()
	}
	return s.saveLocked()
}

// SignOutOthers ends all sign-ins but the one of the caller. The browser of this
// computer counts as signed out unless the caller sits at it.
func (s *Store) SignOutOthers(caller Caller) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	mayBeHere := s.othersIncludeThisComputerLocked(caller)
	s.removeLocked(caller.request, func(session storedSession) bool { return session.ID != caller.ID })
	s.state.SharedKey = nil
	if mayBeHere {
		s.autoSignInOffLocked()
	}
	return s.saveLocked()
}

// OthersIncludeThisComputer tells whether SignOutOthers would switch the automatic sign-in
// off, so that the page can say so before.
func (s *Store) OthersIncludeThisComputer(caller Caller) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.othersIncludeThisComputerLocked(caller)
}

func (s *Store) othersIncludeThisComputerLocked(caller Caller) bool {
	return !caller.ThisComputer || s.state.SharedKey != nil ||
		s.findLocked(func(session storedSession) bool {
			return session.ID != caller.ID && session.ThisComputer
		}) >= 0
}

// SignOutAll ends every sign-in, also the one of the caller.
func (s *Store) SignOutAll(caller Caller) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(caller.request, func(storedSession) bool { return true })
	s.state.SharedKey = nil
	s.autoSignInOffLocked()
	return s.saveLocked()
}

func (s *Store) removeLocked(keep *request, matches func(storedSession) bool) []storedSession {
	var removed []storedSession
	s.state.Sessions = slices.DeleteFunc(s.state.Sessions, func(session storedSession) bool {
		if !matches(session) {
			return false
		}
		removed = append(removed, session)
		return true
	})
	for _, session := range removed {
		s.running.end(session.ID, keep)
	}
	return removed
}

func (s *Store) autoSignInOffLocked() {
	s.state.AutoSignInOff = true
	if s.onAutoOff != nil {
		s.onAutoOff()
	}
}

// AutoSignIn reports whether PicoClaw may sign in the browser that it opens.
func (s *Store) AutoSignIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.state.AutoSignInOff
}

// OnAutoSignInOff sets what happens when signing in without a password is switched off.
func (s *Store) OnAutoSignInOff(action func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onAutoOff = action
}

// Rename gives a browser a name. Without one it is shown by its kind again.
func (s *Store) Rename(id, name string) (Session, error) {
	name, err := CleanName(name)
	if err != nil {
		return Session{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.findLocked(func(session storedSession) bool { return session.ID == id })
	if index < 0 {
		return Session{}, ErrNotFound
	}
	session := s.state.Sessions[index]
	s.state.Names = slices.DeleteFunc(s.state.Names, func(stored storedName) bool {
		return stored.BrowserHash == session.BrowserHash
	})
	if name != "" {
		s.state.Names = append(s.state.Names, storedName{
			BrowserHash: session.BrowserHash, Name: name, LastUsedAt: session.LastUsedAt,
		})
	}
	return s.showLocked(session), s.saveLocked()
}

// List returns the signed-in browsers, the one that was used last first.
func (s *Store) List() Overview {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dropOldLocked() {
		s.saveOrWarnLocked()
	}
	list := Overview{Sessions: []Session{}, AutoSignIn: !s.state.AutoSignInOff}
	for _, session := range s.state.Sessions {
		list.Sessions = append(list.Sessions, s.showLocked(session))
	}
	slices.SortStableFunc(list.Sessions, func(a, b Session) int {
		return b.LastUsedAt.Compare(a.LastUsedAt)
	})
	if s.state.SharedKey != nil {
		list.SharedKeyUntil = s.state.SharedKey.Until
	}
	return list
}

func (s *Store) showLocked(session storedSession) Session {
	shown := Session{
		ID:           session.ID,
		Browser:      session.Browser,
		System:       session.System,
		Device:       session.Device,
		IP:           session.IP,
		ThisComputer: session.ThisComputer,
		CreatedAt:    session.CreatedAt,
		LastUsedAt:   session.LastUsedAt,
	}
	for _, stored := range s.state.Names {
		if stored.BrowserHash == session.BrowserHash {
			shown.Name = stored.Name
		}
	}
	return shown
}

func (s *Store) findLocked(matches func(storedSession) bool) int {
	return slices.IndexFunc(s.state.Sessions, matches)
}

func (s *Store) saveOrWarnLocked() {
	if err := s.saveLocked(); err != nil {
		logger.WarnC("web", fmt.Sprintf("Cannot save the list of signed-in browsers: %v", err))
	}
}

func newKey() string {
	key := make([]byte, keyBytes)
	_, _ = rand.Read(key) // never fails; the program ends instead
	return base64.RawURLEncoding.EncodeToString(key)
}

func isKey(key string) bool {
	data, err := base64.RawURLEncoding.DecodeString(key)
	return err == nil && len(data) == keyBytes
}

// hashKey needs no salt and no slow hash: the keys are random and as long as the hash.
func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func isHash(hash string) bool {
	data, err := hex.DecodeString(hash)
	return err == nil && len(data) == sha256.Size
}
