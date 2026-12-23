package server

import (
	"strings"
	"testing"
)

func TestDuplicateInstanceReturnsError(t *testing.T) {
	opts := TestServerOptions
	_, _, stop, err := TestServerOpts(opts)
	if err != nil {
		t.Fatalf("error starting first test server: %v", err)
	}
	defer stop()

	_, _, err = NewServer(opts)
	if err == nil {
		t.Fatal("expected error when starting a second server on the same ports, got nil")
	}
	if !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("expected 'already in use' error, got: %v", err)
	}
}
