package seahorse

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Assemble returns what the model reads of a conversation: the summaries as one text and the
// messages that no summary stands for. It leaves nothing out; whether that fits is for the
// caller to see.
func (a *Assembler) Assemble(ctx context.Context, convID int64, input AssembleInput) (*AssembleResult, error) {
	items, err := a.store.GetContextItems(ctx, convID)
	if err != nil {
		return nil, fmt.Errorf("get context items: %w", err)
	}
	ids, err := a.store.messageIDs(ctx, convID)
	if err != nil {
		return nil, err
	}
	result := &AssembleResult{Total: len(ids)}
	var summaries []string
	for _, item := range items {
		if item.ItemType == "summary" {
			summary, err := a.store.GetSummary(ctx, item.SummaryID)
			if err != nil {
				return nil, err
			}
			if summary.Content != "" {
				summaries = append(summaries, summary.Content)
			}
			continue
		}
		position, found := slices.BinarySearch(ids, item.MessageID)
		if !found {
			return nil, fmt.Errorf("message %d is in the context but not stored", item.MessageID)
		}
		result.Positions = append(result.Positions, position)
		if input.PositionsOnly {
			continue
		}
		msg, err := a.store.GetMessageByID(ctx, item.MessageID)
		if err != nil {
			return nil, err
		}
		result.Messages = append(result.Messages, *msg)
	}
	result.Summary = strings.Join(summaries, "\n\n")
	return result, nil
}
