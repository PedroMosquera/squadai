package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// Promote moves a note of docs/memory to docs/memory/<category>/<filename>,
// prepending YAML frontmatter. Returns the new relative path.
func Promote(projectDir, inboxPath, category string) (string, error) {
	if category != filepath.Base(category) || strings.ContainsAny(category, "\\\n") || strings.HasPrefix(category, ".") || strings.HasPrefix(category, "_") {
		return "", fmt.Errorf("%q cannot be a category: use the plain name of a folder, such as decisions", category)
	}
	// Resolve the source path (may be relative to projectDir).
	srcPath := inboxPath
	if !filepath.IsAbs(inboxPath) {
		srcPath = filepath.Join(projectDir, inboxPath)
	}

	target, err := fileutil.Target(projectDir, srcPath)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(srcPath); err == nil && !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is a link or a folder, not a note", inboxPath)
	}
	memoryDir := filepath.Join(projectDir, "docs", "memory")
	if name := filepath.Base(target); !strings.EqualFold(filepath.Ext(name), ".md") || strings.EqualFold(name, "README.md") || !isBelow(memoryDir, target) && !isBelow(memoryDir, srcPath) {
		return "", fmt.Errorf("%s is not a note: promote moves only .md files of docs/memory, and no README.md", inboxPath)
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return "", fmt.Errorf("read inbox file: %w", err)
	}

	destPath := filepath.Join(projectDir, "docs", "memory", category, filepath.Base(srcPath))

	if _, err := fileutil.Target(projectDir, destPath); err != nil {
		return "", err
	}
	if _, err := os.Lstat(destPath); err == nil {
		return "", fmt.Errorf("docs/memory/%s/%s is there already: rename the note first", category, filepath.Base(srcPath))
	}

	// Prepend YAML frontmatter.
	date := time.Now().UTC().Format("2006-01-02")
	frontmatter := fmt.Sprintf("---\ndate: %s\ncategory: %s\n---\n\n", date, category)
	content := frontmatter + string(data)

	if _, err := fileutil.WriteAtomic(projectDir, destPath, []byte(content), 0644); err != nil {
		return "", fmt.Errorf("write promoted file: %w", err)
	}

	// Delete source file after successful write.
	if err := fileutil.Remove(projectDir, srcPath); err != nil {
		return "", fmt.Errorf("remove inbox file: %w", err)
	}

	rel, err := filepath.Rel(projectDir, destPath)
	if err != nil {
		return destPath, nil
	}
	return rel, nil
}

// isBelow compares folders and not names, so that links and upper and lower case
// make no difference.
func isBelow(dir, path string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		if info, err := os.Stat(parent); err == nil && os.SameFile(info, want) {
			return true
		}
		if parent == filepath.Dir(parent) {
			return false
		}
	}
}
