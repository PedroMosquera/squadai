package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// unrecorded names, by file of the project, what is as the setup wants it but
// not on record as SquadAI's. It can be the user's own, so no command takes it
// out or puts it on record.
func (f setupForm) unrecorded(projectDir string) (map[string]string, error) {
	out := make(map[string]string)
	for _, a := range f.actions {
		if a.Action != domain.ActionSkip || a.Stays() || !insideDir(projectDir, a.TargetPath) || !strings.EqualFold(filepath.Ext(a.TargetPath), ".json") {
			continue
		}
		switch a.Component {
		case domain.ComponentMCP:
			servers, ok := f.planner.ComponentInstallers()[a.Component].(*mcp.Installer)
			if !ok {
				continue
			}
			names, err := servers.Unrecorded(a, projectDir)
			if err != nil {
				return nil, err
			}
			if len(names) > 0 {
				out[a.TargetPath] = strings.Join(names, ", ")
			}
		case domain.ComponentPermissions, domain.ComponentPlugins, domain.ComponentSettings:
			keys, err := managed.ReadManagedKeys(projectDir, relPath(projectDir, a.TargetPath))
			if err != nil {
				return nil, err
			}
			if len(keys) == 0 && out[a.TargetPath] == "" {
				out[a.TargetPath] = "a part of it"
			}
		}
	}
	return out, nil
}

// recordResults warns about a record that does not say everything. The files
// can be right all the same.
func (f setupForm) recordResults(projectDir string) ([]domain.VerifyResult, error) {
	warning := domain.VerifyResult{Check: "record-present", Passed: true, Severity: domain.SeverityWarning, Component: "record"}
	if !managed.HasRecord(projectDir) {
		warning.Message = ".squadai/managed.json is missing, so SquadAI cannot tell its servers and permissions from yours and 'squadai remove' will leave them. " +
			"Bring it back, for example with 'git checkout HEAD -- .squadai/managed.json' or from 'squadai backup list'"
		return []domain.VerifyResult{warning}, nil
	}
	if managed.HasConflict(projectDir) {
		return []domain.VerifyResult{{
			Check: "record-present", Severity: domain.SeverityError, Component: "record", Path: ".squadai/managed.json",
			Message: ".squadai/managed.json has a merge conflict. Run 'squadai apply': it keeps what both sides have on record",
		}}, nil
	}
	left, err := f.unrecorded(projectDir)
	if err != nil {
		return nil, fmt.Errorf("compare with the record: %w", err)
	}
	var out []domain.VerifyResult
	for path, what := range left {
		warning.Path = filepath.ToSlash(relPath(projectDir, path))
		warning.Message = fmt.Sprintf("%s: %s is as the setup wants it, but .squadai/managed.json does not say that SquadAI wrote it, so 'squadai remove' will leave it. "+
			"If it is not yours, take it out of the file and run 'squadai apply', which writes it again and records it", warning.Path, what)
		out = append(out, warning)
	}
	slices.SortFunc(out, func(a, b domain.VerifyResult) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}
