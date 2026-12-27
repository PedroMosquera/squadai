package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// RunKeep makes files that SquadAI wrote and somebody changed the user's own.
// It records all of them or, when one cannot be kept, none.
func RunKeep(args []string, stdout io.Writer) error {
	var files []string
	for _, arg := range withoutEmpty(args) {
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: squadai keep <file>...")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Keep your own version of a role, skill, command or workflow that SquadAI wrote.")
			fmt.Fprintln(stdout, "'squadai verify --ci' then passes and names the file, and SquadAI no longer")
			fmt.Fprintln(stdout, "updates it. Commit .squadai/managed.json together with the file.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "To go back to SquadAI's version, delete the file and run 'squadai apply'.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Example:")
			fmt.Fprintln(stdout, "  squadai keep .claude/agents/verifier.md")
			return nil
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q for keep", arg)
		}
		files = append(files, arg)
	}
	if len(files) == 0 {
		return exitcode.ErrMissingArg("file", "squadai keep <file>...")
	}
	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	if !managed.HasRecord(projectDir) {
		return exitcode.New(exitcode.Config, "E-101", "this folder has no .squadai/managed.json, the record of what SquadAI wrote",
			"Run the command in the root folder of the project, after 'squadai apply'.")
	}

	recorded, err := managed.ListRecordedFiles(projectDir)
	if err != nil {
		return err
	}

	var names, lines []string
	for _, file := range files {
		shown := domain.OneLine(filepath.ToSlash(file))
		found, err := changedNames(projectDir, file, recorded)
		if err != nil {
			return fmt.Errorf("%s: %s", shown, domain.OneLine(err.Error()))
		}
		if len(found) == 0 {
			lines = append(lines, shown+" is on record as yours already")
			continue
		}
		names = append(names, found...)
		lines = append(lines, shown+" is yours now, SquadAI no longer updates it")
	}
	if len(names) > 0 {
		if err := managed.KeepFiles(projectDir, names); err != nil {
			return err
		}
	}
	for _, line := range lines {
		fmt.Fprintln(stdout, line)
	}
	if len(names) > 0 {
		fmt.Fprintln(stdout, "Commit .squadai/managed.json together with your change.")
		fmt.Fprintln(stdout, "To go back to SquadAI's version of a file, delete it and run 'squadai apply'.")
	}
	return nil
}

// changedNames returns the names under which file has to go on record as the
// user's, and none when it is there under each. One that SquadAI has no record of
// goes too: an older version may have written it, and apply would update it.
func changedNames(projectDir, file string, recorded []string) ([]string, error) {
	path := file
	if !filepath.IsAbs(path) {
		path = filepath.Join(projectDir, path)
	}
	if !cleanup.CanKeep(projectDir, path) {
		return nil, errors.New("not a role, skill, command or workflow of a tool in this project")
	}
	if _, err := fileutil.Target(projectDir, path); err != nil {
		return nil, err
	}
	entry, there := cleanup.EntryOf(path)
	if !there {
		return nil, errors.New("there is no such file")
	}
	data, err := fileutil.ReadText(path)
	if err != nil {
		return nil, err
	}
	for _, name := range recorded {
		if known := filepath.Join(projectDir, name); !cleanup.CanKeep(projectDir, known) && sameFile(path, known) {
			return nil, fmt.Errorf("it leads to %s, which is not a role, skill, command or workflow", filepath.ToSlash(name))
		}
	}
	var names []string
	known := false
	for _, name := range recorded {
		other, ok := cleanup.EntryOf(filepath.Join(projectDir, name))
		if !ok || !other.Same(entry) {
			continue
		}
		record, err := cleanup.Lookup(projectDir, filepath.Join(projectDir, name), data)
		if err != nil {
			return nil, err
		}
		known = true
		if record.Kept {
			continue
		}
		if record.Same {
			return nil, errors.New("it has no change of yours. Change it first, then run this command")
		}
		names = append(names, name)
	}
	if !known {
		return []string{nameOnDisk(projectDir, path)}, nil
	}
	return names, nil
}

func sameFile(a, b string) bool {
	one, err := os.Stat(a)
	if err != nil {
		return false
	}
	other, err := os.Stat(b)
	return err == nil && os.SameFile(one, other)
}

// nameOnDisk returns path, a file in projectDir, as its folders spell it, since a
// file system can ignore case.
func nameOnDisk(projectDir, path string) string {
	rel, err := filepath.Rel(projectDir, path)
	if err != nil {
		return path
	}
	at := projectDir
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		entries, _ := os.ReadDir(at)
		is := func(same func(a, b string) bool) int {
			return slices.IndexFunc(entries, func(e os.DirEntry) bool { return same(e.Name(), name) })
		}
		if i := is(strings.EqualFold); i >= 0 && is(func(a, b string) bool { return a == b }) < 0 {
			name = entries[i].Name()
		}
		at = filepath.Join(at, name)
	}
	return at
}
