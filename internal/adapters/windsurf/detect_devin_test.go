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

func TestDetect_StatErrorOnOneLocationKeepsOtherResults_AC_4(t *testing.T) {
	home := t.TempDir()
	codeium, devin := ConfigDir(home), devinConfigDir(home, runtime.GOOS)
	dirInfo, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	denied := fmt.Errorf("permission denied")
	cases := []struct {
		name                       string
		binary                     string
		stat                       map[string]error
		installed, found, wantsErr bool
	}{
		{name: "devin dir fails, codeium found", binary: "windsurf", stat: map[string]error{codeium: nil, devin: denied}, installed: true, found: true},
		{name: "codeium fails, devin dir found", stat: map[string]error{codeium: denied, devin: nil}, found: true},
		{name: "devin dir fails, binary only", binary: "windsurf", stat: map[string]error{codeium: os.ErrNotExist, devin: denied}, installed: true},
		{name: "devin dir fails, nothing else", stat: map[string]error{codeium: os.ErrNotExist, devin: denied}, wantsErr: true},
		{name: "codeium fails, nothing else", stat: map[string]error{codeium: denied, devin: os.ErrNotExist}, wantsErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stat := func(path string) (os.FileInfo, error) {
				if err := c.stat[path]; err != nil {
					return nil, err
				}
				return dirInfo, nil
			}
			installed, found, err := NewWithDeps(onPath(c.binary), stat).Detect(context.Background(), home)
			if (err != nil) != c.wantsErr || installed != c.installed || found != c.found {
				t.Errorf("installed=%v configFound=%v err=%v, want %v, %v, error %v",
					installed, found, err, c.installed, c.found, c.wantsErr)
			}
		})
	}
}
