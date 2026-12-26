package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSchemaExport_LeavesAFileBehindALinkAlone(t *testing.T) {
	project, outside := t.TempDir(), filepath.Join(t.TempDir(), "mine")
	t.Chdir(project)
	writeUserFile(t, outside, "mine")
	if err := os.Mkdir("schema", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join("schema", "project.schema.json")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := RunSchemaExport([]string{"--out=schema"}, io.Discard); err == nil || readFile(t, outside) != "mine" {
		t.Errorf("want a refusal and the file untouched, got %v and %.20q", err, readFile(t, outside))
	}
	elsewhere := filepath.Join(t.TempDir(), "new")
	if err := RunSchemaExport([]string{"--out=" + elsewhere}, io.Discard); err != nil {
		t.Errorf("a folder outside the project that the user named: %v", err)
	}
}
