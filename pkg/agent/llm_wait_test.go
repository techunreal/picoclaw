//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// refuseTimes refuses the first requests and says when each of them came.
func (c *compactionTest) refuseTimes(times int, err error) *[]time.Time {
	var at []time.Time
	c.refuse(func(stepRequest) error {
		at = append(at, time.Now())
		if len(at) <= times {
			return err
		}
		return nil
	})
	return &at
}

func retryAfter(value string) http.Header { return http.Header{"Retry-After": {value}} }

const busyBody = `{"error":{"message":"The server is loading a model"}}`

func TestChatWaitsAsLongAsTheServerSays(t *testing.T) {
	for _, status := range []int{429, 503} {
		c := newCompactionTest(t, 100_000)
		page := c.openPage()
		at := c.refuseTimes(1, refusal(t, status, retryAfter("3"), busyBody))
		c.say(t, "chat", nil, "question")
		if len(*at) != 2 {
			t.Fatalf("%d: %d requests, want 2", status, len(*at))
		}
		if pause := (*at)[1].Sub((*at)[0]); pause < 3*time.Second || pause > 10*time.Second {
			t.Errorf("%d: waited %v, want 3s", status, pause)
		}
		if said := c.said.in("chat"); said != "done" {
			t.Errorf("%d: the chat says %q", status, said)
		}
		if told := page.told(); told != "chat wait=busy, chat wait=" {
			t.Errorf("%d: the page was told %q", status, told)
		}
	}
}

func TestChatDoesNotWaitLongerThanAMinute(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	page := c.openPage()
	at := c.refuseTimes(9, refusal(t, 503, retryAfter("120"), busyBody))
	start := time.Now()
	c.say(t, "chat", nil, "question")
	if len(*at) != 1 || time.Since(start) > 2*time.Second {
		t.Errorf("%d requests in %v", len(*at), time.Since(start))
	}
	said := c.said.in("chat")
	if !strings.Contains(said, "The server is loading a model") || !strings.Contains(said, "asks to wait 2m0s") {
		t.Errorf("the chat says %q", said)
	}
	if told := page.told(); told != "" {
		t.Errorf("the page was told %q", told)
	}
}

// Other channels have no such line. They only get the answer or the last error.
func TestOnlyTheWebChatShowsThatItWaits(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	page := c.openPage()
	c.refuseTimes(1, refusal(t, 503, retryAfter("1"), busyBody))
	c.sayAs(t, "telegram", "42", "7", "Ada", "question")
	waitUntil(t, "telegram got nothing", func() bool {
		c.said.mu.Lock()
		defer c.said.mu.Unlock()
		return len(c.said.msgs) > 0
	})
	c.said.mu.Lock()
	defer c.said.mu.Unlock()
	if len(c.said.msgs) != 1 || c.said.msgs[0].Content != "done" || page.told() != "" {
		t.Errorf("telegram got %+v, the page %q", c.said.msgs, page.told())
	}
}

func TestStopEndsTheWait(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	page := c.openPage()
	at := c.refuseTimes(9, refusal(t, 503, retryAfter("50"), busyBody))
	c.sendRaw(t, "", "chat", "question", nil)
	waitUntil(t, "the chat does not wait", func() bool { return strings.Contains(page.told(), "wait=busy") })
	start := time.Now()
	c.sendRaw(t, "", "chat", "/stop", nil)
	c.waitQuiet(t, 1)
	if took := time.Since(start); took > 5*time.Second || len(*at) != 1 {
		t.Errorf("stopped after %v and %d requests", took, len(*at))
	}
	if told := page.told(); !strings.HasSuffix(told, "chat wait=") {
		t.Errorf("the page was told %q", told)
	}
	if said := c.said.in("chat"); strings.Contains(said, "loading a model") {
		t.Errorf("the chat says %q", said)
	}
}

func TestSummaryWaitsAsLongAsTheServerSays(t *testing.T) {
	for seconds, want := range map[string]int{"3": 2, "120": 1} {
		c := newCompactionTest(t, 100_000)
		c.fill(t, "chat", "topic", 6, nil)
		at := c.refuseTimes(1, refusal(t, 503, retryAfter(seconds), busyBody))
		start := time.Now()
		_, _, err := c.compact(t, "chat", "")
		if len(*at) != want || (err == nil) != (want == 2) {
			t.Errorf("Retry-After %s: %d requests, want %d, %v", seconds, len(*at), want, err)
		}
		if took := time.Since(start); want == 2 && took < 3*time.Second || want == 1 && took > 2*time.Second {
			t.Errorf("Retry-After %s: it took %v", seconds, took)
		}
	}
}
