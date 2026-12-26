package pluginsdk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoveAndStage_NeverLeaveTheProject(t *testing.T) {
	for _, name := range []string{".squadai/plugins", ".squadai"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
			victims := []string{filepath.Join(outside, "Documents", "a"), filepath.Join(outside, "plugins", "Documents", "a"),
				filepath.Join(outside, ".staging-Documents-new", "a"), filepath.Join(outside, "plugins", ".staging-Documents-new", "a")}
			for _, victim := range victims {
				if err := os.MkdirAll(filepath.Dir(victim), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(victim, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(project, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Skipf("no symbolic links here: %v", err)
			}
			if err := Remove(project, "Documents"); err == nil || !strings.Contains(err.Error(), "leads out of the project") {
				t.Errorf("Remove must refuse and say why, got %v", err)
			}
			if _, err := Stage(project, "git:"+filepath.Join(root, "missing", "Documents-new")); err == nil || !strings.Contains(err.Error(), "leads out of the project") {
				t.Errorf("Stage must refuse and say why, got %v", err)
			}
			for _, victim := range victims {
				if _, err := os.Stat(victim); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

func TestRemove_InAFolderLinkedInsideTheProject(t *testing.T) {
	project := t.TempDir()
	plugin := filepath.Join(project, "tools", "x")
	if err := os.MkdirAll(plugin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../tools", filepath.Join(project, ".squadai", "plugins")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := Remove(project, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plugin); !os.IsNotExist(err) {
		t.Errorf("the plugin is still there: %v", err)
	}
}
