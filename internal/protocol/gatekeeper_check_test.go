package protocol

import "testing"

// Deliberately failing test: verifies that the PR Gatekeeper closes pull
// requests whose tests fail. This branch is never merged.
func TestGatekeeperDeliberateFailure(t *testing.T) {
	t.Fatal("intentional failure to exercise the PR Gatekeeper")
}
