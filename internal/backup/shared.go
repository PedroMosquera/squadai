package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// noFile stands for the checksum of a file that is not there.
const noFile = "none"

// sharedPaths returns the files that all projects share: Codex's config, which the user
// and Codex change too, and SquadAI's records of it.
func sharedPaths(project string) (config, record string, all []string) {
	config, err := codexconfig.ConfigPath()
	if err != nil {
		return "", "", nil
	}
	if record, err = codexconfig.RecordPath(); err != nil {
		return "", "", nil
	}
	all = []string{config, record}
	// In a project that is the home folder, the third one is its own record.
	if created, err := managed.RecordPath(project, config); err == nil && created != managed.SidecarPath(project) {
		all = append(all, created)
	}
	return config, record, all
}

func stateOf(path string) string {
	sum, err := ChecksumFile(path)
	if os.IsNotExist(err) {
		return noFile
	}
	return sum
}

// NoteLeft notes in the backup with id how its run left the files that all projects
// share. Call it when the run is done.
func (s *Store) NoteLeft(id string) error {
	m, err := s.Get(id)
	if err != nil {
		return err
	}
	_, _, shared := sharedPaths(m.ProjectDir())
	noted := false
	for i, f := range m.AffectedFiles {
		if slices.Contains(shared, f.Path) {
			m.AffectedFiles[i].Left, noted = stateOf(f.Path), true
		}
	}
	if !noted {
		return nil
	}
	return s.writeManifest(id, m)
}

// onlyRuns reports whether nothing but runs, the backups of one project in their order,
// changed the files at paths since the first of them.
func onlyRuns(project string, paths []string, runs []Manifest) bool {
	for _, path := range paths {
		link, _ := os.Readlink(path)
		folder, _ := fileutil.Follow(project, filepath.Dir(path))
		left := ""
		for _, b := range runs {
			for _, f := range b.AffectedFiles {
				if f.Path != path {
					continue
				}
				before := f.ChecksumBefore
				if !f.ExistedBefore {
					before = noFile
				}
				if left != "" && left != before || f.Left == "" || f.Link != link || f.Folder != folder {
					return false
				}
				left = f.Left
			}
		}
		if left != "" && left != stateOf(path) {
			return false
		}
	}
	return true
}

// sharedFiles returns files, which is what a restore changes, with a decision on those
// that all projects share. When only runs changed them, they go back as they were.
// Otherwise only the servers of project do, unless nobody can tell which ones those are.
func (s *Store) sharedFiles(project string, files []FileSnapshot, runs []Manifest) []FileSnapshot {
	config, record, shared := sharedPaths(project)
	i := slices.IndexFunc(files, func(f FileSnapshot) bool { return f.Path == config })
	if i < 0 || onlyRuns(project, shared, runs) {
		return files
	}
	if _, err := os.Stat(config); files[i].ExistedBefore && os.IsNotExist(err) {
		return files
	}
	first := slices.IndexFunc(runs, func(b Manifest) bool { return b.has(config) })
	if first < 0 {
		return files // a file of the project is a link to it since
	}
	was := s.text(runs[first], config)
	servers, ok := codexconfig.AskedThen(config, project, was, []byte(s.text(runs[first], record)))
	if !files[i].ExistedBefore {
		servers = nil
	}
	plan, err := codexconfig.PlanFor(config, project, servers)
	if err == nil {
		err = plan.Unusable()
	}
	why := ""
	if !ok || project == "" {
		why = "SquadAI has no record of whose servers were in it"
	} else if err != nil {
		why = fmt.Sprintf("it cannot be read now (%v)", err)
	}
	files = slices.Clone(files)
	if why != "" {
		if now, err := fileutil.ReadText(config); !os.IsNotExist(err) && string(now) != was {
			files[i].Whole = why
		}
		return files
	}
	files[i].Part, files[i].Plan = true, &plan
	files[i].mayGo = !files[i].ExistedBefore || codexconfig.HasBlock(was)
	files = slices.DeleteFunc(files, func(f FileSnapshot) bool { return f.Path != config && slices.Contains(shared, f.Path) })
	if plan.Problem != nil {
		return files
	}
	return append(files, FileSnapshot{Path: record, ExistedBefore: true, Part: true})
}

func (m Manifest) has(path string) bool {
	return slices.ContainsFunc(m.AffectedFiles, func(f FileSnapshot) bool { return f.Path == path })
}

// text returns what m has of the file at path, or "".
func (s *Store) text(m Manifest, path string) string {
	for _, f := range m.AffectedFiles {
		if f.Path == path && f.ExistedBefore {
			data, _ := os.ReadFile(s.CopyOf(m, f))
			return fileutil.PlainText(string(data))
		}
	}
	return ""
}

func restorePart(project string, snap FileSnapshot) error {
	if snap.Plan == nil {
		return nil // the record goes with the config
	}
	err := snap.Plan.Problem
	if err == nil {
		err = snap.Plan.Write(project, snap.mayGo)
	}
	if err != nil {
		return fmt.Errorf("it stays as it is: %w", err)
	}
	return nil
}
