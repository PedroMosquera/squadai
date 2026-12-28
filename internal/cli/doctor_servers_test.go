package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestDoctor_AC_4_ChecksOnlyTheServersOfTheSetup(t *testing.T) {
	servers := func() string {
		var out bytes.Buffer
		_ = RunDoctor([]string{"--json", "--category=mcp"}, &out) // fails for tools this machine lacks
		return out.String()
	}
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("SENTRY_ACCESS_TOKEN", "")
	if got := servers(); strings.Contains(got, "sentry") {
		t.Errorf("without a setup nobody chose a server:\n%s", got)
	}
	initAndApply(t, "--methodology=tdd", everyTool)
	if got := servers(); strings.Contains(got, "sentry") || strings.Contains(got, `"name": "github"`) || !strings.Contains(got, "context7") {
		t.Errorf("doctor checks other servers than the two of the setup:\n%s", got)
	}
	initAndApply(t, "--methodology=tdd", everyTool, "--force", "--mcp=context7,sentry")
	if got := servers(); !strings.Contains(got, "SENTRY_ACCESS_TOKEN not set") {
		t.Errorf("doctor does not say that sentry has no token:\n%s", got)
	}
	editProject(t, project, switchOff("mcp", "sentry"))
	if got := servers(); strings.Contains(got, "sentry") {
		t.Errorf("sentry is switched off:\n%s", got)
	}
}
