package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// modelsDoctor builds a Doctor over temp dirs with a fixed clock.
func modelsDoctor(t *testing.T, homeDir, projectDir string, now time.Time) *Doctor {
	t.Helper()
	return NewWithDeps(homeDir, projectDir, nil, nil, fakeLooker{}, fakeRunner{}).
		WithClock(func() time.Time { return now })
}

// writeModelsOverride writes a models.json override under dir/.squadai.
func writeModelsOverride(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".squadai"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".squadai", "models.json"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckModelsCatalogFreshness_AC_7(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	// Pin the catalog date via a user override so the test is independent
	// of the embedded catalog's updated field.
	writeModelsOverride(t, home, `{"schema_version": 1, "updated": "2026-01-01"}`)
	updated := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		now  time.Time
		want CheckStatus
	}{
		{"fresh at 30 days", updated.AddDate(0, 0, 30), CheckPass},
		{"fresh at 44 days", updated.AddDate(0, 0, 44), CheckPass},
		{"stale at 46 days", updated.AddDate(0, 0, 46), CheckWarn},
		{"stale at 2 years", updated.AddDate(2, 0, 0), CheckWarn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := modelsDoctor(t, home, project, tc.now)
			r := d.checkModelsCatalogFreshness()
			if r.Status != tc.want {
				t.Errorf("status = %s, want %s (msg: %s)", r.Status, tc.want, r.Message)
			}
			if tc.want == CheckWarn && !strings.Contains(r.FixHint, "squadai models update") {
				t.Errorf("stale warning FixHint = %q, want 'squadai models update'", r.FixHint)
			}
		})
	}
}

func TestCheckModelsCatalogFreshness_InvalidOverrideWarns(t *testing.T) {
	home := t.TempDir()
	writeModelsOverride(t, home, `{"schema_version": 99}`)
	d := modelsDoctor(t, home, t.TempDir(), time.Now())
	r := d.checkModelsCatalogFreshness()
	if r.Status != CheckWarn {
		t.Errorf("invalid override status = %s, want warn", r.Status)
	}
}

func TestCheckModelsKnown(t *testing.T) {
	cases := []struct {
		name        string
		projectJSON string
		want        CheckStatus
		wantMsg     string
	}{
		{
			name:        "no project config skips",
			projectJSON: "",
			want:        CheckSkip,
		},
		{
			name:        "no concrete overrides passes",
			projectJSON: `{"version": 1}`,
			want:        CheckPass,
		},
		{
			name: "known concrete override passes",
			projectJSON: `{"version": 1, "models": {"profiles": {
				"premium": {"tier": "premium", "adapters": {"claude-code": "claude-fable-5"}}
			}}}`,
			want: CheckPass,
		},
		{
			name: "provider-qualified known model passes",
			projectJSON: `{"version": 1, "models": {"profiles": {
				"premium": {"tier": "premium", "adapters": {"opencode": "anthropic/claude-sonnet-4-6"}}
			}}}`,
			want: CheckPass,
		},
		{
			name: "unknown concrete override warns",
			projectJSON: `{"version": 1, "models": {"profiles": {
				"premium": {"tier": "premium", "adapters": {"claude-code": "claude-imaginary-99"}}
			}}}`,
			want:    CheckWarn,
			wantMsg: "claude-imaginary-99",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			if tc.projectJSON != "" {
				if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(project, ".squadai", "project.json"), []byte(tc.projectJSON), 0644); err != nil {
					t.Fatal(err)
				}
			}
			d := modelsDoctor(t, t.TempDir(), project, time.Now())
			r := d.checkModelsKnown()
			if r.Status != tc.want {
				t.Errorf("status = %s, want %s (msg: %s)", r.Status, tc.want, r.Message)
			}
			if tc.wantMsg != "" && !strings.Contains(r.Message, tc.wantMsg) {
				t.Errorf("message %q missing %q", r.Message, tc.wantMsg)
			}
		})
	}
}

func TestCheckModelsKnown_RetiredPin_AC_3(t *testing.T) {
	cases := []struct {
		name, model, wantIn string
		now                 time.Time
		want                CheckStatus
	}{
		{"already retired", "gpt-5-mini", "2026-12-11", time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), CheckWarn},
		{"retires within 60 days", "claude-opus-4-5", "2027-01-22", time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), CheckWarn},
		{"retirement far away", "claude-opus-4-5", "", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), CheckPass},
		{"current", "claude-opus-5-6", "", time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), CheckPass},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			dir := filepath.Join(project, ".squadai")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := `{"version":1,"models":{"profiles":{"p":{"tier":"premium","adapters":{"claude-code":"` + tc.model + `"}}}}}`
			if err := os.WriteFile(filepath.Join(dir, "project.json"), []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
			r := modelsDoctor(t, t.TempDir(), project, tc.now).checkModelsKnown()
			if r.Status != tc.want || !strings.Contains(r.Message, tc.wantIn) {
				t.Errorf("status=%s message=%q, want %s mentioning %q", r.Status, r.Message, tc.want, tc.wantIn)
			}
		})
	}
}

func TestCheckModelsKnown_AgentAndCommandPins_AC_3(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := `{"version":1,"agents":{"reviewer":{"description":"d","model":"gpt-5-mini"}},"commands":{"go":{"description":"d","model":"gpt-6.2-soll"}}}`
	if err := os.WriteFile(filepath.Join(project, ".squadai", "project.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	r := modelsDoctor(t, t.TempDir(), project, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)).checkModelsKnown()
	if r.Status != CheckWarn || !strings.Contains(r.Message, "gpt-5-mini (2026-12-11)") || !strings.Contains(r.Message, "gpt-6.2-soll") {
		t.Errorf("status=%s message=%q, want a warning naming the retired agent model and the unknown command model", r.Status, r.Message)
	}
}

func TestCheckModelsKnown_ShortNamesAreNotUnknown_AC_3(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := `{"version":1,"agents":{"a":{"description":"d","model":"inherit"},"b":{"description":"d","model":"opus[1m]"}},"commands":{"c":{"description":"d","model":"sonnet"}}}`
	if err := os.WriteFile(filepath.Join(project, ".squadai", "project.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := modelsDoctor(t, t.TempDir(), project, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)).checkModelsKnown(); r.Status != CheckPass {
		t.Errorf("status=%s message=%q, want pass: Claude Code resolves these names itself", r.Status, r.Message)
	}
}

func TestCheckModelsKnown_TyposWithoutADigitAreReported_AC_3(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := `{"version":1,"models":{"profiles":{"p":{"tier":"premium","adapters":{"opencode":"google/gemini-heluim","cursor":"sonnet"}}}},"agents":{"a":{"description":"d","model":"sonet"}}}`
	if err := os.WriteFile(filepath.Join(project, ".squadai", "project.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	r := modelsDoctor(t, t.TempDir(), project, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)).checkModelsKnown()
	if want := "3 configured model(s) unknown to the catalog: google/gemini-heluim, sonet, sonnet"; r.Status != CheckWarn || r.Message != want {
		t.Errorf("status=%s message=%q, want a warning %q", r.Status, r.Message, want)
	}
}
