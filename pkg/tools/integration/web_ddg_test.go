package integrationtools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

// These tests run in synctest bubbles: the clock is fake and only moves when
// every goroutine is waiting, so minutes of waiting take no real time.

// fakeDDG answers in process, without a network, and records request times.
type fakeDDG struct {
	mu      sync.Mutex
	start   time.Time
	times   []time.Duration
	queries []string
	latency time.Duration
	respond func(n int) (status int, body string)
}

func (f *fakeDDG) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.times = append(f.times, time.Since(f.start))
	f.queries = append(f.queries, req.URL.Query().Get("q"))
	n := len(f.times)
	f.mu.Unlock()
	if f.latency > 0 {
		time.Sleep(f.latency)
	}
	status, body := http.StatusOK, ddgFixture
	if f.respond != nil {
		status, body = f.respond(n)
	}
	rec := httptest.NewRecorder()
	rec.WriteHeader(status)
	_, _ = rec.WriteString(body)
	return rec.Result(), nil
}

func (f *fakeDDG) requestSeconds() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	seconds := make([]int, len(f.times))
	for i, at := range f.times {
		seconds[i] = int(at.Seconds())
	}
	return seconds
}

type countingFallback struct {
	mu    sync.Mutex
	times []time.Duration
	start time.Time
}

func (f *countingFallback) Search(context.Context, string, int, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.times = append(f.times, time.Since(f.start))
	return "Results from fallback", nil
}

func newDDGTestTool(server *fakeDDG) (*WebSearchTool, *countingFallback) {
	server.start = time.Now()
	fallback := &countingFallback{start: time.Now()}
	candidates := []searchCandidate{
		{name: "duckduckgo", provider: &DuckDuckGoSearchProvider{client: &http.Client{Transport: server}}, maxResults: 10},
		{name: "fallback", provider: fallback, maxResults: 10},
	}
	return &WebSearchTool{candidateResolver: func(string) []searchCandidate { return candidates }}, fallback
}

func searchFor(ctx context.Context, tool *WebSearchTool, query string) *ToolResult {
	return tool.Execute(ctx, map[string]any{"query": query})
}

func assertSeconds(t *testing.T, server *fakeDDG, want ...int) {
	t.Helper()
	if got := server.requestSeconds(); !slices.Equal(got, want) {
		t.Errorf("DuckDuckGo requests at %v s, want %v", got, want)
	}
}

func ddgBubble(t *testing.T, test func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		resetDDGForTest(t)
		test(t)
	})
}

func TestDDGSearchesAreSpacedByEightSeconds(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		server := &fakeDDG{}
		tool, fallback := newDDGTestTool(server)
		for i := range 4 {
			searchFor(t.Context(), tool, fmt.Sprint("query ", i))
		}
		assertSeconds(t, server, 0, 8, 16, 24)
		if len(fallback.times) != 0 {
			t.Errorf("fallback used %d times, want 0", len(fallback.times))
		}
	})
}

func TestDDGQueueLongerThanThirtySecondsUsesFallback(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		server := &fakeDDG{}
		tool, fallback := newDDGTestTool(server)
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Go(func() { searchFor(t.Context(), tool, fmt.Sprint("query ", i)) })
		}
		wg.Wait()
		assertSeconds(t, server, 0, 8, 16, 24)
		// The searches that do not fit must not wait first.
		if len(fallback.times) != 2 || fallback.times[0] != 0 || fallback.times[1] != 0 {
			t.Errorf("fallback used at %v, want twice at 0s", fallback.times)
		}
	})
}

func TestDDGCooldownGrowsWithRepeatedBlocks(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		blocked := true
		server := &fakeDDG{respond: func(int) (int, string) {
			if blocked {
				return http.StatusAccepted, "anomaly"
			}
			return http.StatusOK, ddgFixture
		}}
		tool, fallback := newDDGTestTool(server)
		query := 0
		next := func() { query++; searchFor(t.Context(), tool, fmt.Sprint("query ", query)) }

		for i, cooldown := range []time.Duration{60, 120, 240, 480, 600, 600} {
			cooldown *= time.Second
			next()
			if got := len(server.requestSeconds()); got != i+1 {
				t.Fatalf("block %d: %d requests, want %d (one per block, never repeated)", i+1, got, i+1)
			}
			time.Sleep(cooldown - time.Second)
			next()
			if got := len(server.requestSeconds()); got != i+1 {
				t.Fatalf("block %d: request sent before the %s cooldown ended", i+1, cooldown)
			}
			time.Sleep(time.Second)
		}
		if len(fallback.times) != 12 {
			t.Errorf("fallback used %d times, want 12", len(fallback.times))
		}

		// A successful search ends the series of blocks.
		blocked = false
		next()
		blocked = true
		time.Sleep(time.Minute)
		next()
		before := len(server.requestSeconds())
		time.Sleep(time.Minute)
		next()
		if got := len(server.requestSeconds()); got != before+1 {
			t.Error("cooldown did not return to 60 s after a successful search")
		}
	})
}

func TestDDGIntervalDoublesAfterBlockAndRecoversSlowly(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		server := &fakeDDG{respond: func(n int) (int, string) {
			if n <= 3 {
				return http.StatusTooManyRequests, ""
			}
			return http.StatusOK, ddgFixture
		}}
		tool, _ := newDDGTestTool(server)
		for i := range 3 {
			searchFor(t.Context(), tool, fmt.Sprint("blocked ", i))
			time.Sleep(10 * time.Minute)
		}
		for i := range 15 {
			searchFor(t.Context(), tool, fmt.Sprint("query ", i))
		}
		times := server.requestSeconds()[3:]
		var gaps []int
		for i := 1; i < len(times); i++ {
			gaps = append(gaps, times[i]-times[i-1])
		}
		// 8 -> 16 -> 30 (not 32), then 2 s less after every successful search.
		want := []int{28, 26, 24, 22, 20, 18, 16, 14, 12, 10, 8, 8, 8, 8}
		if !slices.Equal(gaps, want) {
			t.Errorf("gaps = %v, want %v", gaps, want)
		}
	})
}

func TestDDGBlockReleasesWaitingSearches(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		server := &fakeDDG{latency: time.Second, respond: func(int) (int, string) {
			return http.StatusAccepted, ""
		}}
		tool, fallback := newDDGTestTool(server)
		var wg sync.WaitGroup
		for i := range 3 {
			wg.Go(func() { searchFor(t.Context(), tool, fmt.Sprint("query ", i)) })
		}
		wg.Wait()
		assertSeconds(t, server, 0)
		for _, at := range fallback.times {
			if at != time.Second {
				t.Errorf("fallback used at %v, want 1s, right after the block", at)
			}
		}
	})
}

func TestDDGCache(t *testing.T) {
	search := func(t *testing.T, server *fakeDDG, args map[string]any, wantRequests int) {
		t.Helper()
		tool, _ := newDDGTestTool(server)
		if result := tool.Execute(t.Context(), args); result.IsError {
			t.Fatalf("search failed: %s", result.ForLLM)
		}
		if got := len(server.requestSeconds()); got != wantRequests {
			t.Errorf("%v: %d requests, want %d", args, got, wantRequests)
		}
	}

	t.Run("key and lifetime", func(t *testing.T) {
		ddgBubble(t, func(t *testing.T) {
			server := &fakeDDG{}
			search(t, server, map[string]any{"query": "go"}, 1)
			started := time.Now()
			search(t, server, map[string]any{"query": " go "}, 1)
			if waited := time.Since(started); waited != 0 {
				t.Errorf("a cached search waited %v", waited)
			}
			search(t, server, map[string]any{"query": "go", "range": "w"}, 2)
			search(t, server, map[string]any{"query": "go", "count": 3.0}, 3)
			search(t, server, map[string]any{"query": "rust"}, 4)
			time.Sleep(9 * time.Minute)
			search(t, server, map[string]any{"query": "go"}, 4)
			time.Sleep(time.Minute)
			search(t, server, map[string]any{"query": "go"}, 5)
		})
	})

	t.Run("empty and failed searches are not stored", func(t *testing.T) {
		ddgBubble(t, func(t *testing.T) {
			server := &fakeDDG{respond: func(n int) (int, string) {
				i := min(n, 3) - 1
				return []int{200, 500, 200}[i], []string{"<html></html>", "", ddgFixture}[i]
			}}
			search(t, server, map[string]any{"query": "go"}, 1)
			search(t, server, map[string]any{"query": "go"}, 2)
			search(t, server, map[string]any{"query": "go"}, 3)
			search(t, server, map[string]any{"query": "go"}, 3)
		})
	})

	t.Run("available during a cooldown", func(t *testing.T) {
		ddgBubble(t, func(t *testing.T) {
			server := &fakeDDG{respond: func(n int) (int, string) {
				return []int{200, 403, 200}[min(n, 3)-1], ddgFixture
			}}
			tool, fallback := newDDGTestTool(server)
			searchFor(t.Context(), tool, "go")
			searchFor(t.Context(), tool, "rust")
			searchFor(t.Context(), tool, "go")
			if len(server.queries) != 2 || len(fallback.times) != 1 {
				t.Errorf("requests %v, fallback %d; want go+rust and 1", server.queries, len(fallback.times))
			}
		})
	})

	t.Run("identical searches waiting together", func(t *testing.T) {
		ddgBubble(t, func(t *testing.T) {
			server := &fakeDDG{latency: time.Second}
			tool, _ := newDDGTestTool(server)
			var wg sync.WaitGroup
			for range 3 {
				wg.Go(func() { searchFor(t.Context(), tool, "go") })
			}
			wg.Wait()
			assertSeconds(t, server, 0)
		})
	})
}

func TestDDGStoppedTurnCancelsWaitingSearch(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		server := &fakeDDG{}
		tool, fallback := newDDGTestTool(server)
		searchFor(t.Context(), tool, "first")

		ctx, stop := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, stop)
		started := time.Now()
		result := searchFor(ctx, tool, "stopped")
		if waited := time.Since(started); waited != time.Second {
			t.Errorf("the search ended after %v, want 1s", waited)
		}
		if !result.IsError || !strings.Contains(result.ForLLM, "canceled") {
			t.Errorf("result = %+v, want a cancellation error", result)
		}
		if len(fallback.times) != 0 {
			t.Error("a stopped search must not continue with the next provider")
		}

		// The stopped search does not use up a place in the queue.
		searchFor(t.Context(), tool, "second")
		assertSeconds(t, server, 0, 8)
	})
}

func TestDDGBlockIsReportedToTheCaller(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		server := &fakeDDG{start: time.Now(), respond: func(int) (int, string) {
			return http.StatusOK, `<form id="challenge-form"></form>are you a robot`
		}}
		provider := &DuckDuckGoSearchProvider{client: &http.Client{Transport: server}}
		for range 2 {
			if _, err := provider.Search(t.Context(), "q", 5, ""); !errors.Is(err, errSearchProviderBlocked) {
				t.Errorf("Search() error = %v, want errSearchProviderBlocked", err)
			}
		}
		assertSeconds(t, server, 0)
	})
}

func TestWebSearchDescriptionAsksForFewerSearches(t *testing.T) {
	description := strings.ToLower((&WebSearchTool{}).Description())
	for _, want := range []string{"combine", "parallel"} {
		if !strings.Contains(description, want) {
			t.Errorf("description does not mention %q: %s", want, description)
		}
	}
}

func TestDDGCacheIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &ddgResultCache{}
		key := func(i int) ddgCacheKey { return newDDGCacheKey("", fmt.Sprint("query ", i), "", 5) }
		for i := range ddgCacheMaxEntries + 50 {
			cache.put(key(i), "result")
			time.Sleep(time.Second)
		}
		if got := len(cache.entries); got != ddgCacheMaxEntries {
			t.Errorf("entries = %d, want %d", got, ddgCacheMaxEntries)
		}
		if _, ok := cache.get(key(0)); ok {
			t.Error("the oldest entry was kept")
		}
		if _, ok := cache.get(key(ddgCacheMaxEntries + 49)); !ok {
			t.Error("the newest entry was dropped")
		}
		cache.put(key(-1), strings.Repeat("x", ddgCacheMaxBytes+1))
		if _, ok := cache.get(key(-1)); ok {
			t.Error("an oversized result was stored")
		}
	})
}

func TestDDGLimitsFollowConfig(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Tools.Web.DuckDuckGo.MinIntervalSeconds = 3
		cfg.Tools.Web.DuckDuckGo.MaxWaitSeconds = 5
		opts := WebSearchToolOptionsFromConfig(cfg)
		provider, _, err := opts.providerByName("duckduckgo")
		if err != nil {
			t.Fatal(err)
		}
		ddg := provider.(*DuckDuckGoSearchProvider)
		server := &fakeDDG{start: time.Now()}
		ddg.client = &http.Client{Transport: server}

		var wg sync.WaitGroup
		var busy atomic.Int32
		for i := range 3 {
			wg.Go(func() {
				if _, err := ddg.Search(t.Context(), fmt.Sprint("query ", i), 5, ""); errors.Is(err, errSearchProviderBusy) {
					busy.Add(1)
				}
			})
		}
		wg.Wait()
		assertSeconds(t, server, 0, 3)
		if busy.Load() != 1 {
			t.Errorf("busy searches = %d, want 1", busy.Load())
		}
	})
}

// ddgWaiting returns the number of searches that count as waiting.
func ddgWaiting() int {
	ddgLimits.mu.Lock()
	defer ddgLimits.mu.Unlock()
	return ddgLimits.waiting
}

// A search whose request may start is in l.last. If it also counted as waiting
// until acquire returned, a search that comes in between would be turned away.
func TestDDGStartedSearchDoesNotCountAsWaiting(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		ddgLimits.configure(3*time.Second, 5*time.Second)
		started := time.Now()
		var wg sync.WaitGroup
		wg.Go(func() {
			// Without its place at the head, the search stops where it gives the
			// place back: after it set l.last and before acquire returns.
			send, err := ddgLimits.acquire(t.Context(), func() bool { <-ddgLimits.head; return false })
			if !send || err != nil {
				t.Errorf("first acquire() = %v, %v; want true", send, err)
			}
		})
		synctest.Wait()
		if got := ddgWaiting(); got != 0 {
			t.Errorf("waiting = %d after the request was allowed to start, want 0", got)
		}

		wg.Go(func() {
			send, err := ddgLimits.acquire(t.Context(), func() bool { return false })
			if waited := time.Since(started); !send || err != nil || waited != 3*time.Second {
				t.Errorf("second acquire() = %v, %v after %v; want true after 3s", send, err, waited)
			}
		})
		synctest.Wait()
		ddgLimits.head <- struct{}{} // give the place back
		wg.Wait()
		if got := ddgWaiting(); got != 0 {
			t.Errorf("waiting = %d at the end, want 0", got)
		}
	})
}

func TestDDGNoSearchIsLeftWaiting(t *testing.T) {
	notCached := func() bool { return false }
	// first lets one request start, so that the next search has to wait 8 s.
	first := func(t *testing.T) {
		if send, err := ddgLimits.acquire(t.Context(), notCached); !send || err != nil {
			t.Fatalf("first acquire() = %v, %v; want true", send, err)
		}
	}
	// queue starts a search that waits at the head, so that the next one queues.
	queue := func(t *testing.T, wg *sync.WaitGroup) {
		first(t)
		wg.Go(func() { _, _ = ddgLimits.acquire(t.Context(), notCached) })
		synctest.Wait()
	}
	stopAfterSecond := func(t *testing.T) context.Context {
		ctx, stop := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, stop)
		return ctx
	}
	blockAfterSecond := func() { time.AfterFunc(time.Second, func() { ddgLimits.reportBlock() }) }

	for _, test := range []struct {
		name     string
		run      func(t *testing.T, wg *sync.WaitGroup) (bool, error)
		wantSend bool
		wantErr  error
	}{
		{"starts at once", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			return ddgLimits.acquire(t.Context(), notCached)
		}, true, nil},
		{"starts after waiting", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			first(t)
			return ddgLimits.acquire(t.Context(), notCached)
		}, true, nil},
		{"starts after queueing", func(t *testing.T, wg *sync.WaitGroup) (bool, error) {
			queue(t, wg)
			return ddgLimits.acquire(t.Context(), notCached)
		}, true, nil},
		{"cached", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			return ddgLimits.acquire(t.Context(), func() bool { return true })
		}, false, nil},
		{"stopped before", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			ctx, stop := context.WithCancel(t.Context())
			stop()
			return ddgLimits.acquire(ctx, notCached)
		}, false, context.Canceled},
		{"stopped at the head", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			first(t)
			return ddgLimits.acquire(stopAfterSecond(t), notCached)
		}, false, context.Canceled},
		{"stopped in the queue", func(t *testing.T, wg *sync.WaitGroup) (bool, error) {
			queue(t, wg)
			return ddgLimits.acquire(stopAfterSecond(t), notCached)
		}, false, context.Canceled},
		{"blocked before", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			ddgLimits.reportBlock()
			return ddgLimits.acquire(t.Context(), notCached)
		}, false, errSearchProviderCooling},
		{"blocked at the head", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			first(t)
			blockAfterSecond()
			return ddgLimits.acquire(t.Context(), notCached)
		}, false, errSearchProviderCooling},
		{"blocked in the queue", func(t *testing.T, wg *sync.WaitGroup) (bool, error) {
			queue(t, wg)
			blockAfterSecond()
			return ddgLimits.acquire(t.Context(), notCached)
		}, false, errSearchProviderCooling},
		{"busy", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			first(t)
			ddgLimits.configure(0, time.Second)
			return ddgLimits.acquire(t.Context(), notCached)
		}, false, errSearchProviderBusy},
		{"busy at the head", func(t *testing.T, _ *sync.WaitGroup) (bool, error) {
			first(t)
			return ddgLimits.acquire(t.Context(), func() bool {
				ddgLimits.configure(time.Minute, 0) // the interval grew meanwhile
				return false
			})
		}, false, errSearchProviderBusy},
	} {
		t.Run(test.name, func(t *testing.T) {
			ddgBubble(t, func(t *testing.T) {
				var wg sync.WaitGroup
				send, err := test.run(t, &wg)
				if send != test.wantSend || !errors.Is(err, test.wantErr) {
					t.Errorf("acquire() = %v, %v; want %v, %v", send, err, test.wantSend, test.wantErr)
				}
				wg.Wait()
				if got := ddgWaiting(); got != 0 {
					t.Errorf("waiting = %d at the end, want 0", got)
				}
				if got := len(ddgLimits.head); got != 0 {
					t.Errorf("head is still held")
				}
			})
		})
	}
}
