package deploy

import "testing"

func TestParseLaunchdState(t *testing.T) {
	output := `gui/501/langbot-x = {
	active count = 0
	path = /Users/alice/Library/LaunchAgents/langbot-x.plist
	state = spawn scheduled

	runs = 3
	last exit code = 1

	resource coalition = {
		state = active
	}
}`
	if got, want := parseLaunchdState(output), "state = spawn scheduled, runs = 3, last exit code = 1"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := parseLaunchdState(""); got != "" {
		t.Fatalf("got %q for empty output", got)
	}
}
