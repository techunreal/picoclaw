package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/common"
)

func newDefaultStreamingLoop(
	t *testing.T, modelJSON string, channelStreaming bool, provider providers.LLMProvider,
) (*AgentLoop, *recordingStreamer) {
	t.Helper()
	cfg := newConfiguredStreamingTestConfig(t, channelStreaming, false, nil)
	cfg.Agents.Defaults.LLMRetryBackoffSecs = 1
	cfg.ModelList = nil
	if modelJSON != "" {
		model := &config.ModelConfig{}
		if err := json.Unmarshal([]byte(modelJSON), model); err != nil {
			t.Fatal(err)
		}
		cfg.ModelList = append(cfg.ModelList, model)
	}
	streamer := &recordingStreamer{}
	msgBus := bus.NewMessageBus()
	msgBus.SetStreamDelegate(configuredStreamingDelegate{streamer: streamer})
	return NewAgentLoop(cfg, msgBus, provider), streamer
}

func TestModelsStreamUnlessDisabled(t *testing.T) {
	const model = `{"model_name":"test-model","provider":"openai","model":"test-model"%s}`
	for _, tc := range []struct {
		name, streaming string
		channel         bool
		wantStream      bool
	}{
		{"no setting", ``, true, true},
		{"empty setting", `,"streaming":{}`, true, true},
		{"explicit true", `,"streaming":{"enabled":true}`, true, true},
		{"explicit false", `,"streaming":{"enabled":false}`, true, false},
		{"channel switched off", ``, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &configuredStreamingProvider{}
			al, _ := newDefaultStreamingLoop(t, fmt.Sprintf(model, tc.streaming), tc.channel, provider)
			runConfiguredStreamingTurn(t, al, "pico")
			if streamed := provider.streamCalls == 1 && provider.chatCalls == 0; streamed != tc.wantStream {
				t.Errorf("stream calls %d, chat calls %d; want streaming = %v",
					provider.streamCalls, provider.chatCalls, tc.wantStream)
			}
		})
	}
	t.Run("model outside the model list", func(t *testing.T) {
		provider := &configuredStreamingProvider{}
		al, _ := newDefaultStreamingLoop(t, "", true, provider)
		runConfiguredStreamingTurn(t, al, "pico")
		if provider.streamCalls != 1 {
			t.Errorf("stream calls = %d, want 1", provider.streamCalls)
		}
	})
}

const plainModel = `{"model_name":"test-model","provider":"openai","model":"test-model"}`

func TestStreamErrorsThatMustNotSendASecondRequest(t *testing.T) {
	status := func(code int) error { return &common.HTTPError{StatusCode: code, BodyPreview: "refused"} }
	for _, tc := range []struct {
		name      string
		err       error
		wantRetry bool // the existing retry loop tries again after its pause
	}{
		{"401", status(401), false},
		{"402", status(402), false},
		{"403", status(403), false},
		{"429", status(429), true},
		{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, true},
		{"connection closed", fmt.Errorf("streaming read error: %w", io.ErrUnexpectedEOF), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := &configuredStreamingProvider{streamPlan: []configuredStreamingCall{{err: tc.err}}}
			al, streamer := newDefaultStreamingLoop(t, plainModel, true, provider)
			got, err := al.runAgentLoop(context.Background(), al.GetRegistry().GetDefaultAgent(),
				configuredStreamingProcessOptions("pico"))
			if provider.chatCalls != 0 {
				t.Errorf("%d normal requests followed the failed stream, want 0", provider.chatCalls)
			}
			wantStreams := 1
			if tc.wantRetry {
				wantStreams = 2
			}
			if provider.streamCalls != wantStreams {
				t.Errorf("stream requests = %d, want %d", provider.streamCalls, wantStreams)
			}
			if tc.wantRetry && (err != nil || got != "stream response") {
				t.Errorf("after the retry: %q, %v", got, err)
			}
			if !tc.wantRetry && !errors.Is(err, tc.err) {
				t.Errorf("error = %v, want %v", err, tc.err)
			}
			if streamer.canceled == 0 {
				t.Error("the failed stream was left open")
			}
		})
	}
}

func TestStreamingNotSupportedFallsBackToNormalRequest(t *testing.T) {
	for _, streamErr := range []error{
		&common.HTTPError{StatusCode: 400, BodyPreview: "stream is not supported"},
		&common.HTTPError{StatusCode: 404}, &common.HTTPError{StatusCode: 405},
		&common.HTTPError{StatusCode: 422}, &common.HTTPError{StatusCode: 501},
		errors.New("failed to decode stream event"),
	} {
		provider := &configuredStreamingProvider{streamPlan: []configuredStreamingCall{{err: streamErr}}}
		al, _ := newDefaultStreamingLoop(t, plainModel, true, provider)
		if got := runConfiguredStreamingTurn(t, al, "pico"); got != "chat response" {
			t.Errorf("%v: response = %q, want the normal response", streamErr, got)
		}
		if provider.streamCalls != 1 || provider.chatCalls != 1 {
			t.Errorf("%v: stream %d, chat %d, want 1 and 1", streamErr, provider.streamCalls, provider.chatCalls)
		}
	}
}

func TestDefaultStreamingWithReasoningAndToolCall(t *testing.T) {
	provider := &configuredStreamingProvider{eventPlan: []configuredStreamingEventCall{
		{
			chunks: []providers.StreamChunk{{ReasoningContent: "which tool"}},
			response: &providers.LLMResponse{
				ReasoningContent: "which tool",
				ToolCalls: []providers.ToolCall{{
					ID: "call-1", Name: "tool_limit_test_tool", Arguments: map[string]any{"value": "x"},
				}},
			},
		},
		{
			chunks: []providers.StreamChunk{{ReasoningContent: "done"}, {Content: "ans"}, {Content: "answer"}},
			response: &providers.LLMResponse{
				Content: "answer", ReasoningContent: "done",
				Usage: &providers.UsageInfo{PromptTokens: 7, CompletionTokens: 3},
			},
		},
	}}
	al, streamer := newDefaultStreamingLoop(t, plainModel, true, provider)
	al.GetRegistry().GetDefaultAgent().Tools.Register(&toolLimitTestTool{})
	if got := runConfiguredStreamingTurn(t, al, "pico"); got != "answer" {
		t.Errorf("response = %q, want answer", got)
	}
	if provider.streamCalls != 2 || provider.chatCalls != 0 {
		t.Errorf("stream %d, chat %d, want 2 and 0", provider.streamCalls, provider.chatCalls)
	}
	if fmt.Sprint(streamer.reasoningUpdates) != "[which tool done]" || fmt.Sprint(streamer.updates) != "[ans answer]" {
		t.Errorf("reasoning %v, content %v", streamer.reasoningUpdates, streamer.updates)
	}
}

// The stream and the normal request need the same room on the graphics card.
func TestFullGraphicsCardIsNotAskedAgainAtOnce(t *testing.T) {
	for _, err := range []error{
		&common.HTTPError{StatusCode: 400, BodyPreview: "not enough VRAM to grow the attention cache"},
		&common.HTTPError{StatusCode: 503, BodyPreview: "loading", RetryAfter: time.Second},
	} {
		if streamErrorAllowsNormalRequest(t.Context(), err) {
			t.Errorf("%v: asked again without a stream", err)
		}
	}
}
