package tui

import (
	"os"
	"testing"
)

func TestIsTTY_AC_9_TheNullDeviceIsNoTerminal(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	stdout := os.Stdout
	t.Cleanup(func() { os.Stdout = stdout })
	os.Stdout = null
	if IsTTY() {
		t.Error("apply would open its review where nobody can see or answer it")
	}
}
