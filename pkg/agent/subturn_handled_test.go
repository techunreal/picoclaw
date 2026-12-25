//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"testing"

	"github.com/sipeed/picoclaw/pkg/tools"
)

func TestReachedBackgroundResultIsNotAnOrphan(t *testing.T) {
	f := newForgetTest(t)
	log := newDeliveryLog(t, f.al)
	agent := f.al.GetRegistry().GetDefaultAgent()
	parent := newTurnState(agent, processOptions{Dispatch: DispatchRequest{SessionKey: "s"}}, turnEventScope{turnID: "p"})
	ctx := withTurnState(context.Background(), parent)
	spawn := func(handled bool) {
		if _, err := NewSubTurnSpawner(f.al).SpawnSubTurn(ctx, tools.SubTurnConfig{
			Model: "test-model", SystemPrompt: "work", Async: true, Critical: true, ResultHandled: handled,
		}); err != nil {
			t.Fatal(err)
		}
	}
	spawn(true)
	// Nobody takes this one. Reports arrive in order, so the first one would be there too.
	spawn(false)
	waitUntil(t, "a lost result was not reported", func() bool { return len(log.orphanCounts()) > 0 })
	if orphans := log.orphanCounts(); len(orphans) != 1 {
		t.Errorf("a result that its caller delivers was reported as lost: %v", orphans)
	}
}
