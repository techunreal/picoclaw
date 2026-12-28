package seahorse

import (
	"testing"
)

func TestSummaryKindValues(t *testing.T) {
	if SummaryKindLeaf != "leaf" {
		t.Errorf("expected SummaryKindLeaf = 'leaf', got %q", SummaryKindLeaf)
	}
	if SummaryKindCondensed != "condensed" {
		t.Errorf("expected SummaryKindCondensed = 'condensed', got %q", SummaryKindCondensed)
	}
}

func TestConstants(t *testing.T) {
	// Ordinal gap step
	if OrdinalStep != 100 {
		t.Errorf("expected OrdinalStep = 100, got %d", OrdinalStep)
	}
}
