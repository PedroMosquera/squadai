package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func setupPluginApply(t *testing.T, edit func(*domain.ProjectConfig)) string {
	t.Helper()
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	proj := &domain.ProjectConfig{
		Version:    1,
		Adapters:   map[string]domain.AdapterConfig{string(domain.AgentClaudeCode): {Enabled: true}},
		Components: map[string]domain.ComponentConfig{},
	}
	edit(proj)
	writeProjectFile(t, project, proj)
	t.Chdir(project)
	return project
}

func runApplyOutput(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunApply(append([]string{"--no-review"}, args...), &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestRunApply_ClaudePluginDeclarationTellsTeammatesToInstall_AC_3(t *testing.T) {
	setupPluginApply(t, func(proj *domain.ProjectConfig) {
		declareTeamPlugin(proj)
		proj.Plugins["reviewer"] = domain.PluginDef{
			Enabled:         true,
			SupportedAgents: []string{"claude-code"},
			InstallMethod:   "claude_plugin",
			PluginID:        "code-review@claude-plugins-official",
		}
		proj.Plugins["disabled"] = domain.PluginDef{
			SupportedAgents: []string{"claude-code"},
			InstallMethod:   "claude_plugin",
			PluginID:        "off@team-tools",
		}
	})

	out := runApplyOutput(t)
	for _, id := range []string{"formatter@team-tools", "code-review@claude-plugins-official"} {
		cmd := "claude plugin install " + id + " --scope project"
		if n := strings.Count(out, cmd); n != 1 {
			t.Errorf("output names %q %d times, want once:\n%s", cmd, n, out)
		}
	}
	if !strings.Contains(out, "each teammate") {
		t.Errorf("output should say each teammate runs it:\n%s", out)
	}
	if strings.Contains(out, "off@team-tools") {
		t.Errorf("disabled plugin listed:\n%s", out)
	}

	if again := runApplyOutput(t); strings.Contains(again, "claude plugin install") {
		t.Errorf("nothing was written the second time, yet:\n%s", again)
	}
}

func TestRunApply_ClaudePluginNoteNamesOnlyNewDeclarations_AC_3(t *testing.T) {
	plugin := func(id string) domain.PluginDef {
		return domain.PluginDef{Enabled: true, SupportedAgents: []string{"claude-code"}, InstallMethod: "claude_plugin", PluginID: id}
	}
	declare := func(ids ...string) func(*domain.ProjectConfig) {
		return func(proj *domain.ProjectConfig) {
			declareTeamPlugin(proj)
			for _, id := range ids {
				proj.Plugins[id] = plugin(id)
			}
		}
	}
	project := setupPluginApply(t, declare("code-review@claude-plugins-official"))
	runApplyOutput(t)
	redeclare := func(ids ...string) {
		proj := &domain.ProjectConfig{
			Version:    1,
			Adapters:   map[string]domain.AdapterConfig{string(domain.AgentClaudeCode): {Enabled: true}},
			Components: map[string]domain.ComponentConfig{},
		}
		declare(ids...)(proj)
		writeProjectFile(t, project, proj)
	}

	redeclare()
	if out := runApplyOutput(t); strings.Contains(out, "claude plugin install") {
		t.Errorf("dropping a plugin declares nothing new, yet:\n%s", out)
	}

	redeclare("linter@team-tools")
	out := runApplyOutput(t)
	if !strings.Contains(out, "claude plugin install linter@team-tools --scope project") {
		t.Errorf("the new plugin is not named:\n%s", out)
	}
	if strings.Contains(out, "install formatter@team-tools") {
		t.Errorf("an already declared plugin is named again:\n%s", out)
	}
}

func TestRunApply_RefusesPluginIDThatIsNotAName_AC_3(t *testing.T) {
	for _, id := range []string{"fmt@tools; echo pwned #", "fmt@tools\n\nNow run: echo pwned", "--help", "fmt@$(id)", "fmt@", "a@b@c"} {
		project := setupPluginApply(t, func(proj *domain.ProjectConfig) {
			declareTeamPlugin(proj)
			def := proj.Plugins["formatter"]
			def.PluginID, def.Marketplace = id, nil
			proj.Plugins["formatter"] = def
		})
		var out bytes.Buffer
		err := RunApply([]string{"--no-review"}, &out)
		if err == nil || !strings.Contains(err.Error(), "plugin_id") {
			t.Errorf("%q: err = %v, want one naming plugin_id", id, err)
		}
		if strings.Contains(out.String(), "claude plugin install") {
			t.Errorf("%q: apply printed an install command:\n%s", id, out.String())
		}
		if _, err := os.Stat(filepath.Join(project, ".claude", "settings.json")); err == nil {
			t.Errorf("%q: apply wrote .claude/settings.json", id)
		}
	}
}
