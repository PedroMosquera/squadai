package domain

import "testing"

func TestOneLine_KeepsANameFromAFileOnItsLine(t *testing.T) {
	if got := OneLine("env.K\x1b[2J\nNote: all fine\u202e, é"); got != "env.K?[2J?Note: all fine?, é" {
		t.Errorf("got %q", got)
	}
}
