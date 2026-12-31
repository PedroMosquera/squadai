package managed

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

const (
	differsInFile = "; not as set up: "

	// NoLongerSetUp goes after the name of a part in Unmet that the setup dropped.
	NoLongerSetUp = " (no longer in the setup)"
)

// LeaveAsIs turns a into a skip when err, from fileutil.ReadJSONFile, says that
// the file cannot be written without damage. Description then names the file, the
// problem and a.Unmet, which the caller fills with what is not as set up.
func LeaveAsIs(a domain.PlannedAction, err error) domain.PlannedAction {
	var problem *fileutil.JSONProblem
	if !errors.As(err, &problem) {
		return a
	}
	a.Description = fmt.Sprintf("left %s as it is: %v", a.TargetPath, problem)
	if len(a.Unmet) > 0 && !problem.Broken {
		a.Description += differsInFile + strings.Join(a.Unmet, ", ")
	}
	a.Action, a.Mode = domain.ActionSkip, domain.ModeLeftAsIs
	return a
}

// Unwritable reports whether err says that LeaveAsIs would leave the file.
func Unwritable(err error) bool {
	var problem *fileutil.JSONProblem
	return errors.As(err, &problem)
}

// LeaveUnwritable is LeaveAsIs for the actions of components that plan to write
// such a file all the same.
func LeaveUnwritable(actions []domain.PlannedAction) {
	for i, a := range actions {
		if a.Action == domain.ActionSkip || a.Component == domain.ComponentCleanup || filepath.Ext(a.TargetPath) != ".json" {
			continue
		}
		if _, err := fileutil.ReadJSONFile(a.TargetPath); Unwritable(err) {
			a.Unmet = []string{"SquadAI's " + strings.ReplaceAll(string(a.Component), "_", " ")}
			actions[i] = LeaveAsIs(a, err)
		}
	}
}

// LeftAsIs returns one action for each file, and reason, for which a component
// leaves the file as it is because of what the user has in it. Unmet is that of
// all components.
func LeftAsIs(actions []domain.PlannedAction) []domain.PlannedAction {
	var left []domain.PlannedAction
	same := func(a, b string) bool { return strings.HasPrefix(a, b) || strings.HasPrefix(b, a) }
	why := func(a domain.PlannedAction) string {
		reason, _, _ := strings.Cut(a.Description, differsInFile)
		return reason
	}
	for _, a := range actions {
		if a.Mode != domain.ModeLeftAsIs {
			continue
		}
		i := slices.IndexFunc(left, func(l domain.PlannedAction) bool { return same(why(l), why(a)) })
		if i < 0 {
			left = append(left, a)
			continue
		}
		unmet := slices.Clone(left[i].Unmet)
		for _, u := range a.Unmet {
			if !slices.Contains(unmet, u) {
				unmet = append(unmet, u)
			}
		}
		named := strings.Contains(left[i].Description+a.Description, differsInFile)
		left[i].Unmet, left[i].Description = unmet, max(why(a), why(left[i]))
		if named {
			left[i].Description += differsInFile + strings.Join(unmet, ", ")
		}
	}
	return left
}

// LeftAsIsResults is what verify says about LeftAsIs. A file that no tool can
// read fails, and with strict also one that lacks something of the setup. Any
// other is a warning: the comment in it is a choice of the user.
func LeftAsIsResults(projectDir string, actions []domain.PlannedAction, strict bool) []domain.VerifyResult {
	var results []domain.VerifyResult
	for _, a := range LeftAsIs(actions) {
		path := filepath.ToSlash(relativeTo(projectDir, a.TargetPath))
		r := domain.VerifyResult{
			Check:     "file-left-as-is",
			Passed:    true,
			Severity:  domain.SeverityWarning,
			Component: string(a.Component),
			Path:      path,
			Message:   strings.ReplaceAll(a.Description, a.TargetPath, path),
		}
		way := "Change that by hand, or make room for it and run 'squadai apply'"
		if a.Waits != nil {
			way = a.Waits.Instead
		}
		var problem *fileutil.JSONProblem
		if _, err := fileutil.ReadJSONFile(a.TargetPath); errors.As(err, &problem) && problem.Broken {
			r.Passed, r.Severity = false, domain.SeverityError
			r.Message += ". Fix it and run 'squadai apply' again"
		} else if strict && len(a.Unmet) > 0 {
			r.Passed, r.Severity = false, domain.SeverityError
			r.Message += ". " + way
		} else if a.Waits != nil {
			r.Message += ". " + way
		}
		results = append(results, r)
	}
	return results
}

func relativeTo(dir, path string) string {
	if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}
