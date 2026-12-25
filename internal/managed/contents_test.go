package managed

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompareContent(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, ".claude", "agents", "a.md")
	if err := RecordContents(project, map[string][]byte{path: []byte("one\ntwo\n")}); err != nil {
		t.Fatal(err)
	}
	for body, want := range map[string]ContentRecord{
		"one\ntwo\n":     {Known: true, Same: true},
		"one\r\ntwo\r\n": {Known: true, Same: true},
		"one\nthree\n":   {Known: true},
	} {
		if got, err := CompareContent(project, path, []byte(body)); err != nil || got != want {
			t.Errorf("CompareContent(%q) = %+v, %v, want %+v", body, got, err, want)
		}
	}
	if got, err := CompareContent(project, path+"x", []byte("one\ntwo\n")); err != nil || got != (ContentRecord{}) {
		t.Errorf("a file without a record gives %+v, %v", got, err)
	}
}

func TestListRecordedFiles_LeavesOutWhatIsOutsideTheProject(t *testing.T) {
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	const doc = `{"version":1,"created_files":["a.md","../b.md"],"managed_files":{"c.json":{"managed_keys":["k"]},"../d.json":{"managed_keys":["k"]}},"contents":{"e.md":"0","../../f.md":"0","a.md":"0"}}`
	if err := os.WriteFile(SidecarPath(project), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ListRecordedFiles(project)
	if want := []string{"a.md", "c.json", "e.md"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("ListRecordedFiles = %v, %v, want %v", got, err, want)
	}
}

func TestForgetKeys_KeepsTheOtherKeys(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "x.json")
	for _, key := range []string{"mcp", "agent"} {
		if err := WriteManagedEntries(project, "x.json", key, []string{"one"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ForgetKeys(project, path, "mcp"); err != nil {
		t.Fatal(err)
	}
	if _, tracked, err := ReadManagedEntries(project, "x.json", "mcp"); err != nil || tracked {
		t.Errorf("mcp is still on record (%v)", err)
	}
	if names, tracked, err := ReadManagedEntries(project, "x.json", "agent"); err != nil || !tracked || !slices.Equal(names, []string{"one"}) {
		t.Errorf("the record of agent is gone: %v, %v", names, err)
	}
}
