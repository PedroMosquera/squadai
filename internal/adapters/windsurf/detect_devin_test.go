package windsurf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func onPath(present string) func(string) (string, error) {
	return func(name string) (string, error) {
		if name == present {
			return "/usr/local/bin/" + name, nil
		}
		return "", fmt.Errorf("not found")
	}
}

func TestDetect_DevinBinaries_AC_4(t *testing.T) {
	for _, bin := range []string{"windsurf", "devin-desktop", "devin"} {
		t.Run(bin, func(t *testing.T) {
			installed, configFound, err := NewWithDeps(onPath(bin), os.Stat).Detect(context.Background(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if !installed || configFound {
				t.Errorf("installed=%v configFound=%v, want true, false", installed, configFound)
			}
		})
	}
}

func TestDetect_DevinConfigDir_AC_4(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "devin")
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
		dir = filepath.Join(home, "AppData", "Roaming", "devin")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	installed, configFound, err := NewWithDeps(onPath(""), os.Stat).Detect(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	if installed || !configFound {
		t.Errorf("installed=%v configFound=%v, want false, true", installed, configFound)
	}
}
