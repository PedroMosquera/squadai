package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

const (
	hookBegin = "# >>> squadai >>>\n"
	hookEnd   = "# <<< squadai <<<\n"

	setupChanged = `[ $? -ne 1 ] || echo "squadai: .squadai has changed. Run 'squadai apply' to update the files it manages."`
)

type gitHook struct {
	name string
	// body runs before the user's part of the hook, so it must leave the shell
	// options, arguments, standard input and $? as they were.
	body   string
	byHand string
	old    string // what v0.9.0 to v0.11.0 wrote after an empty line
}

var gitHooks = []gitHook{
	{
		name: "pre-commit",
		// Only exit code 4, drift in this checkout, may refuse a commit. Every
		// other one is about the machine: no squadai, a broken one, its settings.
		body: `(
  [ -f .squadai/project.json ] || exit 0
  report=$(squadai verify --strict 2>&1)
  code=$?
  case $report in
  *policy-allow-list*) echo "squadai: .squadai declares something that its policy forbids. Run 'squadai verify' to see what." ;;
  esac
  case $code in
  0) exit 0 ;;
  4) ;;
  *)
    case $report in
    *"Error E-301"*) ;;
    *) printf '%s\n' "$report" "squadai: the check did not run, the commit goes on." ;;
    esac
    exit 0
    ;;
  esac
  printf '%s\n' "$report" | sed -n -e '/^Drift detected/,$p' | grep -F '[FAIL]'
  echo "squadai: these files are out of date. If you did not change them, they were probably written with other personal settings or another version of SquadAI, and 'squadai apply' brings them in line with the project."
  echo "squadai: look at .squadai, run 'squadai apply', add what it changed and commit again."
  echo "squadai: to commit without this check, run 'git commit --no-verify'."
  exit 1
) </dev/null >&2 || exit 1
`,
		byHand: `[ ! -f .squadai/project.json ] || squadai verify --strict >/dev/null || [ $? -ne 4 ] || exit 1`,
		old:    "squadai verify --strict\n",
	},
	tellingHook("post-merge", "ORIG_HEAD HEAD", "ORIG_HEAD HEAD"),
	tellingHook("post-checkout", `"${1-}" "${2-}"`, "HEAD@{1} HEAD"),
}

func tellingHook(name, commits, oldCommits string) gitHook {
	line := "[ ! -f .squadai/project.json ] || git diff-tree --quiet " + commits + " -- .squadai 2>/dev/null || " + setupChanged
	return gitHook{
		name:   name,
		body:   line + "\n",
		byHand: line,
		old: "# squadai: " + name + `
if git diff --name-only ` + oldCommits + ` 2>/dev/null | grep -q '^\.squadai/'; then
  squadai apply --no-review --json >/dev/null
fi
`,
	}
}

var (
	runsVerify = regexp.MustCompile(`\bsquadai\s+verify\b.*--strict`)
	runsApply  = regexp.MustCompile(`\bsquadai\s+apply\b`)
	// Around the apply of an old hook, unless somebody took it out.
	oldCondition = regexp.MustCompile(`git diff --name-only .*\.squadai/|^\s*# squadai: post-`)
)

// leftover says which lines of content still are an old hook of SquadAI that
// somebody changed, or returns "". content has no lines that strip knows.
func (h gitHook) leftover(content string) string {
	lines := strings.Split(content, "\n")
	hasCondition := slices.ContainsFunc(lines, oldCondition.MatchString)
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.Contains(line, "[ ! -f .squadai/project.json ]") {
			continue
		}
		if h.name == "pre-commit" && !runsVerify.MatchString(line) || h.name != "pre-commit" && !isOldApply(line, hasCondition) {
			continue
		}
		first, last := i, i
		if hasCondition {
			for first > 0 && oldCondition.MatchString(lines[first-1]) {
				first--
			}
			if first < i && last+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[last+1]), "fi") {
				last++
			}
		}
		where := fmt.Sprintf("line %d", first+1)
		if last > first {
			where = fmt.Sprintf("lines %d to %d", first+1, last+1)
		}
		return fmt.Sprintf("an old hook of SquadAI that somebody changed is still in it, delete %s: %s", where, strings.TrimSpace(line))
	}
	return ""
}

// isOldApply reports whether line applies the way old hooks did. Without the
// condition around it, an apply that is not --json is the user's own.
func isOldApply(line string, hasCondition bool) bool {
	return runsApply.MatchString(line) && (hasCondition || strings.Contains(line, "--no-review") && strings.Contains(line, "--json"))
}

func (h gitHook) block() string {
	return hookBegin + "# 'squadai remove' takes this part out again.\n" + h.body + hookEnd
}

var hookBlock = regexp.MustCompile(`(?ms)^` + hookBegin + `.*?^` + hookEnd)

// strip returns content without SquadAI's lines, or "" when SquadAI wrote all
// of it. ok is false when the marks of the block do not pair up.
func (h gitHook) strip(content string) (rest string, ok bool) {
	rest = strings.ReplaceAll(content, "\n\n"+h.old, "\n")
	for _, block := range hookBlock.FindAllString(rest, -1) {
		if strings.Count(block, hookBegin) > 1 {
			return content, false
		}
	}
	rest = hookBlock.ReplaceAllString(rest, "")
	if strings.Contains(rest, strings.TrimSpace(hookBegin)) || strings.Contains(rest, strings.TrimSpace(hookEnd)) {
		return content, false
	}
	if rest != content {
		switch strings.TrimSpace(rest) {
		case "", "#!/bin/sh", "#!/bin/sh\nset -e":
			return "", true
		}
	}
	return rest, true
}

// hookFile is one hook of a repository as it is on disk.
type hookFile struct {
	gitHook
	path    string
	exists  bool
	perm    os.FileMode
	content string
	rest    string // content without SquadAI's lines
	why     string // set when SquadAI must not write to it
}

func (f hookFile) hasSquadAI() bool {
	return f.rest != f.content || f.leftover(f.rest) != "" || strings.Contains(f.content, strings.TrimSpace(hookBegin))
}

// hookFiles are a hook and the one that the pre-commit framework found in its
// place, renamed to <name>.legacy and still runs.
type hookFiles struct {
	hookFile
	legacy hookFile
}

func readGitHooks(dir string) []hookFiles {
	var all []hookFiles
	for _, hook := range gitHooks {
		all = append(all, hookFiles{hook.read(dir, hook.name), hook.read(dir, hook.name+".legacy")})
	}
	return all
}

func (h gitHook) read(dir, name string) hookFile {
	f := hookFile{gitHook: h, path: filepath.Join(dir, name), perm: 0755}
	info, err := os.Lstat(f.path)
	if err == nil {
		f.exists = true
		f.perm = info.Mode().Perm()
		var data []byte
		if data, err = os.ReadFile(f.path); err == nil {
			f.content = string(data)
		}
	}
	var paired bool
	f.rest, paired = h.strip(f.content)
	switch {
	case isLink(dir):
		f.why = "the folder of the hooks is a link"
	case isLink(f.path):
		f.why = "it is a link"
	case err != nil && !os.IsNotExist(err):
		f.why = err.Error()
	case !paired:
		f.why = "the marks around SquadAI's part are damaged"
	}
	return f
}

// A script that names its own file may hand it to a program that counts lines or
// speaks another language, so more lines at its start can break it.
var ownFile = regexp.MustCompile(`\$\{?0\b|\bBASH_SOURCE\b`)

const (
	whyNoShell = "it is not a sh, bash, zsh or dash script"
	whyOwnFile = "it names its own file ($0 or BASH_SOURCE), and more lines at its start can break that"
)

// withBlock returns what the hook has to hold, and why that is not SquadAI's
// block when it cannot be.
func (f hookFile) withBlock() (content, why string) {
	switch {
	case f.why != "":
		return f.content, f.why
	case f.leftover(f.rest) != "":
		return f.rest, f.leftover(f.rest)
	case f.exists && f.perm&0111 == 0 && runtime.GOOS != "windows":
		return f.content, "it is not executable, so git ignores it"
	case f.rest == "":
		return "#!/bin/sh\n" + f.block(), ""
	case !isShellScript(f.rest):
		return f.rest, whyNoShell
	case ownFile.MatchString(f.rest):
		return f.rest, whyOwnFile
	case f.content != f.rest && strings.Replace(f.content, f.block(), "", 1) == f.rest:
		return f.content, ""
	}
	first, others, _ := strings.Cut(f.rest, "\n")
	return first + "\n" + f.block() + others, ""
}

func isShellScript(content string) bool {
	line, _, _ := strings.Cut(content, "\n")
	command, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return false
	}
	// Not strings.Fields, which would hide the \r of a script that cannot run.
	words := strings.FieldsFunc(command, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(words) > 0 && path.Base(words[0]) == "env" {
		words = words[1:]
		for len(words) > 0 && (strings.HasPrefix(words[0], "-") || strings.Contains(words[0], "=")) {
			words = words[1:]
		}
	}
	return len(words) > 0 && slices.Contains([]string{"sh", "bash", "zsh", "dash"}, path.Base(words[0]))
}

// takeOut writes the file without SquadAI's lines. why says why some stay.
func (f hookFile) takeOut(dryRun bool) (changed bool, why string) {
	if f.why != "" {
		return false, f.why
	}
	if f.rest != f.content && !dryRun {
		var err error
		if f.rest == "" {
			err = os.Remove(f.path)
		} else {
			_, err = fileutil.WriteAtomic("", f.path, []byte(f.rest), f.perm)
		}
		if err != nil {
			return false, err.Error()
		}
	}
	return f.rest != f.content, f.leftover(f.rest)
}

var frameworkLine = regexp.MustCompile(`(?m)^# File generated by pre-commit: https://pre-commit\.com`)

// targets returns the file that gets SquadAI's block and the one that must not
// have it. The pre-commit framework writes its own hook anew, so there the block
// goes into the .legacy hook, which it runs first.
func (f hookFiles) targets() (block, noBlock hookFile) {
	_, why := f.withBlock()
	fromFramework := frameworkLine.MatchString(f.content)
	switch {
	case fromFramework && (why == whyNoShell || why == whyOwnFile),
		why != "" && f.legacy.hasSquadAI() && !f.hasSquadAI() && (fromFramework || strings.Contains(f.content, ".legacy")):
		return f.legacy, f.hookFile
	}
	return f.hookFile, f.legacy
}

// update writes the hook with SquadAI's block. why says why it has none, and
// path which file that is about.
func (f hookFiles) update() (written bool, path, why string) {
	target, other := f.targets()
	if other.hasSquadAI() {
		if written, why = other.takeOut(false); why != "" {
			return written, other.path, why
		}
	}
	content, why := target.withBlock()
	if target.exists && content == target.content || !target.exists && why != "" {
		return written, target.path, why
	}
	if _, err := fileutil.WriteAtomic("", target.path, []byte(content), target.perm); err != nil {
		return written, target.path, err.Error()
	}
	return true, target.path, why
}

// gitOutput runs git for the repository that holds dir, also when a hook of
// another repository started SquadAI.
func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == "GIT_DIR" || name == "GIT_WORK_TREE" || name == "GIT_COMMON_DIR"
	})
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

var errNotGitRoot = errors.New("not the root of a Git repository")

// gitHooksDir returns the hooks folder of the repository whose root is
// projectDir. All worktrees of a repository share it.
func gitHooksDir(projectDir string) (string, error) {
	if _, err := os.Lstat(filepath.Join(projectDir, ".git")); err != nil {
		return "", errNotGitRoot
	}
	up, err := gitOutput(projectDir, "rev-parse", "--show-cdup")
	if err != nil {
		return "", fmt.Errorf("ask git for the repository: %w", err)
	}
	if up != "" {
		return "", errNotGitRoot
	}
	dir, err := gitOutput(projectDir, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("ask git for its folder: %w", err)
	}
	return filepath.Join(inFolder(projectDir, dir), "hooks"), nil
}

// otherHooksPath returns core.hooksPath, and whether it is set to another
// folder than hooksDir, the repository's own.
func otherHooksPath(projectDir, hooksDir string) (string, bool, error) {
	value, err := gitOutput(projectDir, "config", "--type=path", "--get", "core.hooksPath")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("ask git for core.hooksPath: %w", err)
	}
	configured, err := os.Stat(inFolder(projectDir, value))
	own, ownErr := os.Stat(hooksDir)
	if err == nil && ownErr == nil && os.SameFile(configured, own) {
		return "", false, nil
	}
	return value, filepath.Clean(inFolder(projectDir, value)) != filepath.Clean(hooksDir), nil
}

func inFolder(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

type skippedHook struct {
	Hook      string `json:"hook"`
	Path      string `json:"path"`
	Reason    string `json:"reason"`
	AddByHand string `json:"add_by_hand,omitempty"` // empty when install-hooks can do it after a cleanup
}

// RunInstallHooks installs SquadAI's Git hooks. The output names the ones it had
// to leave out. It returns an error when those are all of them.
func RunInstallHooks(args []string, stdout io.Writer) error {
	jsonOut := false
	for _, arg := range withoutEmpty(args) {
		switch arg {
		case "--json":
			jsonOut = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai install-hooks [--json]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Install Git hooks for squadai:")
			fmt.Fprintln(stdout, "  pre-commit    refuses a commit while files SquadAI manages are out of date")
			fmt.Fprintln(stdout, "  post-merge    tells you to run 'squadai apply' when .squadai/ changed")
			fmt.Fprintln(stdout, "  post-checkout tells you to run 'squadai apply' when .squadai/ changed")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "The hooks never change files. The commit check looks only at files of the project that git")
			fmt.Fprintln(stdout, "does not ignore. Without squadai on PATH, without .squadai/project.json in the checkout,")
			fmt.Fprintln(stdout, "or when only your own settings differ, git goes on. All worktrees of a repository share")
			fmt.Fprintln(stdout, "the hooks.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "A sh, bash, zsh or dash hook of your own gets a marked part before your lines, which stay")
			fmt.Fprintln(stdout, "as they are. Any other hook, a link, and a repository with core.hooksPath are left alone:")
			fmt.Fprintln(stdout, "the output then has the line to add by hand. The command fails when no hook is installed.")
			fmt.Fprintln(stdout, "Behind the pre-commit framework the part goes into <name>.legacy, which it runs.")
			fmt.Fprintln(stdout, "'squadai remove' takes the hooks out again.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --json  Output the result as JSON.")
			return nil
		default:
			return fmt.Errorf("unknown flag %q for install-hooks", arg)
		}
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}
	hooksDir, err := gitHooksDir(projectDir)
	if errors.Is(err, errNotGitRoot) {
		return exitcode.ErrPrecondition(err.Error(), "Run this command from the root of a Git repository.")
	}
	if err != nil {
		return err
	}
	configured, isSet, err := otherHooksPath(projectDir, hooksDir)
	if err != nil {
		return err
	}

	installed := []string{}
	var paths []string
	skipped := []skippedHook{}
	if isSet {
		hooksDir = inFolder(projectDir, configured)
		for _, h := range gitHooks {
			skipped = append(skipped, skippedHook{h.name, filepath.Join(hooksDir, h.name),
				fmt.Sprintf("core.hooksPath is set to %q, so another tool looks after the hooks", configured), h.byHand})
		}
	} else {
		for _, f := range readGitHooks(hooksDir) {
			_, path, why := f.update()
			if why != "" {
				s := skippedHook{f.name, path, why, f.byHand}
				if f.leftover(f.rest)+f.legacy.leftover(f.legacy.rest) != "" {
					s.AddByHand = ""
				}
				skipped = append(skipped, s)
				continue
			}
			installed = append(installed, f.name)
			paths = append(paths, path)
		}
	}

	if jsonOut {
		writeJSONResult(stdout, len(installed) > 0, map[string]any{
			"hooks":     installed,
			"hooks_dir": hooksDir,
			"skipped":   skipped,
		})
	} else {
		for i, h := range installed {
			fmt.Fprintf(stdout, "installed %s hook → %s\n", h, paths[i])
		}
		for _, s := range skipped {
			fmt.Fprintf(stdout, "not installed: %s hook → %s (%s)\n", s.Hook, s.Path, s.Reason)
			if s.AddByHand == "" {
				fmt.Fprintln(stdout, "  Then run 'squadai install-hooks' again.")
				continue
			}
			fmt.Fprintf(stdout, "  To have it, add this shell line by hand, before any exec or exit in the hook:\n  %s\n", s.AddByHand)
		}
	}
	if len(installed) == 0 {
		return exitcode.ErrPrecondition("no Git hook installed",
			"Your own lines are as they were. The output says what to do by hand.")
	}
	return nil
}

// refreshGitHooks brings the Git hooks that hold something from SquadAI up to
// date and returns what to tell the user. It installs none, and missing reports
// whether install-hooks could.
func refreshGitHooks(projectDir string) (notes []string, missing bool) {
	hooksDir, err := gitHooksDir(projectDir)
	if errors.Is(err, errNotGitRoot) {
		return nil, false
	}
	isSet := false
	if err == nil {
		_, isSet, err = otherHooksPath(projectDir, hooksDir)
	}
	if err != nil {
		return []string{fmt.Sprintf("Note: could not check the Git hooks: %v", err)}, false
	}
	if isSet {
		return nil, false
	}
	for _, f := range readGitHooks(hooksDir) {
		if !f.hasSquadAI() && !f.legacy.hasSquadAI() {
			target, _ := f.targets()
			_, why := target.withBlock()
			missing = missing || why == ""
			continue
		}
		switch written, path, why := f.update(); {
		case written && why == "":
			notes = append(notes, "Updated the Git hook "+path)
		case written:
			notes = append(notes, fmt.Sprintf("Took SquadAI's lines out of the Git hook %s: %s", path, why))
		case why != "":
			notes = append(notes, fmt.Sprintf("Note: SquadAI's part of the Git hook %s is not up to date: %s", path, why))
		}
	}
	return notes, missing
}

// startedByOldGitHook returns the path of the hook from v0.9.0 to v0.11.0 that
// applies unasked, when git may have started this process from it, or "".
func startedByOldGitHook(projectDir string, jsonOut bool) string {
	_, prefix := os.LookupEnv("GIT_PREFIX")
	_, execPath := os.LookupEnv("GIT_EXEC_PATH")
	_, gitDir := os.LookupEnv("GIT_DIR")
	if !prefix && !execPath && !gitDir {
		return ""
	}
	hooksDir, err := gitHooksDir(projectDir)
	if err != nil {
		return ""
	}
	dirs := []string{hooksDir}
	if configured, isSet, err := otherHooksPath(projectDir, hooksDir); err == nil && isSet {
		dir := inFolder(projectDir, configured)
		dirs = append(dirs, dir)
		// husky keeps its own hooks in _ and runs the user's from the folder above.
		if filepath.Base(dir) == "_" {
			dirs = append(dirs, filepath.Dir(dir))
		}
	}
	for _, dir := range dirs {
		for _, name := range []string{"post-merge", "post-checkout", "post-merge.legacy", "post-checkout.legacy"} {
			path := filepath.Join(dir, name)
			if data, err := os.ReadFile(path); err == nil && appliesLikeOldHook(string(data), jsonOut) {
				return path
			}
		}
	}
	return ""
}

func appliesLikeOldHook(content string, jsonOut bool) bool {
	lines := strings.Split(content, "\n")
	hasCondition := slices.ContainsFunc(lines, oldCondition.MatchString)
	return slices.ContainsFunc(lines, func(line string) bool {
		return !strings.HasPrefix(strings.TrimSpace(line), "#") && isOldApply(line, hasCondition) &&
			strings.Contains(line, "--json") == jsonOut
	})
}

// removeGitHooks takes SquadAI's part out of the Git hooks, adds the files to
// result and returns why others stay.
func removeGitHooks(projectDir string, dryRun bool, result *removeResult) (stay []string) {
	hooksDir, err := gitHooksDir(projectDir)
	if errors.Is(err, errNotGitRoot) {
		return nil
	}
	if err != nil {
		return []string{fmt.Sprintf("%s (Git hooks not checked: %v)", filepath.Join(projectDir, ".git"), err)}
	}
	for _, both := range readGitHooks(hooksDir) {
		for _, f := range []hookFile{both.hookFile, both.legacy} {
			if !f.hasSquadAI() {
				continue
			}
			changed, why := f.takeOut(dryRun)
			switch {
			case why != "":
				result.Kept = append(result.Kept, f.path)
				stay = append(stay, fmt.Sprintf("%s (%s, take SquadAI's lines out by hand)", f.path, why))
			case f.rest == "" && changed:
				result.Deleted = append(result.Deleted, f.path)
			case changed:
				result.Stripped = append(result.Stripped, f.path)
			}
		}
	}
	return stay
}
