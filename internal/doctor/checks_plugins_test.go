package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func pluginDoctor(t *testing.T, settings, local, installed string) *Doctor {
	t.Helper()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"settings.json": settings, "settings.local.json": local} {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(project, ".claude", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runner := fakeRunner{outputs: map[string][]byte{"claude plugin list --json": []byte(installed)}}
	if installed == "" {
		runner = fakeRunner{errors: map[string]error{"claude plugin list --json": errors.New("exit 1")}}
	}
	return NewWithDeps(t.TempDir(), project, nil, nil, fakeLooker{}, runner)
}

func TestCheckClaudePlugins_AC_3(t *testing.T) {
	const declared = `{"enabledPlugins":{"fmt@tools":true,"lint@tools":true,"off@tools":false}}`
	tests := []struct {
		name, settings, local, installed string
		want                             CheckStatus
		names, omits                     []string
	}{
		{"missing one", declared, "", `[{"id":"fmt@tools","scope":"project"}]`, CheckWarn, []string{"claude plugin install lint@tools --scope project"}, []string{"fmt@tools", "off@tools"}},
		{"all installed", declared, "", `[{"id":"fmt@tools"},{"id":"lint@tools"}]`, CheckPass, nil, []string{"claude plugin install"}},
		{"turned off locally", declared, `{"enabledPlugins":{"lint@tools":false}}`, `[{"id":"fmt@tools"}]`, CheckPass, nil, []string{"lint@tools"}},
		{"declared without a marketplace", `{"enabledPlugins":{"fmt":true}}`, "", `[{"id":"fmt@tools"}]`, CheckPass, nil, nil},
		{"enabled with options", `{"enabledPlugins":{"fmt@tools":["^1.0.0"]}}`, "", `[]`, CheckWarn, []string{"fmt@tools"}, nil},
		{"list fails", declared, "", "", CheckSkip, nil, []string{"claude plugin install"}},
		{"unsafe name", `{"enabledPlugins":{"x@y; echo pwned":true}}`, "", `[]`, CheckWarn, []string{`"x@y; echo pwned"`}, []string{"claude plugin install"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := pluginDoctor(t, tt.settings, tt.local, tt.installed).checkClaudePlugins()
			if len(got) != 1 {
				t.Fatalf("%d results, want 1", len(got))
			}
			text := got[0].Message + "\n" + got[0].Detail + "\n" + got[0].FixHint
			if got[0].Status != tt.want {
				t.Errorf("status = %s, want %s: %s", got[0].Status, tt.want, text)
			}
			for _, s := range tt.names {
				if !strings.Contains(text, s) {
					t.Errorf("%q missing from:\n%s", s, text)
				}
			}
			for _, s := range tt.omits {
				if strings.Contains(text, s) {
					t.Errorf("%q should not appear in:\n%s", s, text)
				}
			}
		})
	}
}

func TestCheckClaudePlugins_NothingDeclaredRunsNothing_AC_3(t *testing.T) {
	if got := pluginDoctor(t, `{"enabledPlugins":{"off@tools":false}}`, "", "").checkClaudePlugins(); got != nil {
		t.Errorf("got %v, want no result", got)
	}
}

func TestDoctorRun_ReportsMissingClaudePlugins_AC_3(t *testing.T) {
	d := pluginDoctor(t, `{"enabledPlugins":{"fmt@tools":true}}`, "", `[]`)
	if err := os.MkdirAll(filepath.Join(d.homeDir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	d.adapters = []domain.Adapter{claude.NewWithDeps(func(string) (string, error) { return "/bin/claude", nil }, os.Stat)}
	results, err := d.Run(context.Background(), Options{Check: "agents.claude.plugins"})
	if err != nil || len(results) != 1 || results[0].Status != CheckWarn {
		t.Errorf("results = %v (%v), want one warning", results, err)
	}
}

func TestCheckClaudePlugins_LeavesALinkOutOfTheProjectAlone(t *testing.T) {
	d := pluginDoctor(t, "", "", `[]`)
	outside := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(outside, []byte(`{"enabledPlugins":{"private@market":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(d.projectDir, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if got := d.checkClaudePlugins(); len(got) != 0 {
		t.Errorf("results = %+v, want none", got)
	}
}
