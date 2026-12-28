package agent

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestModelCanHaveItsOwnSummarizePercent(t *testing.T) {
	for _, tt := range []struct{ general, model, want int }{
		{0, 0, 75},
		{60, 0, 60}, // off: the setting for all models
		{60, 40, 40},
		{0, 90, 90},
		{60, 500, 100},
	} {
		cfg := &config.Config{Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
			Workspace: t.TempDir(), ModelName: "one", SummarizeTokenPercent: tt.general, ContextWindow: 1000, MaxTokens: 100,
		}}}
		for _, name := range []string{"one", "two"} {
			cfg.ModelList = append(cfg.ModelList, &config.ModelConfig{
				ModelName: name, Provider: "openai", Model: name, APIBase: "http://127.0.0.1:1/v1",
				APIKeys: config.SimpleSecureStrings("k"), Enabled: true,
			})
		}
		cfg.ModelList[1].SummarizeTokenPercent = tt.model
		agent := NewAgentInstance(nil, &cfg.Agents.Defaults, cfg, &mockProvider{})
		general := agent.ModelSnapshot().SummarizeTokenPercent
		if _, err := agent.SwitchModel(cfg, "two"); err != nil {
			t.Fatal(err)
		}
		if got := agent.ModelSnapshot().SummarizeTokenPercent; got != tt.want {
			t.Errorf("%+v: %d percent with the second model", tt, got)
		}
		if _, err := agent.SwitchModel(cfg, "one"); err != nil {
			t.Fatal(err)
		}
		if got := agent.ModelSnapshot().SummarizeTokenPercent; got != general {
			t.Errorf("%+v: %d percent with the first model, was %d", tt, got, general)
		}
		_ = agent.Close()
	}
}
