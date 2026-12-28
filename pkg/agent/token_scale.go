package agent

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
)

const (
	// A prompt is counted with this much more than measured, because the next one has
	// other text.
	tokenScaleMargin = 1.05
	minTokenScale    = 0.4
	maxTokenScale    = 2.0
	// Smaller prompts are mostly what the server adds itself.
	minMeasuredTokens = 500
	// How much a new measurement counts against the earlier ones.
	newMeasurementWeight = 0.3
)

// tokenScale corrects the estimated size of a prompt with what the models say that they have
// read. Every model counts differently. The file keeps the numbers over a restart; without
// them the first message would look too large and start a summary for nothing.
type tokenScale struct {
	mu     sync.Mutex
	path   string
	scales map[string]float64 // by providers.ModelKey
	saved  map[string]float64
}

func newTokenScale(workspace string) *tokenScale {
	s := &tokenScale{
		path:   filepath.Join(workspace, "state", "token_scale.json"),
		scales: make(map[string]float64), saved: make(map[string]float64),
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return s
	}
	if err := json.Unmarshal(data, &s.saved); err != nil {
		logger.WarnCF("agent", "Could not read the token counts of the models", map[string]any{"error": err.Error()})
	}
	for model, scale := range s.saved {
		s.scales[model] = min(max(scale, minTokenScale), maxTokenScale)
	}
	return s
}

// tokens returns how many tokens an estimate means for a model.
func (s *tokenScale) tokens(model string, estimated int) int {
	if s == nil {
		return estimated
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	scale, known := s.scales[model]
	if !known {
		return estimated
	}
	return int(math.Ceil(float64(estimated) * scale * tokenScaleMargin))
}

// learn takes the size of a prompt that a model reported.
func (s *tokenScale) learn(model string, estimated, reported int) {
	if s == nil || model == "" || estimated < minMeasuredTokens || reported <= 0 {
		return
	}
	measured := min(max(float64(reported)/float64(estimated), minTokenScale), maxTokenScale)
	s.mu.Lock()
	defer s.mu.Unlock()
	if known, ok := s.scales[model]; ok {
		measured = known + (measured-known)*newMeasurementWeight
	}
	s.scales[model] = measured
	if saved, ok := s.saved[model]; ok && math.Abs(saved-measured) < 0.02 {
		return
	}
	s.saved[model] = measured
	data, err := json.MarshalIndent(s.saved, "", "  ")
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(s.path), 0o700); err == nil {
			err = fileutil.WriteFileAtomic(s.path, data, 0o600)
		}
	}
	if err != nil {
		logger.WarnCF("agent", "Could not store the token counts of the models", map[string]any{"error": err.Error()})
	}
}

// learnPromptSize compares what was sent with the usage in the response.
func (ts *turnState) learnPromptSize(exec *turnExecution) {
	if exec.response == nil || exec.response.Usage == nil || exec.sentTokens == 0 {
		return
	}
	if runner, ok := exec.calledProvider.(providers.OwnToolRunner); ok && runner.RunsOwnTools() {
		return // the program adds a prompt of its own
	}
	usage := exec.response.Usage
	ts.agent.tokenScale.learn(exec.calledKey, exec.sentTokens, usage.PromptTokens+usage.CachedPromptTokens)
}

// tokens returns how many tokens an estimate means for the model of the agent.
func (a *AgentInstance) tokens(estimated int) int {
	return a.tokenScale.tokens(modelScaleKey(a.Candidates, a.Model), estimated)
}

func modelScaleKey(candidates []providers.FallbackCandidate, model string) string {
	if len(candidates) > 0 {
		return providers.ModelKey(candidates[0].Provider, candidates[0].Model)
	}
	return providers.ModelKey("", model)
}

// estimateSent counts what is about to be sent. Images are left out: their size says nothing
// about how a model counts text.
func estimateSent(messages []providers.Message, tools []providers.ToolDefinition) int {
	total := EstimateToolDefsTokens(tools)
	for _, msg := range messages {
		if len(msg.Media) > 0 {
			return 0
		}
		total += EstimateMessageTokens(msg)
	}
	return total
}
