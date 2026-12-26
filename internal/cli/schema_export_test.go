package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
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

func TestSchemaExport_LeavesAFileBehindALinkAloneHoweverTheFolderIsNamed(t *testing.T) {
	real, outside := t.TempDir(), filepath.Join(t.TempDir(), "mine")
	project := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(real, project); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	writeUserFile(t, outside, "mine")
	for _, dir := range []string{"schema", "docs", ".git"} {
		if err := os.Mkdir(filepath.Join(real, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(real, "schema", "project.schema.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(real, "linked")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, out string }{
		{real, "schema"}, {real, filepath.Join(project, "schema")}, {project, filepath.Join(real, "schema")},
		{real, filepath.Join(filepath.Dir(real), strings.ToUpper(filepath.Base(real)), "schema")},
		{filepath.Join(real, "docs"), "../schema"}, {filepath.Join(real, "docs"), "../linked"}, {t.TempDir(), filepath.Join(real, "schema")},
	} {
		t.Chdir(c.from)
		if _, err := os.Stat(c.out); err != nil {
			continue // this disk tells the letter case apart
		}
		if err := RunSchemaExport([]string{"--out=" + c.out}, io.Discard); err == nil {
			t.Errorf("--out=%s from %s: no refusal", c.out, c.from)
		}
		if got := readFile(t, outside); got != "mine" {
			t.Errorf("--out=%s from %s wrote behind the link: %.20q", c.out, c.from, got)
			writeUserFile(t, outside, "mine")
		}
	}
	if err := RunSchemaExport([]string{"--out=" + filepath.Join(real, "new")}, io.Discard); err != nil {
		t.Errorf("a plain folder: %v", err)
	}
}
