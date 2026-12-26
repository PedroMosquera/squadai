package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func setupWith(name string, on bool) *domain.MergedConfig {
	part := domain.ComponentConfig{Enabled: on}
	return &domain.MergedConfig{
		Components: map[string]domain.ComponentConfig{"skills": part, "commands": part, "agents": part, "plugins": part},
		Skills:     map[string]domain.SkillDef{name: {Content: "x"}},
		Commands:   map[string]domain.CommandDef{name: {}},
		Agents:     map[string]domain.AgentDef{name: {Prompt: "x"}},
		Plugins:    map[string]domain.PluginDef{name: {Enabled: true, InstallMethod: "skill_files"}},
	}
}

func TestLeaveOut_Names(t *testing.T) {
	left := func(cfg *domain.MergedConfig) int {
		return len(cfg.Skills) + len(cfg.Commands) + len(cfg.Agents) + len(cfg.Plugins)
	}
	for _, name := range []string{"..", ".. ", "...", "../x", "a/../b", "a/..", `a\b`, `..\x`, "/etc/x", `C:\x`, "C:/x", "c:", "a\x7fb", "a\nb"} {
		cfg := setupWith(name, true)
		LeaveOut(cfg, t.TempDir())
		if left(cfg) != 0 || len(cfg.LeftOut) != 4 {
			t.Errorf("%q: %d items stay, left out %v", name, left(cfg), cfg.LeftOut)
			continue
		}
		for i, kind := range []string{"skill", "command", "agent", "plugin"} {
			if why := cfg.LeftOut[i].Why; !strings.HasPrefix(why, fmt.Sprintf("%s %q: ", kind, name)) || strings.ContainsAny(why, "\n\x7f") {
				t.Errorf("%q: the reason is %q", name, why)
			}
		}
	}
	for _, name := range []string{"code-review", "v1.2", ".hidden", "a b", "naïve", "x ", "a:b", "org/tool", "a..b", "..a", "."} {
		cfg := setupWith(name, true)
		if LeaveOut(cfg, t.TempDir()); left(cfg) != 4 || len(cfg.LeftOut) != 0 {
			t.Errorf("%q: %d items stay, left out %v", name, left(cfg), cfg.LeftOut)
		}
	}
	cfg := setupWith("../x", false)
	if LeaveOut(cfg, t.TempDir()); left(cfg) != 4 || len(cfg.LeftOut) != 0 {
		t.Errorf("parts that are off: %d items stay, left out %v", left(cfg), cfg.LeftOut)
	}
	cfg = setupWith("a\nb", false)
	if LeaveOut(cfg, t.TempDir()); left(cfg) != 0 || len(cfg.LeftOut) != 0 {
		t.Errorf("a line break in parts that are off: %d items stay, left out %v", left(cfg), cfg.LeftOut)
	}
	cfg = &domain.MergedConfig{Components: map[string]domain.ComponentConfig{"plugins": {Enabled: true}}, Plugins: map[string]domain.PluginDef{
		"../x": {Enabled: true, InstallMethod: "package"}, "a\nb": {Enabled: true, InstallMethod: "package"},
	}}
	if LeaveOut(cfg, t.TempDir()); len(cfg.Plugins) != 1 || len(cfg.LeftOut) != 1 || cfg.LeftOut[0].Name != "a\nb" {
		t.Errorf("no file is named after a package: %v, left out %v", cfg.Plugins, cfg.LeftOut)
	}
}

func TestLoadForMerge_OnlyLetsNamesOfItemsPass(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, doc string) {
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(ProjectConfigPath(dir), `{"version":1,"skills":{"a\nb":{}},"plugins":{"c\nd":{"enabled":true}}}`)
	write(PolicyConfigPath(dir), `{"version":1,"required":{"plugins":{"e\nf":{"enabled":true}}}}`)
	project, policy, err := LoadForMerge(dir)
	if err != nil || len(project.Skills) != 1 || len(policy.Required.Plugins) != 1 {
		t.Fatalf("project %+v, policy %+v, err %v", project, policy, err)
	}
	cfg := Merge(nil, project, policy)
	cfg.Components = map[string]domain.ComponentConfig{"skills": {Enabled: true}, "plugins": {Enabled: true}}
	LeaveOut(cfg, dir)
	var names []string
	for _, item := range cfg.LeftOut {
		names = append(names, item.Name)
	}
	if want := []string{"a\nb", "c\nd", "e\nf"}; !slices.Equal(names, want) {
		t.Errorf("left out %q, want %q", names, want)
	}
	for _, doc := range []string{`{"version":1,"mcp":{"a\nb":{}}}`, `{"version":1,"plugins":{"p":{"package":"a\nb"}}}`} {
		write(ProjectConfigPath(dir), doc)
		if _, _, err := LoadForMerge(dir); err == nil {
			t.Errorf("%s is accepted", doc)
		}
	}
}
