package sshd

import (
	"testing"

	"rssh/internal/identity"
)

func TestNoAuthRequiresCustomNetKey(t *testing.T) {
	store, err := identity.LoadOrInit(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrInit: %v", err)
	}
	if _, err := NewServer(store, Options{NoAuthWithNetKey: true}); err == nil {
		t.Fatal("--no-auth with the public default NetKey must be rejected")
	}
	store.Config.NetKey = "private-cluster-secret"
	if _, err := NewServer(store, Options{NoAuthWithNetKey: true}); err != nil {
		t.Fatalf("--no-auth with a custom NetKey: %v", err)
	}
}
