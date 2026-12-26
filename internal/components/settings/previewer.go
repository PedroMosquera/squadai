package settings

import (
	"fmt"
	"os"
	"reflect"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// Preview implements domain.Previewer for the settings installer. It returns
// one entry per planned action with a unified diff plus any top-level key
// conflicts that would block a clean apply. Pure: no file mutation.
func (i *Installer) Preview(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PreviewEntry, error) {
	actions, err := i.Plan(adapter, homeDir, projectDir)
	if err != nil {
		return nil, err
	}

	entries := make([]domain.PreviewEntry, 0, len(actions))
	for _, action := range actions {
		entry := domain.PreviewEntry{
			Component:  action.Component,
			Action:     action.Action,
			TargetPath: action.TargetPath,
		}

		if action.Action == domain.ActionSkip {
			entries = append(entries, entry)
			continue
		}

		existingBytes, err := readFileOrEmpty(action.TargetPath)
		if err != nil {
			return nil, fmt.Errorf("read existing %s: %w", action.TargetPath, err)
		}

		proposedBytes, err := i.RenderContent(action)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", action.TargetPath, err)
		}

		entry.Diff = fileutil.UnifiedDiff(action.TargetPath, string(existingBytes), string(proposedBytes))

		if action.Action == domain.ActionUpdate {
			conflicts, kept, err := i.detectConflicts(action, projectDir)
			if err != nil {
				return nil, err
			}
			if entry.Conflicts = conflicts; len(conflicts) > 0 {
				if proposedBytes, err = fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, kept); err != nil {
					return nil, err
				}
				entry.Diff = fileutil.UnifiedDiff(action.TargetPath, string(existingBytes), string(proposedBytes))
			}
		}

		entries = append(entries, entry)
	}

	return entries, nil
}

// OnlyUserValuesDiffer implements domain.UserValueAware.
func (i *Installer) OnlyUserValuesDiffer(action domain.PlannedAction, projectDir string) (bool, error) {
	conflicts, kept, err := i.detectConflicts(action, projectDir)
	if err != nil || len(conflicts) == 0 {
		return false, err
	}
	existing, err := fileutil.ReadJSONFile(action.TargetPath)
	return reflect.DeepEqual(existing, kept), err
}

// detectConflicts returns the set of top-level key conflicts between the
// existing on-disk file and what Apply would write — i.e. keys SquadAI
// manages, present on disk, with a value the user has hand-edited. kept is the
// document with those values left as they are, nil without a conflict.
func (i *Installer) detectConflicts(action domain.PlannedAction, projectDir string) (conflicts []domain.Conflict, kept map[string]any, err error) {
	m, err := i.merge(action.Agent, projectDir, action.TargetPath, domain.ApplyPolicy{})
	if err != nil || len(m.conflicts) == 0 {
		return nil, nil, err
	}
	return conflictsToDomain(m.conflicts), m.doc, nil
}

// readFileOrEmpty reads a file, returning nil if it does not exist.
func readFileOrEmpty(path string) ([]byte, error) {
	data, err := fileutil.ReadText(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return data, nil
}
