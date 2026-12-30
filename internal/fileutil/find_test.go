package fileutil

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFind_ReadsFoldersWithAnyName(t *testing.T) {
	for _, name := range []string{"plain", "[client]", "a[b", "a*b", `a\b`, "x\xffy"} {
		dir := filepath.Join(t.TempDir(), name)
		file := filepath.Join(dir, name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Logf("no folder can be named %q here: %v", name, err)
			continue
		}
		if names, _ := os.ReadDir(dir); len(names) != 1 || names[0].Name() != name {
			t.Logf("a folder named %q gets another name here: %v", name, names)
			continue
		}
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, elements := range [][]string{{"*", "SKILL.md"}, {name, "*.md"}} {
			if got := Find(dir, elements...); !slices.Equal(got, []string{file}) {
				t.Errorf("Find(%q, %q) = %q", dir, elements, got)
			}
		}
	}
}

func TestFind_FindsWhatGlobFinds(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"b/SKILL.md", "a/SKILL.md", ".hidden/SKILL.md", "lower/skill.md", "deep/er/SKILL.md", "folder/SKILL.md/x", "one.ts", ".two.ts", "three.tsx"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"linked": "a", "loop": "loop", "nowhere": "gone", "toFile": "one.ts", "b/linked.md": "SKILL.md"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Skip(err)
		}
	}
	for _, elements := range [][]string{{"*"}, {"*.ts"}, {"*", "SKILL.md"}, {"*", "*.md"}, {"*", "*", "*"}, {"a", "SKILL.md"}, {"gone", "*"}} {
		for _, in := range []string{dir, dir + "/", filepath.Join(dir, "linked"), filepath.Join(dir, "one.ts"), filepath.Join(dir, "gone")} {
			want, err := filepath.Glob(filepath.Join(in, filepath.Join(elements...)))
			if err != nil {
				t.Fatal(err)
			}
			if got := Find(in, elements...); !slices.Equal(got, want) {
				t.Errorf("Find(%q, %q) = %q, want %q", in, elements, got, want)
			}
		}
	}
}
