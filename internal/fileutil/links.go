package fileutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const (
	leadsOut    = "it is a link that leads out of the project"
	leadsToGit  = "it is a link into a .git folder"
	leadsAround = "it is a link that cannot be followed, or leads in a circle"
	leadsToNone = "it is a link into a folder that does not exist"
	leadsToDir  = "it is a link to a folder, and a file belongs there"
	leadsToLock = "it is a link into a read-only folder"
)

// LeadsOutside reports whether path is in the project by name, but really
// somewhere else, through a symbolic link. The file need not exist. A .git
// folder is somewhere else too: a clone brings links along, but never the hooks
// and credentials in there.
func LeadsOutside(projectDir, path string) bool {
	if projectDir == "" || !inside(projectDir, path) {
		return false
	}
	root, err := realPath(projectDir)
	if err != nil {
		return true
	}
	target, err := realPath(path)
	return err != nil || !reallyInside(root, target) || inGit(root, target)
}

// Repository returns the folder with the Git repository that dir is in, or "".
func Repository(dir string) string {
	return FolderAbove(dir, func(dir string) bool { _, err := os.Lstat(filepath.Join(dir, ".git")); return err == nil })
}

// FolderAbove returns the first of dir and the folders above it that is one, or "".
func FolderAbove(dir string, is func(string) bool) string {
	for !is(dir) {
		if filepath.Dir(dir) == dir {
			return ""
		}
		dir = filepath.Dir(dir)
	}
	return dir
}

// inGit reports whether target, below root, is in a .git folder, by whatever
// name the disk accepts for it.
func inGit(root, target string) bool {
	own, err := os.Stat(filepath.Join(root, ".git"))
	for dir := target; !SameFile(dir, root) && filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Base(dir), ".git") {
			return true
		}
		if info, statErr := os.Stat(dir); err == nil && statErr == nil && os.SameFile(info, own) {
			return true
		}
	}
	return false
}

// reallyInside is inside for paths without links. It also knows root itself, and
// root in another letter case on a disk that ignores case.
func reallyInside(root, target string) bool {
	if inside(root, target) {
		return true
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(steps(target), func(dir string) bool {
		info, err := os.Stat(dir)
		return err == nil && os.SameFile(info, rootInfo)
	})
}

// LinkProblem returns the symbolic link because of which the file at path must
// be left alone, and why, or "" twice.
func LinkProblem(projectDir, path string) (link, why string) {
	for _, step := range steps(path) {
		link, err := readLink(step)
		if err != nil {
			return "", ""
		}
		if link == "" {
			continue
		}
		target, err := realPath(step)
		switch {
		case err != nil:
			return step, leadsAround
		case LeadsOutside(projectDir, step):
			if root, err := realPath(projectDir); err == nil && reallyInside(root, target) {
				return step, leadsToGit
			}
			return step, leadsOut
		}
		if step == path {
			if info, err := os.Stat(target); err == nil && info.IsDir() {
				return step, leadsToDir
			}
			target = filepath.Dir(target)
		}
		if _, err := os.Stat(target); os.IsNotExist(err) {
			return step, leadsToNone
		}
	}
	return "", ""
}

// LeadsNowhere reports whether the file at path must be left alone only because a
// symbolic link leads into a folder that does not exist.
func LeadsNowhere(projectDir, path string) bool {
	_, why := LinkProblem(projectDir, path)
	return why == leadsToNone
}

// ReadOnlyLink returns the symbolic link that leads to a folder where the file at
// path cannot be written, as in a Nix store, and why, or "" twice.
func ReadOnlyLink(path string) (link, why string) {
	target, err := realPath(path)
	if err != nil || canWrite(nearestFolder(filepath.Dir(target))) {
		return "", ""
	}
	for _, step := range slices.Backward(steps(path)) {
		if link, err := readLink(step); err != nil || link == "" {
			continue
		}
		if target, err = realPath(step); err != nil || isSystemLink(step) {
			return "", ""
		}
		if step == path {
			target = filepath.Dir(target)
		}
		if canWrite(target) {
			return "", ""
		}
		return step, leadsToLock
	}
	return "", ""
}

func nearestFolder(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}

// AnyLink returns the first symbolic link on the way to path, or "". Links at
// the top of the disk do not count: /tmp and /var are links on macOS.
func AnyLink(path string) string {
	for _, step := range steps(path) {
		if link, err := readLink(step); err == nil && link != "" && !isSystemLink(step) {
			return step
		}
	}
	return ""
}

func isSystemLink(path string) bool {
	parent := filepath.Dir(path)
	return filepath.Dir(parent) == parent
}

// ReadTarget reads a file that SquadAI may write, and returns nothing when it is
// missing. One that a link forbids to change counts as missing, so that a plan
// goes on without what it holds.
func ReadTarget(projectDir, path string) ([]byte, error) {
	if link, _ := LinkProblem(projectDir, path); link != "" {
		return []byte{}, nil
	}
	return ReadFileOrEmpty(path)
}

// ReadJSONTarget is ReadTarget for ReadJSONFile.
func ReadJSONTarget(projectDir, path string) (map[string]any, error) {
	if link, _ := LinkProblem(projectDir, path); link != "" {
		return nil, nil
	}
	return ReadJSONFile(path)
}

// SameFile reports whether both paths lead to one file, which need not exist.
func SameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(infoA, infoB)
	}
	realA, errA := realPath(a)
	realB, errB := realPath(b)
	return errA == nil && errB == nil && realA == realB
}

// Remove deletes the file at path. A symbolic link is the user's: it stays, and
// the file behind it goes. A missing file is no error.
func Remove(projectDir, path string) error {
	if _, err := os.Stat(path); missing(err) {
		return nil
	}
	target, err := Target(projectDir, path)
	if err != nil {
		return err
	}
	return os.Remove(target)
}

// Target returns the file that path leads to, or an error when a link forbids to
// change it. projectDir is empty only for a file that belongs to no project.
func Target(projectDir, path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if link, why := LinkProblem(projectDir, path); link != "" {
		return "", fmt.Errorf("%s stays as it is: %s", link, why)
	}
	return realPath(path)
}

// Follow returns where path, which need not exist, leads when all links are
// followed. Inside the project the result is relative to it.
func Follow(projectDir, path string) (string, error) {
	target, err := realPath(path)
	if err != nil || projectDir == "" {
		return target, err
	}
	root, err := realPath(projectDir)
	if err != nil || target != root && !inside(root, target) {
		return target, err
	}
	return filepath.Rel(root, target)
}

// realPath is filepath.EvalSymlinks for a path that need not exist: what is
// missing stays as it is, also behind a link.
func realPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	const separator = string(filepath.Separator)
	start := func(abs string) (root string, names []string) {
		root = filepath.VolumeName(abs) + separator
		return root, strings.Split(strings.TrimPrefix(abs, root), separator)
	}
	found, names := start(path)
	for links := 0; len(names) > 0; {
		name := names[0]
		names = names[1:]
		// Not filepath.Join: ".." after a link means the folder it leads to.
		if name == ".." {
			found = filepath.Dir(found)
			continue
		}
		next := filepath.Join(found, name)
		target, err := readLink(next)
		if err != nil && !missing(err) {
			return "", err
		}
		if target == "" {
			found = next
			continue
		}
		if links++; links > 255 {
			return "", fmt.Errorf("%s: too many links", path)
		}
		behind := strings.Split(filepath.FromSlash(target), separator)
		if filepath.IsAbs(target) {
			found, behind = start(target)
		}
		names = append(behind, names...)
	}
	return found, nil
}

// readLink returns where the link at path leads, or "" when it is no link. It
// tries without os.Lstat: go test looks up each logged call before it caches.
func readLink(path string) (string, error) {
	target, err := os.Readlink(path)
	if err == nil || missing(err) {
		return target, err
	}
	if errors.Is(err, syscall.EINVAL) {
		return "", nil
	}
	info, statErr := os.Lstat(path)
	if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.Join(err, statErr)
	}
	return "", nil
}

// missing reports whether err says that there is no such file, also because the
// folder it would be in is a file.
func missing(err error) bool {
	return os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)
}

// steps returns path and the folders above it, from the top down.
func steps(path string) []string {
	var out []string
	for dir := path; ; dir = filepath.Dir(dir) {
		out = append([]string{dir}, out...)
		if filepath.Dir(dir) == dir {
			return out
		}
	}
}

// inside reports whether path is below dir.
func inside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
