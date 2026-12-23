package agent

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// deliveryLog counts the events of every result by child turn.
type deliveryLog struct {
	mu        sync.Mutex
	delivered int
	orphans   map[string]int
	reasons   map[string]string
}

func newDeliveryLog(t *testing.T, al *AgentLoop) *deliveryLog {
	t.Helper()
	log := &deliveryLog{orphans: map[string]int{}, reasons: map[string]string{}}
	events, stop := subscribeRuntimeEventsForTest(t, al, 4096,
		runtimeevents.KindAgentSubTurnResultDelivered, runtimeevents.KindAgentSubTurnOrphan)
	t.Cleanup(stop)
	go func() {
		for evt := range events {
			log.mu.Lock()
			switch payload := evt.Payload.(type) {
			case SubTurnResultDeliveredPayload:
				log.delivered++
			case SubTurnOrphanPayload:
				log.orphans[payload.ChildTurnID]++
				log.reasons[payload.ChildTurnID] = payload.Reason
			}
			log.mu.Unlock()
		}
	}()
	return log
}

func (l *deliveryLog) orphanCounts() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return maps.Clone(l.orphans)
}

// waitOrphans waits until exactly the given children were reported, once each.
func (l *deliveryLog) waitOrphans(t *testing.T, children ...string) {
	t.Helper()
	want := map[string]int{}
	for _, child := range children {
		want[child] = 1
	}
	var got map[string]int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if got = l.orphanCounts(); maps.Equal(got, want) {
			return
		}
	}
	t.Fatalf("orphans = %v, want %v", got, want)
}

func newDeliveryParent(id string, buffer int) *turnState {
	ctx, cancel := context.WithCancel(context.Background())
	return &turnState{
		ctx: ctx, cancelFunc: cancel, turnID: id,
		pendingResults: make(chan *tools.ToolResult, buffer),
	}
}

// A parent that ends while results arrive must account for every one of them:
// either it reads the result or the result is reported as an orphan.
func TestDeliverSubTurnResult_RaceWithFinish(t *testing.T) {
	al, _, _, _, cleanup := newTestAgentLoop(t) //nolint:dogsled
	defer cleanup()
	log := newDeliveryLog(t, al)

	const rounds, children = 40, 20
	var mu sync.Mutex
	read := map[string]int{}
	var expected []string

	for round := range rounds {
		parent := newDeliveryParent(fmt.Sprintf("parent-%d", round), 4)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range children {
			id := fmt.Sprintf("child-%d-%d", round, i)
			expected = append(expected, id)
			wg.Go(func() {
				<-start
				deliverSubTurnResult(al, parent, id, &tools.ToolResult{ForLLM: id}, false)
			})
		}
		wg.Go(func() { // the parent reads some results and then ends
			<-start
			for range round % 12 {
				select {
				case result := <-parent.pendingResults:
					if result == nil {
						t.Error("read from a closed channel")
						return
					}
					mu.Lock()
					read[result.ForLLM]++
					mu.Unlock()
				case <-time.After(time.Second):
				}
			}
			parent.Finish(round%2 == 0)
		})
		close(start)

		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("a delivery is still blocked after the parent ended")
		}
	}

	var lost, twice []string
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		lost, twice = nil, nil
		orphans := log.orphanCounts()
		for _, id := range expected {
			switch n := read[id] + orphans[id]; {
			case n == 0:
				lost = append(lost, id)
			case n > 1:
				twice = append(twice, id)
			}
		}
		if len(lost) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(lost) > 0 || len(twice) > 0 {
		t.Errorf("%d of %d results were lost and %d were counted twice; lost: %v",
			len(lost), len(expected), len(twice), lost[:min(len(lost), 5)])
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if slices.Contains(slices.Collect(maps.Values(log.reasons)), "panic") {
		t.Error("a delivery wrote to a closed channel")
	}
}

func TestFinish_ReportsUnreadResults(t *testing.T) {
	for name, hard := range map[string]bool{"graceful": false, "hard abort": true} {
		t.Run(name, func(t *testing.T) {
			al, _, _, _, cleanup := newTestAgentLoop(t) //nolint:dogsled
			defer cleanup()
			log := newDeliveryLog(t, al)
			parent := newDeliveryParent("parent", 4)

			deliverSubTurnResult(al, parent, "read", &tools.ToolResult{ForLLM: "read"}, false)
			if result := <-parent.pendingResults; result.ForLLM != "read" {
				t.Fatalf("result = %+v", result)
			}
			deliverSubTurnResult(al, parent, "unread", &tools.ToolResult{ForLLM: "unread"}, false)
			parent.Finish(hard)
			parent.Finish(hard)
			deliverSubTurnResult(al, parent, "late", &tools.ToolResult{ForLLM: "late"}, false)
			log.waitOrphans(t, "unread", "late")
		})
	}
}

// A normal end does not call Finish, because that would also stop the children.
func TestRunTurn_ReportsResultsAfterItsEnd(t *testing.T) {
	al, agent, cleanup := newTurnCoordTestLoop(t, &simpleConvProvider{})
	defer cleanup()
	log := newDeliveryLog(t, al)

	opts := makeTestProcessOpts("parent-session")
	parent := newTurnState(agent, opts, turnEventScope{turnID: "parent", context: newTurnContext(nil, nil, nil)})
	parent.pendingResults = make(chan *tools.ToolResult, 4)
	if _, err := al.runTurn(context.Background(), parent, NewPipeline(al)); err != nil {
		t.Fatal(err)
	}
	if parent.isFinished.Load() || parent.parentEnded.Load() {
		t.Error("a normal end must not stop the children")
	}
	deliverSubTurnResult(al, parent, "late", &tools.ToolResult{ForLLM: "late"}, false)
	log.waitOrphans(t, "late")
}
