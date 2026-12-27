package governance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditLog_NeverLeavesTheProject(t *testing.T) {
	for _, name := range []string{".squadai/audit.log", ".squadai"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
			victim := filepath.Join(outside, auditLogFile)
			for _, dir := range []string{outside, filepath.Dir(filepath.Join(project, name))} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			// Large enough to be moved away by the rotation.
			if err := os.WriteFile(victim, make([]byte, maxLogSize), 0o600); err != nil {
				t.Fatal(err)
			}
			target := victim
			if name == ".squadai" {
				target = outside
			}
			if err := os.Symlink(target, filepath.Join(project, name)); err != nil {
				t.Skipf("no symbolic links here: %v", err)
			}
			if err := OpenAuditLog(project).Append(Event{Kind: KindPluginRemove}); err == nil || !strings.Contains(err.Error(), "leads out of the project") {
				t.Errorf("want a refusal that says why, got %v", err)
			}
			if info, err := os.Stat(victim); err != nil || info.Size() != maxLogSize {
				t.Errorf("the file outside changed: %v %v", info, err)
			}
			if _, err := os.Lstat(filepath.Join(project, name)); err != nil {
				t.Errorf("the link is gone: %v", err)
			}
		})
	}
}
