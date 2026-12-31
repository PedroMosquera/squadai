package fileutil

import (
	"os"
	"path/filepath"
)

// Find is filepath.Glob for the files below dir, with one pattern for each level. A name that is
// the same as its pattern matches too, and dir is never a pattern.
func Find(dir string, patterns ...string) []string {
	found := []string{dir}
	for _, pattern := range patterns {
		var below []string
		for _, folder := range found {
			entries, _ := os.ReadDir(folder)
			for _, entry := range entries {
				if ok, _ := filepath.Match(pattern, entry.Name()); ok || entry.Name() == pattern {
					below = append(below, filepath.Join(folder, entry.Name()))
				}
			}
		}
		found = below
	}
	return found
}
