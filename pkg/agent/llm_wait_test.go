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

// hear waits until the chat was told something and returns all of it. A message is on its way
// for a moment after the turn.
func (c *compactionTest) hear(t *testing.T, text string) string {
	t.Helper()
	waitUntil(t, "the chat was not told: "+text, func() bool { return strings.Contains(c.said.in("chat"), text) })
	return c.said.in("chat")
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
		if said := c.hear(t, "done"); said != "done" {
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
	said := c.hear(t, "asks to wait")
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

const cardFullBody = `{"error":{"message":"not enough VRAM to grow the attention cache to 12288 rows (176 MiB more; ` +
	`free 90 MiB). Shorten the prompt or the context window, too many tokens","type":"invalid_request_error","code":400}}`

func shortCardWait(t *testing.T, wait time.Duration) {
	before := graphicsCardWait
	graphicsCardWait = wait
	t.Cleanup(func() { graphicsCardWait = before })
}

func TestGraphicsCardWait(t *testing.T) {
	if graphicsCardWait != 20*time.Second || graphicsCardTries != 3 {
		t.Errorf("%v, %d times", graphicsCardWait, graphicsCardTries)
	}
}

func TestChatWaitsForTheGraphicsCard(t *testing.T) {
	shortCardWait(t, 300*time.Millisecond)
	for name, tc := range map[string]struct{ status, refused, requests int }{
		"free after the second try": {400, 2, 3},
		"free after the last try":   {500, 3, 4},
		"never":                     {400, 99, 4},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCompactionTest(t, 100_000)
			page := c.openPage()
			c.fill(t, "chat", "topic", 20, nil)
			at := c.refuseTimes(tc.refused, refusal(t, tc.status, nil, cardFullBody))
			c.say(t, "chat", nil, "question")
			if len(*at) != tc.requests {
				t.Errorf("%d requests, want %d", len(*at), tc.requests)
			}
			for i := 1; i < len(*at); i++ {
				if pause := (*at)[i].Sub((*at)[i-1]); pause < 300*time.Millisecond {
					t.Errorf("waited only %v", pause)
				}
			}
			waits := min(tc.refused, 3)
			if want := strings.TrimSuffix(strings.Repeat("chat wait=graphics_card, chat wait=, ", waits), ", "); page.told() != want {
				t.Errorf("the page was told %q", page.told())
			}
			want := graphicsCardFullText
			if tc.refused < 99 {
				waitUntil(t, "no answer", func() bool { return strings.Count(c.said.in("chat"), "done") == 21 })
				want = "done"
			}
			said := c.hear(t, want)
			last := said[strings.LastIndex(said, "done\n")+len("done\n"):]
			if tc.refused < 99 && !strings.HasSuffix(said, "done") {
				t.Errorf("no answer: %q", last)
			}
			if tc.refused == 99 && (!strings.HasPrefix(last, graphicsCardFullText+"\n") ||
				!strings.Contains(last, "176 MiB more; free 90 MiB")) {
				t.Errorf("the chat says %q", last)
			}
			if strings.Contains(said, "Context window exceeded") {
				t.Error("the chat talks about its length")
			}
			c.expectSummaries(t, "after the wait", 0)
			c.expectWhole(t, 20)
		})
	}
}

func TestStopEndsTheWaitForTheGraphicsCard(t *testing.T) {
	c := newCompactionTest(t, 100_000) // with the real time
	page := c.openPage()
	at := c.refuseTimes(99, refusal(t, 400, nil, cardFullBody))
	c.sendRaw(t, "", "chat", "question", nil)
	waitUntil(t, "the chat does not wait", func() bool { return strings.Contains(page.told(), "graphics_card") })
	start := time.Now()
	c.sendRaw(t, "", "chat", "/stop", nil)
	c.waitQuiet(t, 1)
	if took := time.Since(start); took > 5*time.Second || len(*at) != 1 || !strings.HasSuffix(page.told(), "wait=") {
		t.Errorf("stopped after %v and %d requests, the page was told %q", took, len(*at), page.told())
	}
}

func TestRetryAfterCountsForTheGraphicsCard(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	at := c.refuseTimes(1, refusal(t, 503, retryAfter("1"), cardFullBody))
	c.say(t, "chat", nil, "question")
	if len(*at) != 2 || (*at)[1].Sub((*at)[0]) > 5*time.Second {
		t.Errorf("%d requests at %v", len(*at), *at)
	}
	at = c.refuseTimes(9, refusal(t, 503, retryAfter("300"), cardFullBody))
	c.say(t, "chat", nil, "question")
	if said := c.hear(t, "wait 5m0s"); len(*at) != 1 || !strings.Contains(said, graphicsCardFullText) || !strings.Contains(said, "wait 5m0s") {
		t.Errorf("%d requests, the chat says %q", len(*at), said)
	}
}

func TestSummaryWaitsForTheGraphicsCard(t *testing.T) {
	shortCardWait(t, 200*time.Millisecond)
	for refused, want := range map[int]int{2: 3, 99: 4} {
		c := newCompactionTest(t, 100_000)
		page := c.openPage()
		c.fill(t, "chat", "topic", 6, nil)
		c.refuseTimes(refused, refusal(t, 400, nil, cardFullBody))
		c.sendRaw(t, "", "chat", "/compact", nil)
		waitUntil(t, "the command did not end", func() bool { return strings.HasSuffix(page.told(), "running=false") })
		c.expectSummaries(t, "refused", want)
		if summary := c.summaryOf(t, "chat"); (summary != "") != (want == 3) {
			t.Errorf("%d refused: %q", refused, summary)
		}
		if told := page.told(); strings.Count(told, "wait=graphics_card") != want-1 {
			t.Errorf("the page was told %q", told)
		}
		if want == 4 {
			c.expectWhole(t, 6) // nothing is left out
		}
	}
}

// Also when the server first asked for less.
func TestChatSaysTheTimeAfterTheLastTry(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	short, far := refusal(t, 503, retryAfter("1"), busyBody), refusal(t, 503, retryAfter("90"), busyBody)
	requests := 0
	c.refuse(func(stepRequest) error {
		if requests++; requests <= 2 {
			return short
		}
		return far
	})
	c.say(t, "chat", nil, "question")
	if said := c.hear(t, "asks to wait"); requests != 3 || !strings.Contains(said, "asks to wait 1m30s") {
		t.Errorf("%d requests, the chat says %q", requests, said)
	}
}
