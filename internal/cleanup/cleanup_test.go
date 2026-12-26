package cleanup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

const role = "# Tester\n<!-- squadai:refinement -->\n" + agents.RefinementPlaceholder + "\n<!-- /squadai:refinement -->\n"

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func refined(text string) string {
	return strings.Replace(role, agents.RefinementPlaceholder, text, 1)
}

func TestInspect_FileThatSquadAIWritesWhole(t *testing.T) {
	tests := map[string]struct {
		file              string
		recorded, created bool
		now               string
		want              Kind
	}{
		"as written":                        {file: ".claude/agents/tester.md", recorded: true, created: true, now: role, want: Delete},
		"as written, but there before":      {file: ".claude/agents/tester.md", recorded: true, now: role, want: Keep},
		"as written, with CRLF":             {file: ".claude/agents/tester.md", recorded: true, created: true, now: strings.ReplaceAll(role, "\n", "\r\n"), want: Delete},
		"changed":                           {file: ".claude/agents/tester.md", recorded: true, now: role + "mine\n", want: Keep},
		"changed and created":               {file: ".claude/agents/tester.md", recorded: true, created: true, now: role + "mine\n", want: Keep},
		"with project instructions":         {file: ".claude/agents/tester.md", recorded: true, now: refined("Use make."), want: Keep},
		"older version":                     {file: ".claude/agents/tester.md", created: true, now: role, want: Unsure},
		"older version, with instructions":  {file: ".claude/agents/tester.md", created: true, now: refined("Use make."), want: Keep},
		"no record":                         {file: ".claude/agents/tester.md", now: role, want: None},
		"skill that explains the section":   {file: ".claude/skills/x/SKILL.md", recorded: true, now: refined("an example"), want: Keep},
		"skill as written with the section": {file: ".claude/skills/x/SKILL.md", recorded: true, created: true, now: role, want: Delete},
		"file of no component":              {file: "notes/tester.md", recorded: true, created: true, now: "mine\n", want: None},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			path := filepath.Join(project, tt.file)
			write(t, path, role)
			if tt.recorded {
				if err := Record(project, []domain.PlannedAction{{TargetPath: path, Action: domain.ActionUpdate}}); err != nil {
					t.Fatal(err)
				}
			}
			if tt.created {
				if err := managed.TrackCreatedFile(project, tt.file); err != nil {
					t.Fatal(err)
				}
			}
			write(t, path, tt.now)
			got, err := Inspect(project, path)
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != tt.want {
				t.Errorf("Inspect = %v, want %v", got.Kind, tt.want)
			}
		})
	}
}

func TestApply_FileChangedAfterThePlanWasShown_Stays(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".claude", "agents", "tester.md")
	write(t, path, role)
	if err := errors.Join(managed.TrackCreatedFile(project, ".claude/agents/tester.md"), Record(project, []domain.PlannedAction{{TargetPath: path, Action: domain.ActionCreate}})); err != nil {
		t.Fatal(err)
	}
	if removal, err := Inspect(project, path); err != nil || removal.Kind != Delete {
		t.Fatalf("precondition: the plan deletes the file, got %v (%v)", removal.Kind, err)
	}
	write(t, path, role+"mine\n")
	if err := Apply(project, domain.PlannedAction{TargetPath: path}); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != role+"mine\n" {
		t.Errorf("the file holds %q (%v)", body, err)
	}
}

func TestApply_DeletedFile_LeavesNoEmptyFolderAndNoRecord(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".claude", "agents", "tester.md")
	write(t, path, role)
	if err := errors.Join(managed.TrackCreatedFile(project, ".claude/agents/tester.md"), Record(project, []domain.PlannedAction{{TargetPath: path, Action: domain.ActionCreate}})); err != nil {
		t.Fatal(err)
	}
	if err := Apply(project, domain.PlannedAction{TargetPath: path}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, ".claude")); !os.IsNotExist(err) {
		t.Errorf("the empty folder is still there (%v)", err)
	}
	if files, err := managed.ListRecordedFiles(project); err != nil || len(files) != 0 {
		t.Errorf("still on record: %v (%v)", files, err)
	}
}

func TestApply_WithoutARecord_DeletesOnlyWhatThePlanSaw(t *testing.T) {
	for name, tt := range map[string]struct {
		digest string
		stays  bool
	}{
		"plan did not recognize the content": {digest: "", stays: true},
		"plan saw other content":             {digest: managed.Digest([]byte("other")), stays: true},
		"plan saw this content":              {digest: managed.Digest([]byte(role)), stays: false},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			path := filepath.Join(project, ".claude", "agents", "tester.md")
			write(t, path, role)
			if err := managed.TrackCreatedFile(project, ".claude/agents/tester.md"); err != nil {
				t.Fatal(err)
			}
			if err := Apply(project, domain.PlannedAction{TargetPath: path, Digest: tt.digest}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); os.IsNotExist(err) == tt.stays {
				t.Errorf("stays = %v, want %v", !os.IsNotExist(err), tt.stays)
			}
		})
	}
}

func TestEntry_Same(t *testing.T) {
	dir := t.TempDir()
	upper, lower := filepath.Join(dir, "roles", "Helper.md"), filepath.Join(dir, "roles", "helper.md")
	write(t, upper, "upper")
	write(t, lower, "lower")
	inFolder, toFile := filepath.Join(dir, "linked"), filepath.Join(dir, "roles", "link.md")
	if err := os.Symlink(filepath.Join(dir, "roles"), inFolder); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := os.Symlink(lower, toFile); err != nil {
		t.Fatal(err)
	}
	now, err := os.ReadFile(upper)
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		other string
		want  bool
	}{
		"through a linked folder":          {filepath.Join(inFolder, "helper.md"), true},
		"a link to the file":               {toFile, false},
		"a name that differs only in case": {upper, string(now) == "lower"},
	} {
		a, okA := EntryOf(lower)
		b, okB := EntryOf(tt.other)
		if !okA || !okB || a.Same(b) != tt.want {
			t.Errorf("%s: Same = %v, want %v", name, a.Same(b), tt.want)
		}
	}
	if _, ok := EntryOf(filepath.Join(dir, "none")); ok {
		t.Error("there is no such entry")
	}
}
