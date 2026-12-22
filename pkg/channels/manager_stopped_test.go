package channels

import (
	"context"
	"reflect"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
)

type stoppableMockStreamer struct {
	mockStreamer
	log *[]string
}

func (s *stoppableMockStreamer) FinalizeStopped(_ context.Context, content string) error {
	*s.log = append(*s.log, "stopped:"+content)
	return nil
}

func TestGetStreamer_FinalizeStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		split   bool
		content string
		want    []string
	}{
		"plain": {false, "half", []string{"stopped:half"}},
		"split": {true, "one" + MessageSplitMarker + "tw", []string{"final:one", "stopped:tw"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestManager()
			m.config = &config.Config{Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
				SplitOnMarker: tc.split,
			}}}
			m.RecordPlaceholder("test", "123", "placeholder-1")
			var log []string
			m.channels["test"] = &mockStreamingChannel{mockMessageEditor: mockMessageEditor{
				editFn: func(context.Context, string, string, string) error { return nil },
			}, streamer: &stoppableMockStreamer{
				log: &log,
				mockStreamer: mockStreamer{finalizeFn: func(_ context.Context, content string) error {
					log = append(log, "final:"+content)
					return nil
				}},
			}}
			streamer, ok := m.GetStreamer(context.Background(), "test", "123", "")
			if !ok {
				t.Fatal("no streamer")
			}
			if err := streamer.(bus.StoppableStreamer).FinalizeStopped(context.Background(), tc.content); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(log, tc.want) {
				t.Errorf("log = %q, want %q", log, tc.want)
			}
			if _, ok := m.placeholders.Load("test:123"); ok {
				t.Error("the placeholder is still there")
			}
			// Nothing follows a stopped stream. A left marker would swallow the
			// next answer.
			if _, ok := m.streamActive.Load("test:123"); ok {
				t.Error("the final marker is still set")
			}
		})
	}
}
