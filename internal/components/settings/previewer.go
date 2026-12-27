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
			m, err := i.merge(action.Agent, projectDir, action.TargetPath, domain.ApplyPolicy{})
			if err != nil {
				return nil, err
			}
			if entry.Conflicts = conflictsToDomain(m.conflicts); len(m.conflicts) > 0 {
				if proposedBytes, err = m.render(action.Agent, action.ProjectDir, action.TargetPath, m.doc); err != nil {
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
	m, err := i.merge(action.Agent, projectDir, action.TargetPath, domain.ApplyPolicy{})
	if err != nil || len(m.conflicts) == 0 {
		return false, err
	}
	return reflect.DeepEqual(m.existing, m.doc), nil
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
