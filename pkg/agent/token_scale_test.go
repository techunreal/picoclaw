//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"math"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestTokenScaleLearnsWithinLimits(t *testing.T) {
	workspace := t.TempDir()
	s := newTokenScale(workspace)
	if got := s.tokens("m", 12000); got != 12000 {
		t.Errorf("without a measurement: %d, want the estimate", got)
	}
	s.learn("m", 12000, 8099)
	if got, want := s.tokens("m", 12000), int(math.Ceil(8099*tokenScaleMargin)); got < want-1 || got > want+1 {
		t.Errorf("after a measurement: %d, want %d", got, want)
	}
	if got := s.tokens("other", 12000); got != 12000 {
		t.Errorf("another model: %d, want the estimate", got)
	}
	// One strange answer does not change much, and none counts without limits.
	s.learn("m", 12000, 100)
	if got := s.tokens("m", 12000); got < 7000 {
		t.Errorf("after one strange answer: %d", got)
	}
	for range 100 {
		s.learn("low", 10000, 1)
		s.learn("high", 10000, 1000000)
	}
	if low, high := s.tokens("low", 1000), s.tokens("high", 1000); low != 420 || high != 2100 {
		t.Errorf("limits: %d and %d, want 420 and 2100", low, high)
	}
	s.learn("small", 100, 300)
	s.learn("none", 10000, 0)
	if s.tokens("small", 1000) != 1000 || s.tokens("none", 1000) != 1000 {
		t.Error("something was learned from too little")
	}
	// It is still known after a restart.
	if got := newTokenScale(workspace).tokens("high", 1000); got < 2000 {
		t.Errorf("after a restart: %d", got)
	}
}

func TestPromptSizeIsCorrectedByTheAnswers(t *testing.T) {
	s := newStepTest(t)
	agent := s.al.GetRegistry().GetDefaultAgent()
	question := strings.Repeat("some words ", 400)
	s.say(t, "chat", nil, question) // the answer has no usage
	key := s.chat("chat")[0].Meta.Key
	estimated := computeContextUsage(agent, key).UsedTokens

	s.model.usage = func(estimated int) *providers.UsageInfo { return &providers.UsageInfo{PromptTokens: estimated / 2} }
	s.say(t, "chat", nil, "next")
	corrected := computeContextUsage(agent, key).UsedTokens
	if want := float64(estimated) * 0.5 * tokenScaleMargin; float64(corrected) < want*0.95 || float64(corrected) > want*1.1 {
		t.Errorf("the meter says %d, want about %.0f (it was %d)", corrected, want, estimated)
	}
	s.model.usage = func(estimated int) *providers.UsageInfo {
		return &providers.UsageInfo{PromptTokens: 5, CachedPromptTokens: estimated/2 - 5}
	}
	s.say(t, "chat", nil, "and again")
	if again := computeContextUsage(agent, key).UsedTokens; again < corrected {
		t.Errorf("text from the cache is not counted: %d after %d", again, corrected)
	}
}
