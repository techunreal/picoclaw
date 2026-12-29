package agent

import (
	"context"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
)

const (
	// contextGuessPatience is how long a message waits for a server to say its context size.
	contextGuessPatience = time.Second
	// contextGuessPause is the time between two questions before a request.
	contextGuessPause = time.Minute
)

// guessContextWindow is the size when nobody knows it.
func guessContextWindow(defaults *config.AgentDefaults) int {
	base := defaults.MaxTokens
	if base <= 0 {
		base = 8192
	}
	return base * 4
}

// contextGuess belongs to an agent whose model did not say how much it can read, for example
// because the server was off. The server is asked again until it says it.
type contextGuess struct {
	model *config.ModelConfig
	// maxTokens is not 0 when the length of the answers depends on the size, see SwitchModel.
	maxTokens int

	mu          sync.Mutex
	asked       time.Time
	running     chan struct{} // closed when the answer is there
	window      int           // 0 until it is found
	silent      bool          // the server answers, but does not say the size
	afterAnswer bool          // was asked after an answer of the model
}

// newContextGuess returns nil when the size comes from the settings or the server, or when
// there is nobody to ask.
func newContextGuess(
	cfg *config.Config, defaults *config.AgentDefaults, model string, window, maxTokens int,
) *contextGuess {
	modelCfg := providers.FindModelConfigForContext(cfg, model)
	if modelCfg == nil || modelCfg.ContextWindow > 0 || defaults.ContextWindow > 0 ||
		window != guessContextWindow(defaults) || !providers.SupportsContextWindowDetection(modelCfg) {
		return nil
	}
	return &contextGuess{model: modelCfg, maxTokens: maxTokens}
}

// ask sends the question, unless it is on its way. The channel is closed when it is over.
func (g *contextGuess) ask(now time.Time) <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running != nil {
		return g.running
	}
	done := make(chan struct{})
	g.running, g.asked = done, now
	go func() {
		window, answered := providers.AskModelContextWindow(g.model)
		g.mu.Lock()
		defer g.mu.Unlock()
		g.window, g.silent = window, answered && window <= 0
		g.running = nil
		close(done)
	}()
	return done
}

func (a *AgentInstance) contextGuessNow() *contextGuess {
	if a.contextGuess == nil {
		return nil
	}
	return a.contextGuess.Load()
}

// findContextWindow is called before a turn. When the size is only a guess, it asks the
// server, but at most once a minute, and waits a moment for the answer. A server that is off
// must not delay every message.
func (a *AgentInstance) findContextWindow(ctx context.Context) {
	guess := a.contextGuessNow()
	if guess == nil {
		return
	}
	guess.mu.Lock()
	due := guess.window == 0 && !guess.silent && guess.running == nil && time.Since(guess.asked) >= contextGuessPause
	guess.mu.Unlock()
	if due {
		select {
		case <-guess.ask(time.Now()):
		case <-time.After(contextGuessPatience):
		case <-ctx.Done():
		}
	}
	a.adoptContextWindow(guess)
}

// askContextWindowAfterAnswer asks once more in the background: now the server runs, and some
// only know the size when the model is loaded. found is called when the size was taken over.
func (a *AgentInstance) askContextWindowAfterAnswer(found func()) {
	guess := a.contextGuessNow()
	if guess == nil {
		return
	}
	guess.mu.Lock()
	again := !guess.afterAnswer && guess.window == 0
	guess.afterAnswer = true
	guess.mu.Unlock()
	if !again {
		return
	}
	go func() {
		// One that is on its way may have started before the server did.
		guess.mu.Lock()
		running := guess.running
		guess.mu.Unlock()
		if running != nil {
			<-running
		}
		<-guess.ask(time.Now())
		if a.adoptContextWindow(guess) {
			found()
		}
	}()
}

// adoptContextWindow takes over a size that was found. It does nothing while a turn of the
// agent is running, because a turn counts with one size; the next one tries again.
func (a *AgentInstance) adoptContextWindow(guess *contextGuess) bool {
	if guess == nil {
		return false
	}
	guess.mu.Lock()
	window, hopeless := guess.window, guess.silent && guess.afterAnswer && guess.running == nil
	guess.mu.Unlock()
	if window <= 0 {
		if hopeless {
			a.contextGuess.CompareAndSwap(guess, nil)
		}
		return false
	}
	modelMu := a.modelStateMutex()
	if !modelMu.TryLock() {
		return false
	}
	defer modelMu.Unlock()
	if !a.contextGuess.CompareAndSwap(guess, nil) { // another model was chosen meanwhile
		return false
	}
	a.ContextWindow = window
	if guess.maxTokens > 0 {
		a.MaxTokens = min(guess.maxTokens, window/2)
	}
	a.storeModelSnapshotLocked()
	logger.InfoCF("agent", "Model context window detected", map[string]any{
		"agent_id": a.ID, "model": guess.model.Model, "context": window,
	})
	return true
}
