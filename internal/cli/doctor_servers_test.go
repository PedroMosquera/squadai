package cli

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/config"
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

func TestDoctor_AC_4_SaysWhyItChecksNoServer(t *testing.T) {
	home := newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", everyTool)
	says := func(flag string) string {
		var out bytes.Buffer
		err := RunDoctor([]string{flag}, &out)
		return fmt.Sprintf("%s%v", out.String(), err)
	}
	if got := says("--check=mcp.github"); !strings.Contains(got, `the setup does not use the MCP server "github"`) {
		t.Errorf("a server that the setup lacks: %s", got)
	}
	if got := says("--check=mcp.nothing"); !strings.Contains(got, `no check named "nothing"`) {
		t.Errorf("a server that does not exist: %s", got)
	}
	for _, file := range []string{config.UserConfigPath(home), config.PolicyConfigPath(project), config.ProjectConfigPath(project)} {
		was, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		writeUserFile(t, file, "{")
		for _, flag := range []string{"--category=mcp", "--check=mcp.github", "--check=mcp.context7"} {
			if got := says(flag); !strings.Contains(got, "the setup cannot be read") || !strings.Contains(got, file) || strings.HasSuffix(got, "<nil>") {
				t.Errorf("%s with a broken %s: %s", flag, file, got)
			}
		}
		if was == nil {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		writeUserFile(t, file, string(was))
	}
}
