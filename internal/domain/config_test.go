package domain

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// ─── DefaultTeam ────────────────────────────────────────────────────────────

func TestDefaultTeam_TDD_HasSixRoles(t *testing.T) {
	team := DefaultTeam(MethodologyTDD)
	if len(team) != 6 {
		t.Errorf("TDD team len = %d, want 6", len(team))
	}
}

func TestDefaultTeam_TDD_RoleNames(t *testing.T) {
	team := DefaultTeam(MethodologyTDD)
	expectedRoles := []string{"orchestrator", "brainstormer", "planner", "implementer", "reviewer", "debugger"}
	for _, role := range expectedRoles {
		if _, ok := team[role]; !ok {
			t.Errorf("TDD team missing role %q", role)
		}
	}
}

func TestDefaultTeam_SDD_HasEightRoles(t *testing.T) {
	team := DefaultTeam(MethodologySDD)
	if len(team) != 8 {
		t.Errorf("SDD team len = %d, want 8", len(team))
	}
}

func TestDefaultTeam_SDD_RoleNames(t *testing.T) {
	team := DefaultTeam(MethodologySDD)
	expectedRoles := []string{"orchestrator", "explorer", "proposer", "spec-writer", "designer", "task-planner", "implementer", "verifier"}
	for _, role := range expectedRoles {
		if _, ok := team[role]; !ok {
			t.Errorf("SDD team missing role %q", role)
		}
	}
}

func TestDefaultTeam_Conventional_HasFourRoles(t *testing.T) {
	team := DefaultTeam(MethodologyConventional)
	if len(team) != 4 {
		t.Errorf("Conventional team len = %d, want 4", len(team))
	}
}

func TestDefaultTeam_Conventional_RoleNames(t *testing.T) {
	team := DefaultTeam(MethodologyConventional)
	expectedRoles := []string{"orchestrator", "implementer", "reviewer", "tester"}
	for _, role := range expectedRoles {
		if _, ok := team[role]; !ok {
			t.Errorf("Conventional team missing role %q", role)
		}
	}
}

func TestDefaultTeam_Empty_ReturnsNil(t *testing.T) {
	team := DefaultTeam("")
	if team != nil {
		t.Errorf("empty methodology should return nil, got %v", team)
	}
}

// ─── ProjectMeta JSON serialization ─────────────────────────────────────────

func TestProjectMeta_PackageManager_OmitemptyWhenEmpty(t *testing.T) {
	meta := ProjectMeta{
		Name:     "my-service",
		Language: "Go",
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if strings.Contains(string(data), "package_manager") {
		t.Errorf("JSON output should not contain 'package_manager' when it is empty, got: %s", data)
	}
}

func TestProjectMeta_PackageManager_PresentWhenSet(t *testing.T) {
	meta := ProjectMeta{
		Name:           "my-app",
		Language:       "TypeScript",
		PackageManager: "pnpm",
	}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if !strings.Contains(string(data), `"package_manager":"pnpm"`) {
		t.Errorf("JSON output should contain 'package_manager', got: %s", data)
	}
}

func TestDefaultTeam_OrchestratorAlwaysPresent(t *testing.T) {
	methodologies := []Methodology{MethodologyTDD, MethodologySDD, MethodologyConventional}
	for _, m := range methodologies {
		team := DefaultTeam(m)
		if _, ok := team["orchestrator"]; !ok {
			t.Errorf("methodology %q missing orchestrator role", m)
		}
	}
}

func TestDefaultTeam_AllRolesHaveSubagentMode(t *testing.T) {
	methodologies := []Methodology{MethodologyTDD, MethodologySDD, MethodologyConventional}
	for _, m := range methodologies {
		team := DefaultTeam(m)
		for name, role := range team {
			if role.Mode != "subagent" {
				t.Errorf("methodology %q role %q: Mode = %q, want %q", m, name, role.Mode, "subagent")
			}
		}
	}
}

// ─── DefaultMCPCatalog ───────────────────────────────────────────────────────

func TestDefaultMCPCatalog_ReturnsSixServers(t *testing.T) {
	catalog := DefaultMCPCatalog()
	if len(catalog) != 6 {
		t.Errorf("DefaultMCPCatalog() len = %d, want 6", len(catalog))
	}
}

func TestDefaultMCPCatalog_ExactlyTwoPreChecked(t *testing.T) {
	catalog := DefaultMCPCatalog()
	var preChecked []string
	for _, s := range catalog {
		if s.PreChecked {
			preChecked = append(preChecked, s.Name)
		}
	}
	if len(preChecked) != 2 {
		t.Errorf("expected 2 pre-checked servers, got %d: %v", len(preChecked), preChecked)
	}
}

func TestDefaultMCPCatalog_PreCheckedAreSquadaiAndContext7(t *testing.T) {
	catalog := DefaultMCPCatalog()
	preChecked := make(map[string]bool)
	for _, s := range catalog {
		if s.PreChecked {
			preChecked[s.Name] = true
		}
	}
	if !preChecked["squadai"] {
		t.Error("expected squadai to be pre-checked")
	}
	if !preChecked["context7"] {
		t.Error("expected context7 to be pre-checked")
	}
}

// TestDefaultMCPCatalog_SquadaiSelfServer pins the built-in SquadAI
// control-plane entry: local, pre-checked, and invoking the bare "squadai"
// binary so the registration keeps working after the CLI is installed on PATH.
func TestDefaultMCPCatalog_SquadaiSelfServer(t *testing.T) {
	for _, s := range DefaultMCPCatalog() {
		if s.Name != "squadai" {
			continue
		}
		tests := []struct {
			field string
			got   any
			want  any
		}{
			{"Type", s.Type, "local"},
			{"PreChecked", s.PreChecked, true},
			{"Command", s.Command, "squadai"},
			{"RequiresAuth", s.RequiresAuth, false},
			{"URL", s.URL, ""},
		}
		for _, tc := range tests {
			if tc.got != tc.want {
				t.Errorf("squadai server %s = %v, want %v", tc.field, tc.got, tc.want)
			}
		}
		if len(s.Args) != 1 || s.Args[0] != "mcp-server" {
			t.Errorf("squadai server Args = %v, want [mcp-server]", s.Args)
		}
		if !strings.Contains(s.Description, "SquadAI control plane") {
			t.Errorf("squadai server description should name the control plane, got %q", s.Description)
		}
		return
	}
	t.Fatal("squadai server not found in catalog")
}

func TestDefaultMCPCatalog_AllHaveNonEmptyNameAndDescription(t *testing.T) {
	for _, s := range DefaultMCPCatalog() {
		if s.Name == "" {
			t.Error("found server with empty Name")
		}
		if s.Description == "" {
			t.Errorf("server %q has empty Description", s.Name)
		}
	}
}

func TestDefaultMCPCatalog_AllHaveValidType(t *testing.T) {
	for _, s := range DefaultMCPCatalog() {
		if s.Type != "remote" && s.Type != "local" {
			t.Errorf("server %q has invalid Type %q", s.Name, s.Type)
		}
	}
}

func TestDefaultMCPCatalog_AllRolesHaveSkillRef(t *testing.T) {
	// Orchestrators don't have SkillRef — they coordinate. All others should.
	methodologies := []Methodology{MethodologyTDD, MethodologySDD, MethodologyConventional}
	for _, m := range methodologies {
		team := DefaultTeam(m)
		for name, role := range team {
			if name == "orchestrator" {
				continue // orchestrators are allowed to have no SkillRef
			}
			// conventional implementer also has no SkillRef (general purpose)
			if m == MethodologyConventional && name == "implementer" {
				continue
			}
			if role.SkillRef == "" {
				t.Errorf("methodology %q role %q: missing SkillRef", m, name)
			}
		}
	}
}

// ─── DefaultContextConfig MCP filters ────────────────────────────────────────

// TestDefaultContextConfig_ProfileMCPFilters pins the profile↔MCP contract:
// every built-in profile with an explicit MCP filter keeps "squadai" so a
// profile switch never silently removes agent-console access, while "review"
// and "cheap" stay MCP-free and "default" applies no filter at all.
func TestDefaultContextConfig_ProfileMCPFilters(t *testing.T) {
	profiles := DefaultContextConfig().Profiles
	tests := []struct {
		profile     string
		wantSquadai bool
		wantEmpty   bool
		wantNil     bool
	}{
		{profile: "default", wantNil: true},
		{profile: "debug", wantSquadai: true},
		{profile: "feature", wantSquadai: true},
		{profile: "docs", wantSquadai: true},
		{profile: "incident", wantSquadai: true},
		{profile: "review", wantEmpty: true},
		{profile: "cheap", wantEmpty: true},
	}
	for _, tc := range tests {
		t.Run(tc.profile, func(t *testing.T) {
			p, ok := profiles[tc.profile]
			if !ok {
				t.Fatalf("built-in profile %q missing", tc.profile)
			}
			switch {
			case tc.wantNil:
				if p.MCPServers != nil {
					t.Errorf("profile %q MCPServers = %v, want nil (no filter)", tc.profile, p.MCPServers)
				}
			case tc.wantEmpty:
				if p.MCPServers == nil || len(p.MCPServers) != 0 {
					t.Errorf("profile %q MCPServers = %v, want present-but-empty", tc.profile, p.MCPServers)
				}
			case tc.wantSquadai:
				found := false
				for _, s := range p.MCPServers {
					if s == "squadai" {
						found = true
					}
				}
				if !found {
					t.Errorf("profile %q MCPServers = %v, must keep %q", tc.profile, p.MCPServers, "squadai")
				}
			}
		})
	}
}

// ─── CuratedMCPServer auth metadata ─────────────────────────────────────────

func TestDefaultMCPCatalog_GithubRequiresAuth(t *testing.T) {
	catalog := DefaultMCPCatalog()
	for _, s := range catalog {
		if s.Name != "github" {
			continue
		}
		if !s.RequiresAuth {
			t.Error("github server: RequiresAuth should be true")
		}
		if len(s.AuthEnvVars) == 0 || s.AuthEnvVars[0] != "GITHUB_PERSONAL_ACCESS_TOKEN" {
			t.Errorf("github server: AuthEnvVars = %v, want [GITHUB_PERSONAL_ACCESS_TOKEN]", s.AuthEnvVars)
		}
		if s.SetupURL == "" {
			t.Error("github server: SetupURL should not be empty")
		}
		if s.SetupHint == "" {
			t.Error("github server: SetupHint should not be empty")
		}
		return
	}
	t.Fatal("github server not found in catalog")
}

func TestDefaultMCPCatalog_GithubUsesOfficialServerImage(t *testing.T) {
	for _, s := range DefaultMCPCatalog() {
		for _, a := range s.Args {
			if strings.Contains(a, "@modelcontextprotocol/server-github") {
				t.Errorf("catalog %s still launches the deprecated npm package: %v", s.Name, s.Args)
			}
		}
		if s.Name != "github" {
			continue
		}
		got := strings.Join(append([]string{s.Command}, s.Args...), " ")
		want := "docker run -i --rm -e GITHUB_PERSONAL_ACCESS_TOKEN ghcr.io/github/github-mcp-server:v2.0.2"
		if got != want || s.Type != "local" || s.URL != "" {
			t.Errorf("github entry = %q (type %q, url %q), want %q (type local, no url)", got, s.Type, s.URL, want)
		}
	}
}

func TestDefaultMCPCatalog_SentryRequiresAuth(t *testing.T) {
	catalog := DefaultMCPCatalog()
	for _, s := range catalog {
		if s.Name != "sentry" {
			continue
		}
		if !s.RequiresAuth {
			t.Error("sentry server: RequiresAuth should be true")
		}
		if want := []string{"SENTRY_ACCESS_TOKEN"}; !slices.Equal(s.AuthEnvVars, want) || !slices.Equal(s.RequiredEnvVars, want) {
			t.Errorf("sentry server: AuthEnvVars = %v and RequiredEnvVars = %v, want %v, the name that the server reads", s.AuthEnvVars, s.RequiredEnvVars, want)
		}
		if s.SetupURL == "" {
			t.Error("sentry server: SetupURL should not be empty")
		}
		if s.SetupHint == "" {
			t.Error("sentry server: SetupHint should not be empty")
		}
		return
	}
	t.Fatal("sentry server not found in catalog")
}

func TestDefaultMCPCatalog_NoAuthServersHaveEmptyAuthFields(t *testing.T) {
	noAuthNames := []string{"squadai", "context7", "memory", "sequential-thinking"}
	catalog := DefaultMCPCatalog()
	byName := make(map[string]CuratedMCPServer, len(catalog))
	for _, s := range catalog {
		byName[s.Name] = s
	}
	for _, name := range noAuthNames {
		s, ok := byName[name]
		if !ok {
			t.Errorf("server %q not found in catalog", name)
			continue
		}
		if s.RequiresAuth {
			t.Errorf("server %q: RequiresAuth should be false", name)
		}
		if len(s.AuthEnvVars) != 0 {
			t.Errorf("server %q: AuthEnvVars should be empty, got %v", name, s.AuthEnvVars)
		}
	}
}
