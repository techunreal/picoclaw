package browser

import "testing"

func TestApprovalStore_AlwaysAllowed(t *testing.T) {
	store := NewApprovalStore()
	if store.IsAlwaysAllowed("example.com") {
		t.Fatal("a new store allows a domain")
	}
	store.AddAlwaysAllowed("https://Example.com/path")
	if !store.IsAlwaysAllowed("example.com") {
		t.Fatal("domain was not stored")
	}
}
