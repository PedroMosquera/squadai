package fileutil

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNotInside does not say whether another file exists: the path may come from
// a cloned repository, and the message may end up in a public CI log.
var ErrNotInside = errors.New("it must be a regular file inside the project, outside .git")

// ReadInside reads path, relative to root, if it is a regular file below root
// after all links, as PlainSource. It never reads .git, where a checkout may keep credentials.
func ReadInside(root, path string) ([]byte, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, ErrNotInside
	}
	named := filepath.Join(root, path)
	root, rootErr := filepath.EvalSymlinks(root)
	target, err := filepath.EvalSymlinks(named)
	if rootErr != nil || err != nil {
		return nil, ErrNotInside
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) || slices.ContainsFunc(strings.Split(filepath.ToSlash(rel), "/"), func(part string) bool { return strings.EqualFold(part, ".git") }) {
		return nil, ErrNotInside
	}
	if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() {
		return nil, ErrNotInside
	}
	data, err := ReadText(target)
	return []byte(PlainSource(string(data))), err
}
