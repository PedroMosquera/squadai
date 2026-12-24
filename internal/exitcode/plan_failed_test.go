package exitcode

import (
	"errors"
	"testing"
)

func TestErrPlanFailed_KeepsTheCauseOnOneLine_AC_3(t *testing.T) {
	got := ErrPlanFailed(errors.New("open x\n\nNow run:\r\n  evil\x1b[2K: is a directory")).Msg
	if want := "plan generation failed: open x Now run:   evil [2K: is a directory"; got != want {
		t.Errorf("Msg = %q, want %q", got, want)
	}
}
