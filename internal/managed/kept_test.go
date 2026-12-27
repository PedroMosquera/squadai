package managed

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const role = "agents/verifier.md"

func recorded(t *testing.T, project, content string) {
	t.Helper()
	if err := TrackCreatedFile(project, role); err != nil {
		t.Fatal(err)
	}
	if err := RecordContents(project, map[string][]byte{role: []byte(content)}); err != nil {
		t.Fatal(err)
	}
}

func sidecar(t *testing.T, project string) string {
	t.Helper()
	data, err := os.ReadFile(SidecarPath(project))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func isKept(t *testing.T, project string) {
	t.Helper()
	for _, content := range []string{"SquadAI's text", "a newer text", "the user's text"} {
		if got, err := CompareContent(project, role, []byte(content)); err != nil || got != (ContentRecord{Kept: true}) {
			t.Errorf("%q is on record as %+v (%v), want only that the user keeps the file", content, got, err)
		}
	}
	if created, err := ListCreatedFiles(project); err != nil || slices.Contains(created, role) {
		t.Errorf("created files = %v (%v), want none: remove deletes them", created, err)
	}
}

func TestKeepFiles_C_1_WinsOverEverythingElseOnRecord(t *testing.T) {
	kept, other := t.TempDir(), t.TempDir()
	recorded(t, kept, "SquadAI's text")
	if err := KeepFiles(kept, []string{filepath.Join(kept, role)}); err != nil {
		t.Fatal(err)
	}
	isKept(t, kept)
	if text := sidecar(t, kept); strings.Count(text, role) != 1 {
		t.Errorf("an older version would still take the file for SquadAI's:\n%s", text)
	}
	recorded(t, other, "a newer text")

	for name, sides := range map[string][2]string{
		"kept by us":                               {sidecar(t, kept), sidecar(t, other)},
		"kept by them":                             {sidecar(t, other), sidecar(t, kept)},
		"kept by us, only they know who made it":   {`{"kept": {"` + role + `": false}}` + "\n", sidecar(t, other)},
		"kept by both, only they know who made it": {`{"kept": {"` + role + `": false}}` + "\n", sidecar(t, kept)},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(SidecarPath(project)), 0755); err != nil {
				t.Fatal(err)
			}
			conflict := "<<<<<<< HEAD\n" + sides[0] + "=======\n" + sides[1] + ">>>>>>> theirs\n"
			if err := os.WriteFile(SidecarPath(project), []byte(conflict), 0644); err != nil {
				t.Fatal(err)
			}
			isKept(t, project)
			if err := SettleConflict(project); err != nil {
				t.Fatal(err)
			}
			isKept(t, project)
			if err := RecordContents(project, map[string][]byte{role: []byte("SquadAI's text again")}); err != nil {
				t.Fatal(err)
			}
			if created, err := ListCreatedFiles(project); err != nil || !slices.Contains(created, role) {
				t.Errorf("created files = %v (%v), want the role: SquadAI made it", created, err)
			}
		})
	}
}

func TestKeepFiles_C_2_EndsWhenSquadAIWritesTheFileAgain(t *testing.T) {
	project := t.TempDir()
	recorded(t, project, "SquadAI's text")
	if err := KeepFiles(project, []string{role}); err != nil {
		t.Fatal(err)
	}
	recorded(t, project, "a newer text")
	want := ContentRecord{Created: true, Known: true, Same: true}
	if got, err := CompareContent(project, role, []byte("a newer text")); err != nil || got != want {
		t.Errorf("on record as %+v (%v), want %+v", got, err, want)
	}
}

func TestKeepFiles_C_2_EndsWhenSquadAICreatesTheFileAgain(t *testing.T) {
	project := t.TempDir()
	recorded(t, project, "SquadAI's text")
	if err := KeepFiles(project, []string{role}); err != nil {
		t.Fatal(err)
	}
	if err := TrackCreatedFile(project, role); err != nil {
		t.Fatal(err)
	}
	if kept, err := ListKept(project); err != nil || len(kept) != 0 {
		t.Errorf("kept = %v (%v), want none", kept, err)
	}
}

func TestListKept_LeavesOutWhatIsOutsideTheProject(t *testing.T) {
	project := t.TempDir()
	if err := KeepFiles(project, []string{role}); err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(sidecar(t, project), role, "../"+role, 1)
	if err := os.WriteFile(SidecarPath(project), []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	if kept, err := ListKept(project); err != nil || len(kept) != 0 {
		t.Errorf("kept = %v (%v), want none", kept, err)
	}
}
