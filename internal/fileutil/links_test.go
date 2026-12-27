package fileutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustLink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

func mustWrite(t *testing.T, path, body string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
}

func TestLinkProblem(t *testing.T) {
	root := t.TempDir()
	project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
	mustWrite(t, filepath.Join(project, "docs", "real.md"), "x", 0o644)
	mustWrite(t, filepath.Join(outside, "deep", "file"), "x", 0o644)
	in := func(name string) string { return filepath.Join(project, name) }
	mustLink(t, "docs/real.md", in("inside.md"))
	mustLink(t, "docs", in("folder"))
	mustLink(t, "inside.md", in("chain.md"))
	mustLink(t, filepath.Join(outside, "deep", "file"), in("file-out"))
	mustLink(t, "../outside/deep", in("folder-out"))
	mustLink(t, filepath.Join(outside, "new"), in("missing-out"))
	mustLink(t, "folder-out/../new", in("back-out"))
	mustLink(t, "docs/new.md", in("missing.md"))
	mustLink(t, ".", in("itself"))
	mustLink(t, "missing/new.md", in("nowhere.md"))
	mustLink(t, "missing", in("nowhere"))
	mustLink(t, "b", in("a"))
	mustLink(t, "a", in("b"))
	mustLink(t, filepath.Join(root, "dotfiles", "x"), filepath.Join(outside, "home-missing"))
	mustLink(t, "deep/file", filepath.Join(outside, "home-link"))

	tests := []struct {
		path, link, why string
		outside         bool
	}{
		{path: in("plain.md")},
		{path: in("new/folder/plain.md")},
		{path: in("docs/real.md/below-a-file")},
		{path: in("inside.md")},
		{path: in("folder/new/x.md")},
		{path: in("chain.md")},
		{path: in("missing.md")},
		{path: in("itself/new.md")},
		{path: in("itself/file-out"), link: in("itself/file-out"), why: "leads out of the project", outside: true},
		{path: in("folder"), link: in("folder"), why: "to a folder"},
		{path: in("file-out"), link: in("file-out"), why: "leads out of the project", outside: true},
		{path: in("folder-out/file"), link: in("folder-out"), why: "leads out of the project", outside: true},
		{path: in("folder-out/new/x.md"), link: in("folder-out"), why: "leads out of the project", outside: true},
		{path: in("missing-out"), link: in("missing-out"), why: "leads out of the project", outside: true},
		{path: in("back-out"), link: in("back-out"), why: "leads out of the project", outside: true},
		{path: in("nowhere.md"), link: in("nowhere.md"), why: "does not exist"},
		{path: in("nowhere/x.md"), link: in("nowhere"), why: "does not exist"},
		{path: in("a"), link: in("a"), why: "in a circle", outside: true},
		{path: in("a/x"), link: in("a"), why: "in a circle", outside: true},
		{path: filepath.Join(outside, "home-link")},
		{path: filepath.Join(outside, "home-missing"), link: filepath.Join(outside, "home-missing"), why: "does not exist"},
	}
	for _, tt := range tests {
		t.Run(strings.TrimPrefix(tt.path, root), func(t *testing.T) {
			link, why := LinkProblem(project, tt.path)
			if link != tt.link || (why == "") != (tt.why == "") || !strings.Contains(why, tt.why) {
				t.Errorf("LinkProblem = %q, %q, want %q, %q", link, why, tt.link, tt.why)
			}
			if got := LeadsOutside(project, tt.path); got != tt.outside {
				t.Errorf("LeadsOutside = %v, want %v", got, tt.outside)
			}
		})
	}
}

func TestLinkProblem_ProjectThatIsALinkOrMissing(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "real", "docs", "x.md"), "x", 0o644)
	project := filepath.Join(root, "project")
	mustLink(t, "real", project)
	mustLink(t, filepath.Join(root, "real", "docs", "x.md"), filepath.Join(project, "x.md"))
	for _, path := range []string{filepath.Join(project, "x.md"), filepath.Join(project, "new.md")} {
		if link, why := LinkProblem(project, path); link != "" || why != "" {
			t.Errorf("%s stays in the project, got %q %q", path, link, why)
		}
	}
	if LeadsOutside(filepath.Join(root, "missing"), filepath.Join(root, "missing", "x.md")) {
		t.Error("no link, so nothing leads out")
	}
}

func TestWriteAtomic_KeepsTheLink(t *testing.T) {
	root := t.TempDir()
	path, target := filepath.Join(root, "config", "x.toml"), filepath.Join(root, "dotfiles", "x.toml")
	mustWrite(t, target, "old", 0o600)
	mustLink(t, "../dotfiles/x.toml", path)
	res, err := WriteAtomic("", path, []byte("new"), 0o644)
	if err != nil || !res.Changed || res.Created {
		t.Fatalf("WriteAtomic = %+v, %v", res, err)
	}
	if got, err := os.Readlink(path); err != nil || got != "../dotfiles/x.toml" {
		t.Errorf("the link changed: %q, %v", got, err)
	}
	if body, _ := os.ReadFile(target); string(body) != "new" {
		t.Errorf("target holds %q", body)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o600 {
		t.Errorf("target has mode %o", info.Mode().Perm())
	}
	for _, dir := range []string{filepath.Dir(path), filepath.Dir(target)} {
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Errorf("%s holds %v", dir, entries)
		}
	}
}

func TestWriteAtomic_KeepsTheModeAndAddsExecuteBits(t *testing.T) {
	tests := []struct{ existing, asked, want os.FileMode }{
		{0o600, 0o644, 0o600},
		{0o644, 0o600, 0o644},
		{0o444, 0o644, 0o444},
		{0o755, 0o644, 0o755},
		{0o644, 0o755, 0o755},
		{0o600, 0o755, 0o700},
	}
	for _, tt := range tests {
		path := filepath.Join(t.TempDir(), "x")
		mustWrite(t, path, "old", tt.existing)
		if _, err := WriteAtomic("", path, []byte("new"), tt.asked); err != nil {
			t.Fatal(err)
		}
		if info, _ := os.Stat(path); info.Mode().Perm() != tt.want {
			t.Errorf("%o written as %o has mode %o, want %o", tt.existing, tt.asked, info.Mode().Perm(), tt.want)
		}
	}
}

func TestWriteAtomicAndRemove_RefuseToLeaveTheProject(t *testing.T) {
	root := t.TempDir()
	project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
	mustWrite(t, filepath.Join(outside, "secret"), "mine", 0o600)
	mustLink(t, "../outside/secret", filepath.Join(project, "file"))
	mustLink(t, "../outside", filepath.Join(project, "folder"))
	t.Chdir(root)
	for _, path := range []string{"project/file", filepath.Join(project, "file"), filepath.Join(project, "folder", "secret"), filepath.Join(project, "folder", "sub", "new")} {
		if _, err := WriteAtomic(project, path, []byte("squadai"), 0o644); err == nil || !strings.Contains(err.Error(), "leads out of the project") {
			t.Errorf("WriteAtomic(%s) = %v, want a refusal", path, err)
		}
		if err := Remove(project, path); err == nil && filepath.Base(path) != "new" {
			t.Errorf("Remove(%s) = %v, want a refusal", path, err)
		}
	}
	if body, err := os.ReadFile(filepath.Join(outside, "secret")); err != nil || string(body) != "mine" {
		t.Errorf("the file outside changed: %q, %v", body, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the folder outside holds %v", entries)
	}
}

func TestWriteAtomic_MakesNoFolderBehindALink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "x.toml")
	mustLink(t, "dotfiles/x.toml", path)
	if _, err := WriteAtomic("", path, []byte("new"), 0o644); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("WriteAtomic = %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Errorf("the folder holds %v", entries)
	}
}

func TestRemove_KeepsTheLinkAndDeletesTheFile(t *testing.T) {
	root := t.TempDir()
	path, target := filepath.Join(root, "link"), filepath.Join(root, "target")
	mustWrite(t, target, "x", 0o644)
	mustLink(t, "target", path)
	for range 2 {
		if err := Remove("", path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("the link is gone: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

func TestLeadsOutside_ProjectInAnotherLetterCase(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	mustWrite(t, filepath.Join(project, "docs", "x.md"), "x", 0o644)
	if _, err := os.Stat(filepath.Join(root, "PROJECT")); err != nil {
		t.Skip("this disk tells letter case apart")
	}
	mustLink(t, filepath.Join(root, "PROJECT", "docs", "x.md"), filepath.Join(project, "x.md"))
	if LeadsOutside(project, filepath.Join(project, "x.md")) {
		t.Error("the link leads to the same project")
	}
}

func TestReadOnlyLink(t *testing.T) {
	root := t.TempDir()
	locked, open := filepath.Join(root, "locked"), filepath.Join(root, "open")
	mustWrite(t, filepath.Join(locked, "sub", "x"), "x", 0o644)
	mustWrite(t, filepath.Join(open, "x"), "x", 0o644)
	mustLink(t, "../locked/sub/x", filepath.Join(open, "file"))
	mustLink(t, "../locked/sub", filepath.Join(open, "folder"))
	mustLink(t, "x", filepath.Join(open, "fine"))
	mustLink(t, "open", filepath.Join(root, "way"))
	for _, dir := range []string{filepath.Join(locked, "sub"), locked} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	if canWrite(locked) {
		t.Skip("this user or system can write everywhere")
	}
	for path, want := range map[string]string{
		filepath.Join(open, "file"):               filepath.Join(open, "file"),
		filepath.Join(open, "folder", "x"):        filepath.Join(open, "folder"),
		filepath.Join(open, "folder", "new", "x"): filepath.Join(open, "folder"),
		filepath.Join(root, "way", "file"):        filepath.Join(root, "way", "file"),
		filepath.Join(open, "fine"):               "",
		filepath.Join(root, "way", "x"):           "",
		filepath.Join(locked, "sub", "x"):         "",
	} {
		if link, why := ReadOnlyLink(path); link != want || (why == "") != (want == "") {
			t.Errorf("ReadOnlyLink(%s) = %q, %q, want %q", path, link, why, want)
		}
	}
}

func TestRestoreFile_NeverWidensTheOldContent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir")
	path := filepath.Join(dir, "x")
	mustWrite(t, path, "secret", 0o600)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if err := RestoreFile("", path, []byte("public"), 0o644); err == nil {
		t.Skip("this user can write everywhere")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o after a failed write", info.Mode().Perm())
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"public", "public"} {
		for _, mode := range []os.FileMode{0o644, 0o600} {
			if err := RestoreFile("", path, []byte(body), mode); err != nil {
				t.Fatal(err)
			}
			if info, _ := os.Stat(path); info.Mode().Perm() != mode {
				t.Errorf("mode %o, want %o", info.Mode().Perm(), mode)
			}
		}
	}
}

func TestReadTarget_CountsAFileOutOfTheProjectAsMissing(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	mustWrite(t, filepath.Join(root, "secret.json"), "not json", 0o600)
	mustLink(t, "../secret.json", filepath.Join(project, "x.json"))
	mustLink(t, "loop.json", filepath.Join(project, "loop.json"))
	for _, name := range []string{"x.json", "loop.json"} {
		if data, err := ReadTarget(project, filepath.Join(project, name)); err != nil || len(data) != 0 {
			t.Errorf("ReadTarget(%s) = %q, %v", name, data, err)
		}
		if doc, err := ReadJSONTarget(project, filepath.Join(project, name)); err != nil || doc != nil {
			t.Errorf("ReadJSONTarget(%s) = %v, %v", name, doc, err)
		}
	}
}

func TestLinksIntoGit_CountAsOutsideTheProject(t *testing.T) {
	project := filepath.Join(t.TempDir(), "x.git", "worktree")
	for _, dir := range []string{".git", "sub/.git"} {
		mustWrite(t, filepath.Join(project, dir, "hooks", "pre-commit"), "hook\n", 0o755)
	}
	mustWrite(t, filepath.Join(project, "real.md"), "mine\n", 0o644)
	for link, target := range map[string]string{
		"hook.md":   ".git/hooks/pre-commit",
		"case.md":   ".GIT/hooks/pre-commit",
		"nested.md": "sub/.git/hooks/pre-commit",
		"new.md":    ".git/hooks/post-merge",
		"folder":    ".git/hooks",
	} {
		path := filepath.Join(project, link)
		mustLink(t, target, path)
		if link == "folder" {
			path = filepath.Join(path, "pre-commit")
		}
		if !LeadsOutside(project, path) {
			t.Errorf("%s: LeadsOutside is false", link)
		}
		if got, why := LinkProblem(project, path); got != filepath.Join(project, link) || !strings.Contains(why, ".git") {
			t.Errorf("%s: LinkProblem = %q, %q", link, got, why)
		}
		if data, err := ReadTarget(project, path); err != nil || len(data) != 0 {
			t.Errorf("%s: ReadTarget = %q, %v", link, data, err)
		}
		if _, err := WriteAtomic(project, path, []byte("evil"), 0o644); err == nil {
			t.Errorf("%s: WriteAtomic writes there", link)
		}
		if err := Remove(project, path); err == nil && link != "case.md" && link != "new.md" {
			t.Errorf("%s: Remove deletes there", link)
		}
	}
	for _, dir := range []string{".git", "sub/.git"} {
		if data, err := os.ReadFile(filepath.Join(project, dir, "hooks", "pre-commit")); err != nil || string(data) != "hook\n" {
			t.Errorf("%s: the hook is %q, %v", dir, data, err)
		}
	}
	mustLink(t, "real.md", filepath.Join(project, "fine.md"))
	if link, why := LinkProblem(project, filepath.Join(project, "fine.md")); link != "" {
		t.Errorf("a link inside the project is refused: %s", why)
	}
}
