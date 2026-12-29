package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// Why the web chat says that it waits: the server asked for it, or has no room on its
// graphics card.
const (
	waitBusy         = "busy"
	waitGraphicsCard = "graphics_card"
)

// graphicsCardWait is the wait for room on the graphics card, and graphicsCardTries how often
// a request is sent again.
var graphicsCardWait = 20 * time.Second

const (
	graphicsCardTries    = 3
	graphicsCardFullText = "The graphics card is full. Close other programs that use it and try again."
)

// maxServerWait is how long PicoClaw waits at most when a server asks for it.
const maxServerWait = time.Minute

// retryWait returns how long to wait before a request is sent again, and what the web chat
// says meanwhile. usual is the wait when the server does not ask for one. The error is not nil
// when the server asks for more than a user would wait for.
func retryWait(err error, usual time.Duration) (wait time.Duration, reason string, tooLong error) {
	switch asked := providers.RetryAfter(err); {
	case asked > maxServerWait:
		return 0, "", fmt.Errorf("%w\nThe server asks to wait %s before the next request.", err, asked.Round(time.Second))
	case providers.IsGraphicsCardFull(err):
		if asked > 0 {
			return asked, waitGraphicsCard, nil
		}
		return graphicsCardWait, waitGraphicsCard, nil
	case asked > 0:
		return asked, waitBusy, nil
	}
	return usual, "", nil
}

// waitForServer waits before a request is sent again. Only the web chat shows that, and only
// for a turn of the chat itself, not for one of a sub-agent.
func (al *AgentLoop) waitForServer(ctx context.Context, ts *turnState, wait time.Duration, reason string) error {
	show := func(reason string) {
		if ts.opts.NoHistory || ts.chatID == "" || al.channelManager == nil {
			return
		}
		if target, ok := al.channelManager.GetChannel(ts.channel); ok {
			if page, ok := target.(channels.ServerWaitCapable); ok {
				page.ServerWait(ts.chatID, reason)
			}
		}
	}
	if reason != "" {
		show(reason)
		defer show("")
	}
	return sleepWithContext(ctx, wait)
}
