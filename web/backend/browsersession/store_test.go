package browsersession

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	at time.Time
}

func newClock() *clock { return &clock{at: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

var (
	desktop = Client{Browser: "Edge", System: "Windows", Device: "computer", IP: "127.0.0.1", ThisComputer: true}
	phone   = Client{Browser: "Chrome", System: "Android", Device: "phone", IP: "192.168.1.20"}
	tablet  = Client{Browser: "Safari", System: "iPad", Device: "tablet", IP: "192.168.1.30"}
)

func readFile(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, FileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func isSignedIn(s *Store, keys Keys, client Client) bool {
	_, _, ok := s.Check(keys, client, true)
	return ok
}

func writeSharedKey(t *testing.T, home string) Keys {
	t.Helper()
	key := newKey()
	if err := os.WriteFile(filepath.Join(home, SharedKeyFileName), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Keys{Session: key}
}

func TestEveryBrowserHasItsOwnSignIn(t *testing.T) {
	home, time := t.TempDir(), newClock()
	store := open(home, time.now)
	first, firstKeys := store.SignIn(Keys{}, desktop)
	second, secondKeys := store.SignIn(Keys{}, phone)

	if err := store.SignOut(first.ID, NewCaller(first)); err != nil {
		t.Fatal(err)
	}
	if isSignedIn(store, firstKeys, desktop) {
		t.Error("the browser that signed out is still signed in")
	}
	if !isSignedIn(store, secondKeys, phone) {
		t.Error("the other browser was signed out too")
	}
	if err := store.SignOut(first.ID, NewCaller(second)); !errors.Is(err, ErrNotFound) {
		t.Errorf("signing out twice: %v", err)
	}

	restarted := open(home, time.now)
	if isSignedIn(restarted, firstKeys, desktop) || !isSignedIn(restarted, secondKeys, phone) {
		t.Error("the sign-ins changed with a restart")
	}
}

func TestNoKeyIsStoredOrListed(t *testing.T) {
	home := t.TempDir()
	shared := writeSharedKey(t, home)
	store := open(home, newClock().now)
	_, keys := store.SignIn(Keys{}, phone)
	_, exchanged, ok := store.Check(shared, desktop, true)
	if !ok {
		t.Fatal("the shared key was refused")
	}
	stored := readFile(t, home)
	listed, err := json.Marshal(store.List())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{shared.Session, keys.Session, keys.Browser, exchanged.Session, exchanged.Browser} {
		if strings.Contains(stored, key) {
			t.Error("a key is in the file")
		}
		for _, secret := range []string{key, hashKey(key)} {
			if strings.Contains(string(listed), secret) {
				t.Error("a key or its hash is in the list")
			}
		}
	}
	if _, err := os.Stat(filepath.Join(home, SharedKeyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file with the shared key is still there: %v", err)
	}
}

func TestSignInsLastUntilTheyAreNotUsed(t *testing.T) {
	home, time := t.TempDir(), newClock()
	store := open(home, time.now)
	_, used := store.SignIn(Keys{}, phone)
	_, unused := store.SignIn(Keys{}, tablet)

	const day = 24 * 60 * 60 * 1e9
	renewals := 0
	for range 500 {
		time.pass(day)
		_, send, ok := store.Check(used, phone, true)
		if !ok {
			t.Fatal("a browser that is used every day was signed out")
		}
		if send.Session != "" {
			renewals++
			if send != used {
				t.Fatal("the renewed cookies have other keys")
			}
		}
	}
	if renewals != 500 {
		t.Errorf("the cookie was renewed %d times in 500 days", renewals)
	}
	if isSignedIn(store, unused, tablet) {
		t.Error("a browser that was not used for 500 days is still signed in")
	}
	if list := store.List().Sessions; len(list) != 1 {
		t.Errorf("the list has %d entries, want 1", len(list))
	}
}

func TestTheCookieIsNotRenewedWithEveryRequest(t *testing.T) {
	time := newClock()
	store := open(t.TempDir(), time.now)
	_, keys := store.SignIn(Keys{}, phone)
	if _, send, _ := store.Check(keys, phone, true); send != (Keys{}) {
		t.Error("renewed right after signing in")
	}
	time.pass(renewCookieAge)
	if _, send, _ := store.Check(keys, phone, false); send != (Keys{}) {
		t.Error("renewed with a request that cannot set cookies")
	}
	if _, send, _ := store.Check(keys, phone, true); send != keys {
		t.Error("not renewed after a day")
	}
	if _, send, _ := store.Check(keys, phone, true); send != (Keys{}) {
		t.Error("renewed twice")
	}
}

func TestLastUseIsWrittenAtMostOnceAMinute(t *testing.T) {
	home, time := t.TempDir(), newClock()
	store := open(home, time.now)
	_, keys := store.SignIn(Keys{}, phone)
	writes, before := 0, readFile(t, home)
	for range 300 { // ten minutes of a page that asks every two seconds
		time.pass(2e9)
		store.Check(keys, phone, true)
		if now := readFile(t, home); now != before {
			writes, before = writes+1, now
		}
	}
	if writes < 9 || writes > 10 {
		t.Errorf("%d writes in ten minutes", writes)
	}

	time.pass(5e9)
	store.Check(keys, phone, true)
	store.Flush()
	if got := open(home, time.now).List().Sessions[0].LastUsedAt; !got.Equal(time.now()) {
		t.Errorf("last use after a restart: %v, want %v", got, time.now())
	}
}

// All requests of a loading page still have the old cookie.
func TestTheSharedKeyGivesEachBrowserOneSignIn(t *testing.T) {
	home := t.TempDir()
	shared := writeSharedKey(t, home)
	store := Open(home)
	const requests = 60
	browsers := []Client{desktop, phone, tablet}
	results := make([][]Keys, len(browsers))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for index, client := range browsers {
		results[index] = make([]Keys, requests)
		for request := range requests {
			wg.Go(func() {
				<-start
				_, keys, ok := store.Check(shared, client, request%2 == 0)
				if !ok {
					t.Error("a request with the old cookie was refused")
				}
				results[index][request] = keys
			})
		}
	}
	close(start)
	wg.Wait()

	seen := map[string]bool{}
	for _, keys := range results {
		for _, got := range keys {
			if got != keys[0] || got.Session == "" || got.Browser == "" {
				t.Fatal("the same browser got different keys")
			}
		}
		seen[keys[0].Session] = true
	}
	if len(seen) != len(browsers) {
		t.Errorf("%d browsers got %d keys", len(browsers), len(seen))
	}
	if list := store.List(); len(list.Sessions) != len(browsers) || list.SharedKeyUntil.IsZero() {
		t.Errorf("list: %d browsers, older sign-ins until %v", len(list.Sessions), list.SharedKeyUntil)
	}
}

func TestTheSharedKeyEnds(t *testing.T) {
	for name, end := range map[string]func(*Store, *clock) error{
		"after 31 days": func(_ *Store, time *clock) error { time.pass(sharedKeyLifetime); return nil },
		"sign out others": func(s *Store, _ *clock) error {
			me, _ := s.SignIn(Keys{}, phone)
			return s.SignOutOthers(NewCaller(me))
		},
		"sign out all": func(s *Store, _ *clock) error { me, _ := s.SignIn(Keys{}, phone); return s.SignOutAll(NewCaller(me)) },
	} {
		t.Run(name, func(t *testing.T) {
			home, time := t.TempDir(), newClock()
			shared := writeSharedKey(t, home)
			store := open(home, time.now)
			if err := end(store, time); err != nil {
				t.Fatal(err)
			}
			if isSignedIn(store, shared, tablet) || !store.List().SharedKeyUntil.IsZero() {
				t.Error("the shared key still works")
			}
			if isSignedIn(open(home, time.now), shared, tablet) {
				t.Error("the shared key works again after a restart")
			}
		})
	}
	t.Run("not before", func(t *testing.T) {
		home, time := t.TempDir(), newClock()
		shared := writeSharedKey(t, home)
		open(home, time.now)
		time.pass(sharedKeyLifetime - 1)
		if !isSignedIn(open(home, time.now), shared, tablet) {
			t.Error("the shared key ended too early")
		}
	})
}

func TestAKeyFileThatCannotBeDeletedCountsOnce(t *testing.T) {
	home, time := t.TempDir(), newClock()
	shared := writeSharedKey(t, home)
	store := open(home, time.now)
	me, _ := store.SignIn(Keys{}, desktop)
	if err := store.SignOutAll(NewCaller(me)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, SharedKeyFileName), []byte(shared.Session), 0o600); err != nil {
		t.Fatal(err)
	}
	if isSignedIn(open(home, time.now), shared, desktop) {
		t.Error("the old key file brought the sign-ins back")
	}
}

// 0.1.69 does not know the list. What was signed out there must stay signed out.
func TestGoingBackToTheOldVersionAndForthAgain(t *testing.T) {
	home, time := t.TempDir(), newClock()
	store := open(home, time.now)
	session, keys := store.SignIn(Keys{}, phone)
	if _, err := store.Rename(session.ID, "My phone"); err != nil {
		t.Fatal(err)
	}
	if err := store.SignOut(session.ID, NewCaller(session)); err != nil {
		t.Fatal(err)
	}
	_, keys = store.SignIn(keys, phone)
	newShared := writeSharedKey(t, home) // made by 0.1.69

	store = open(home, time.now)
	if isSignedIn(store, keys, phone) {
		t.Error("a sign-in from before the old version is valid again")
	}
	if !isSignedIn(store, newShared, tablet) {
		t.Error("a browser that signed in with the old version was signed out")
	}
	if again, _ := store.SignIn(Keys{Browser: keys.Browser}, phone); again.Name != "My phone" {
		t.Errorf("name = %q", again.Name)
	}
}

func TestADamagedFileOnlyAsksForThePassword(t *testing.T) {
	valid := func(change func(*storedState)) string {
		state := storedState{Version: fileVersion, Sessions: []storedSession{{ID: "a", SessionHash: hashKey("a")}}}
		change(&state)
		data, _ := json.Marshal(state)
		return string(data)
	}
	for name, content := range map[string]string{
		"empty":        "",
		"cut off":      `{"version": 1, "sessions": [{"id`,
		"not JSON":     "\x00\x00\x00",
		"other kind":   `[]`,
		"newer":        valid(func(s *storedState) { s.Version = 99 }),
		"bad hash":     valid(func(s *storedState) { s.Sessions[0].SessionHash = "xyz" }),
		"without id":   valid(func(s *storedState) { s.Sessions[0].ID = "" }),
		"bad key hash": valid(func(s *storedState) { s.SharedKey = &sharedKey{Hash: ""} }),
	} {
		t.Run(name, func(t *testing.T) {
			home, time := t.TempDir(), newClock()
			shared := writeSharedKey(t, home)
			if err := os.WriteFile(filepath.Join(home, FileName), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			store := open(home, time.now)
			if len(store.List().Sessions) != 0 || isSignedIn(store, shared, desktop) || isSignedIn(store, Keys{}, desktop) {
				t.Error("somebody is signed in")
			}
			if store.AutoSignIn() {
				t.Error("this computer is let in without the password")
			}
			_, keys := store.SignIn(Keys{}, desktop)
			if !isSignedIn(open(home, time.now), keys, desktop) {
				t.Error("signing in again does not last")
			}
		})
	}
	t.Run("a folder in its place", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, FileName, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		store := Open(home)
		session, keys := store.SignIn(Keys{}, desktop)
		if !isSignedIn(store, keys, desktop) {
			t.Error("cannot sign in")
		}
		if err := store.SignOut(session.ID, NewCaller(session)); err == nil {
			t.Error("a sign-out that was not saved is reported as done")
		}
		if isSignedIn(store, keys, desktop) {
			t.Error("still signed in")
		}
	})
}

func TestNames(t *testing.T) {
	home, time := t.TempDir(), newClock()
	store := open(home, time.now)
	session, keys := store.SignIn(Keys{}, phone)
	named, err := store.Rename(session.ID, "  My\n phone\u202e\x07 ")
	if err != nil || named.Name != "My phone" {
		t.Fatalf("name = %q, %v", named.Name, err)
	}
	if err := store.SignOut(session.ID, NewCaller(session)); err != nil {
		t.Fatal(err)
	}
	store = open(home, time.now)
	if isSignedIn(store, Keys{Session: keys.Browser, Browser: keys.Browser}, phone) {
		t.Fatal("the cookie that recognizes a browser signs it in")
	}
	again, _ := store.SignIn(Keys{Browser: keys.Browser}, phone)
	if again.Name != "My phone" {
		t.Errorf("after signing in again the name is %q", again.Name)
	}
	if again, _ = store.SignIn(Keys{Browser: keys.Browser}, phone); len(store.List().Sessions) != 1 {
		t.Error("the same browser is in the list twice")
	}
	if other, _ := store.SignIn(Keys{}, phone); other.Name != "" {
		t.Errorf("another browser of the same kind is called %q", other.Name)
	}

	if _, err := store.Rename(again.ID, strings.Repeat("ü", MaxNameLength)); err != nil {
		t.Errorf("longest name: %v", err)
	}
	for _, bad := range []string{strings.Repeat("ü", MaxNameLength+1), "\xff"} {
		if _, err := store.Rename(again.ID, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if plain, err := store.Rename(again.ID, " "); err != nil || plain.Name != "" {
		t.Errorf("empty name: %q, %v", plain.Name, err)
	}
	if strings.Contains(readFile(t, home), `"names"`) {
		t.Error("a browser without a name is remembered")
	}
	if _, err := store.Rename("unknown", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown browser: %v", err)
	}

	if _, err := store.Rename(again.ID, "Old"); err != nil {
		t.Fatal(err)
	}
	time.pass(MaxUnused + 1)
	if open(home, time.now); strings.Contains(readFile(t, home), "Old") {
		t.Error("a name is kept for more than 400 days")
	}
}

func TestAutomaticSignInMakesNoNewEntries(t *testing.T) {
	home, time := t.TempDir(), newClock()
	for range 5 { // a browser that forgets its cookies when it is closed
		store := open(home, time.now)
		if _, _, ok := store.SignInAutomatically(Keys{}, desktop); !ok {
			t.Fatal("refused")
		}
		time.pass(1e12)
	}
	if list := open(home, time.now).List().Sessions; len(list) != 1 || !list[0].ThisComputer {
		t.Errorf("list = %+v", list)
	}
}

func TestSigningOutOnThisComputerStaysSo(t *testing.T) {
	type browsers struct{ here, phone, tablet Caller }
	for name, test := range map[string]struct {
		do     func(*Store, browsers) error
		stays  bool
		client Client
	}{
		"signed out here":                {do: func(s *Store, b browsers) error { return s.SignOut(b.here.ID, b.here) }},
		"taken from the list on a phone": {do: func(s *Store, b browsers) error { return s.SignOut(b.here.ID, b.phone) }},
		"all, here":                      {do: func(s *Store, b browsers) error { return s.SignOutAll(b.here) }},
		"all, on a phone":                {do: func(s *Store, b browsers) error { return s.SignOutAll(b.phone) }},
		"others, on a phone":             {do: func(s *Store, b browsers) error { return s.SignOutOthers(b.phone) }},
		"others, here":                   {do: func(s *Store, b browsers) error { return s.SignOutOthers(b.here) }, stays: true},
		"a phone signs itself out":       {do: func(s *Store, b browsers) error { return s.SignOut(b.phone.ID, b.phone) }, stays: true},
		"a phone signs out another one":  {do: func(s *Store, b browsers) error { return s.SignOut(b.tablet.ID, b.phone) }, stays: true},
		"another browser here": {do: func(s *Store, b browsers) error {
			s.SignIn(Keys{}, Client{Browser: "Firefox", System: "Windows", ThisComputer: true})
			return s.SignOutOthers(b.here)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			home, time := t.TempDir(), newClock()
			store := open(home, time.now)
			revoked := false
			store.OnAutoSignInOff(func() { revoked = true })
			here, _, ok := store.SignInAutomatically(Keys{}, desktop)
			if !ok {
				t.Fatal("the first start does not sign in")
			}
			onPhone, _ := store.SignIn(Keys{}, phone)
			onTablet, _ := store.SignIn(Keys{}, tablet)
			if err := test.do(store, browsers{NewCaller(here), NewCaller(onPhone), NewCaller(onTablet)}); err != nil {
				t.Fatal(err)
			}
			if revoked == test.stays {
				t.Errorf("the link of this start was revoked: %v", revoked)
			}
			store = open(home, time.now)
			if _, _, ok := store.SignInAutomatically(Keys{}, desktop); ok != test.stays {
				t.Fatalf("signed in without a password after a restart: %v, want %v", ok, test.stays)
			}
			if test.stays {
				return
			}
			store.SignIn(Keys{}, phone)
			if store.AutoSignIn() {
				t.Error("signing in on a phone switched it on")
			}
			store.SignIn(Keys{}, desktop)
			if !open(home, time.now).AutoSignIn() {
				t.Error("signing in here with the password did not switch it on again")
			}
		})
	}
}

// Nobody is signed in on this computer, but its browser would be at the next start.
func TestSigningOutOthersOnAPhoneIncludesAComputerWithoutASignIn(t *testing.T) {
	store := Open(t.TempDir())
	onPhone, _ := store.SignIn(Keys{}, phone)
	if err := store.SignOutOthers(NewCaller(onPhone)); err != nil {
		t.Fatal(err)
	}
	if store.AutoSignIn() {
		t.Error("the computer is still let in without the password")
	}
}

func TestARequestThatStartsAfterTheSignOutEndsAtOnce(t *testing.T) {
	store := Open(t.TempDir())
	session, keys := store.SignIn(Keys{}, phone)
	checked, _, ok := store.Check(keys, phone, true)
	if !ok {
		t.Fatal("refused")
	}
	if err := store.SignOut(session.ID, NewCaller(session)); err != nil {
		t.Fatal(err)
	}
	r, done := store.Track(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), checked)
	defer done()
	if r.Context().Err() == nil {
		t.Error("the request goes on")
	}
}

func TestDescribeBrowsers(t *testing.T) {
	const webkit = "Mozilla/5.0 (%) AppleWebKit/537.36 (KHTML, like Gecko) "
	agent := func(system, rest string) string { return strings.Replace(webkit, "%", system, 1) + rest }
	for text, want := range map[string][3]string{
		agent("Windows NT 10.0; Win64; x64", "Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0"):                    {"Edge", "Windows", "computer"},
		agent("Linux; Android 10; K", "Chrome/140.0.0.0 Mobile Safari/537.36"):                                  {"Chrome", "Android", "phone"},
		agent("Linux; Android 10; K", "Chrome/140.0.0.0 Safari/537.36"):                                         {"Chrome", "Android", "tablet"},
		agent("Linux; Android 10; K", "SamsungBrowser/28.0 Chrome/130.0.0.0 Mobile Safari/537.36"):              {"Samsung Internet", "Android", "phone"},
		agent("iPhone; CPU iPhone OS 19_0 like Mac OS X", "Version/19.0 Mobile/15E148 Safari/604.1"):            {"Safari", "iPhone", "phone"},
		agent("iPhone; CPU iPhone OS 19_0 like Mac OS X", "CriOS/140.0.0.0 Mobile/15E148 Safari/604.1"):         {"Chrome", "iPhone", "phone"},
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:162.0) Gecko/20100101 Firefox/162.0":                      {"Firefox", "Windows", "computer"},
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML) Version/19 Safari/605.1.": {"Safari", "macOS", "computer"},
		"<script>alert(1)</script>": {"Unknown browser", "Unknown system", "computer"},
	} {
		got := describe(text)
		if [3]string{got.Browser, got.System, got.Device} != want {
			t.Errorf("%s\n got %+v, want %v", text, got, want)
		}
	}
}
