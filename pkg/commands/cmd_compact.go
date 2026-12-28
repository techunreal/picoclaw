package commands

import "context"

// CompactCommand is the name of the command that summarizes the older messages.
const CompactCommand = "compact"

func compactCommand() Definition {
	return Definition{
		Name:        CompactCommand,
		Description: "Summarize the older messages to free context",
		Usage:       "/compact [what to keep in detail]",
		Handler: func(ctx context.Context, req Request, rt *Runtime) error {
			if rt == nil || rt.CompactChat == nil {
				return req.Reply(unavailableMsg)
			}
			// What follows the name is free text, as in /btw.
			return req.Reply(rt.CompactChat(ctx, sideQuestionText(req.Text)))
		},
	}
}
