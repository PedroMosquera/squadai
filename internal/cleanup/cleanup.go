// Package cleanup decides what may go when a part of the setup is no longer
// wanted. The plan, apply and remove all ask it, so that what the review shows
// is what happens.
package cleanup

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/skills"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/scan"
)

// Kind says what taking SquadAI's content out of a file does to the file.
type Kind int

const (
	// None means that the file is missing or holds nothing on record.
	None Kind = iota
	Strip
	Delete
	// Keep means that SquadAI wrote the file, but it holds something of the
	// user's.
	Keep
	// Unsure means that the record does not say whether the user changed the
	// file: an older version left out its content.
	Unsure
)

// Why a file stays as it is.
const (
	Changed      = "you changed it after SquadAI wrote it"
	Instructions = "it holds project instructions from /squadai-init"
	NoRecord     = "an older version did not record its content, so it may hold changes of yours"
	Unproven     = "nothing on record proves that SquadAI wrote it, so it may be yours"
	NotPlainTOML = "SquadAI cannot take its MCP servers out of it: "
	Unreadable   = "it cannot be read"
	NotWritten   = "SquadAI did not write it"
	KeptByUser   = "you keep it as your own"
	ThereBefore  = "it was there before SquadAI used it"
	NoOrigin     = "nothing on record says that SquadAI created it"
	Outside      = "a link leads out of the project"
)

// Removal is the outcome for one file. Content is what is left without
// SquadAI's content, Why explains Keep and Unsure. Left names what is on record
// and stays, because nothing proves that SquadAI wrote it.
type Removal struct {
	Kind    Kind
	Content []byte
	Why     string
	Left    []string
}

// Inspect works out what taking SquadAI's content out of the file at path
// does, and writes nothing. parts limits it to the named marker sections or
// top-level JSON keys.
func Inspect(projectDir, path string, parts ...string) (Removal, error) {
	return inspect(projectDir, path, false, parts)
}

// InspectAll is Inspect for a user who wants to be rid of SquadAI. It also
// takes out project instructions and files that an older version left no record
// of, which the caller must check for changes by the user.
func InspectAll(projectDir, path string) (Removal, error) {
	return inspect(projectDir, path, true, nil)
}

func inspect(projectDir, path string, all bool, parts []string) (Removal, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return Removal{}, nil
	}
	data, err := fileutil.ReadText(path)
	if err != nil {
		return Removal{Kind: Keep, Why: Unreadable}, nil
	}
	removal, err := inspectData(projectDir, path, data, all, parts)
	if err == nil && removal.Kind != None && fileutil.LeadsOutside(projectDir, path) {
		return Removal{Kind: Keep, Why: Outside}, nil
	}
	return removal, err
}

func inspectData(projectDir, path string, data []byte, all bool, parts []string) (Removal, error) {
	if component := WholeFileComponent(projectDir, path); component != "" && len(parts) == 0 {
		return inspectWhole(projectDir, path, component, data, all)
	}
	isJSON := strings.EqualFold(filepath.Ext(path), ".json")
	if !all && len(parts) == 0 && !isJSON && HasInstructions(string(data)) {
		parts = slices.DeleteFunc(marker.SectionIDs(string(data)), func(id string) bool { return id == agents.RefinementSectionID })
		if len(parts) == 0 {
			return Removal{Kind: Keep, Why: Instructions}, nil
		}
	}

	stale, _, err := managed.InspectStaleParts(projectDir, path, parts...)
	if err != nil {
		return Removal{}, err
	}
	if stale.Unreadable {
		if isJSON {
			return notWritable(path, data), nil
		}
		return Removal{Kind: Keep, Why: NotPlainTOML + stale.Problem.Error()}, nil
	}
	content, found, empty := stale.Stripped, stale.Found, stale.OnlySquadAI
	if len(parts) == 0 && isJSON {
		if hidesHooks(data) {
			return notWritable(path, data), nil
		}
		if content, found, empty, err = stripHooks(data, stale); err != nil {
			return Removal{}, fmt.Errorf("read %s: %w", path, err)
		}
	}
	switch {
	case !found && len(stale.Left) > 0:
		return Removal{Kind: Keep, Why: domain.OneLine(strings.Join(stale.Left, ", ")) + ": " + Unproven}, nil
	case !found:
		return Removal{}, nil
	case empty && stale.Created:
		return Removal{Kind: Delete, Content: content}, nil
	}
	return Removal{Kind: Strip, Content: content, Left: stale.Left}, nil
}

// stripHooks also takes out SquadAI's hooks, which are not on record: their
// command tells them apart.
func stripHooks(data []byte, stale managed.StaleContent) (content []byte, found, empty bool, err error) {
	doc, decodeErr := fileutil.DecodeJSONObject(stale.Stripped)
	if decodeErr != nil || !hooks.StripOwned(doc) {
		return stale.Stripped, stale.Found, stale.OnlySquadAI, nil
	}
	content, err = fileutil.ReadKeyOrder(data).Marshal(doc)
	return content, true, len(doc) == 0, err
}

// hidesHooks reports whether data holds hooks of SquadAI's that cannot be taken
// out, because it cannot be written back without damage.
func hidesHooks(data []byte) bool {
	_, err := fileutil.DecodeJSONObject(data)
	return err != nil && hooks.MentionsOwned(data)
}

func notWritable(path string, data []byte) Removal {
	_, err := fileutil.DecodeJSONFile(path, data)
	return Removal{Kind: Keep, Why: fmt.Sprintf("%v, so SquadAI cannot take its entries out", err)}
}

func inspectWhole(projectDir, path string, component domain.ComponentID, data []byte, all bool) (Removal, error) {
	record, err := Lookup(projectDir, path, data)
	if err != nil {
		return Removal{}, err
	}
	switch {
	case record.Kept:
		return Removal{Kind: Keep, Why: KeptByUser}, nil
	case record.Known && !record.Same:
		return Removal{Kind: Keep, Why: Changed}, nil
	case !record.Same && !record.Created:
		return Removal{}, nil
	case !record.Created:
		return Removal{Kind: Keep, Why: ThereBefore}, nil
	case all:
		return Removal{Kind: Delete}, nil
	case component == domain.ComponentAgents && HasInstructions(string(data)):
		return Removal{Kind: Keep, Why: Instructions}, nil
	case !record.Same:
		return Removal{Kind: Unsure, Why: NoRecord}, nil
	}
	return Removal{Kind: Delete}, nil
}

// Lookup returns what is on record about a file that SquadAI writes as a
// whole, whose present content is data.
func Lookup(projectDir, path string, data []byte) (managed.ContentRecord, error) {
	return managed.CompareContent(projectDir, path, SquadAIText(WholeFileComponent(projectDir, path), data))
}

// HasInstructions reports whether /squadai-init wrote project instructions
// into text. They exist nowhere else.
func HasInstructions(text string) bool {
	return agents.ProjectInstructions(text) != ""
}

// SquadAIText returns data without the project instructions of a role file,
// which change without SquadAI and are not an edit by the user either.
func SquadAIText(component domain.ComponentID, data []byte) []byte {
	if component != domain.ComponentAgents || !slices.Contains(marker.SectionIDs(string(data)), agents.RefinementSectionID) {
		return data
	}
	return []byte(marker.InjectSection(string(data), agents.RefinementSectionID, agents.RefinementPlaceholder))
}

// Apply does what Inspect says for the file as it is now, which may differ
// from when the plan was shown.
func Apply(projectDir string, action domain.PlannedAction) error {
	path, parts := action.TargetPath, action.Parts
	removal, err := Inspect(projectDir, path, parts...)
	if err != nil {
		return err
	}
	if removal.Kind == Unsure && action.Digest != "" {
		data, err := fileutil.ReadText(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if managed.Digest(data) == action.Digest {
			removal.Kind = Delete
		}
	}
	switch removal.Kind {
	case Delete:
		if err := fileutil.Remove(projectDir, path); err != nil {
			return fmt.Errorf("remove %s: %w", path, err)
		}
		PruneEmptyParents(path, projectDir)
	case Strip:
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		if _, err := fileutil.WriteAtomic(projectDir, path, removal.Content, info.Mode().Perm()); err != nil {
			return fmt.Errorf("strip %s: %w", path, err)
		}
		if len(parts) > 0 && strings.EqualFold(filepath.Ext(path), ".json") {
			return managed.ForgetKeys(projectDir, path, parts...)
		}
		if len(marker.SectionIDs(string(removal.Content))) > 0 {
			return nil
		}
	default:
		return nil
	}
	return managed.ForgetFile(projectDir, path)
}

// Record remembers the files among the targets of actions that SquadAI writes
// as a whole, as they are now, and forgets older names of theirs. Call it right
// after the actions. A file that was right already counts too: unrecorded, it
// would look like the user's once the setup changes. One that the plan keeps for
// the user stays off the record.
func Record(projectDir string, actions []domain.PlannedAction) error {
	contents := make(map[string][]byte)
	for _, a := range actions {
		path := a.TargetPath
		component := WholeFileComponent(projectDir, path)
		if component == "" || a.Stays() {
			continue
		}
		data, err := fileutil.ReadText(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		contents[path] = SquadAIText(component, data)
	}
	paths := slices.Collect(maps.Keys(contents))
	kept, err := managed.ListKept(projectDir)
	if err != nil {
		return err
	}
	for name, created := range kept {
		for _, path := range paths {
			if managed.IsKept(projectDir, map[string]bool{name: created}, path) {
				contents[filepath.Join(projectDir, name)] = contents[path]
			}
		}
	}
	if err := managed.RecordContents(projectDir, contents); err != nil {
		return err
	}
	return forgetOtherNames(projectDir, paths)
}

// forgetOtherNames drops what is on record under any other name that leads to
// one of the files at paths. It describes a content that is gone, but who
// created the file still counts.
func forgetOtherNames(projectDir string, paths []string) error {
	recorded, err := managed.ListRecordedFiles(projectDir)
	if err != nil {
		return err
	}
	created, err := managed.ListCreatedFiles(projectDir)
	if err != nil {
		return err
	}
	written := map[string]Entry{}
	for _, path := range paths {
		if e, ok := EntryOf(path); ok {
			written[path] = e
		}
	}
	for _, rel := range recorded {
		path := filepath.Join(projectDir, rel)
		e, ok := EntryOf(path)
		if !ok || slices.Contains(paths, path) {
			continue
		}
		for name, now := range written {
			if !e.Same(now) {
				continue
			}
			if slices.Contains(created, rel) {
				if err := managed.TrackCreatedFile(projectDir, name); err != nil {
					return err
				}
			}
			if err := managed.ForgetFile(projectDir, path); err != nil {
				return err
			}
		}
	}
	return nil
}

// Entry identifies one name in one folder on disk, however a path spells it.
type Entry struct {
	name         string
	file, folder os.FileInfo
}

// EntryOf returns the entry that path leads to, and false when there is none.
func EntryOf(path string) (Entry, bool) {
	file, err := os.Lstat(path)
	if err != nil {
		return Entry{}, false
	}
	folder, err := os.Stat(filepath.Dir(path))
	return Entry{name: filepath.Base(path), file: file, folder: folder}, err == nil
}

// Same reports whether deleting one entry deletes the other: through a linked
// folder, or a name in another case where the file system ignores case.
func (e Entry) Same(other Entry) bool {
	return strings.EqualFold(e.name, other.name) && os.SameFile(e.file, other.file) && os.SameFile(e.folder, other.folder)
}

// PruneEmptyParents removes the empty directories above path, stopping at the
// first one that still holds something and never leaving projectDir.
func PruneEmptyParents(path, projectDir string) {
	if projectDir == "" {
		return
	}
	for dir := filepath.Dir(path); inside(projectDir, dir); dir = filepath.Dir(dir) {
		// Removing a link to a folder works even when the folder is full.
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || os.Remove(dir) != nil {
			return
		}
	}
}

// LeadsOutside reports whether path names a file of the project that is really
// somewhere else, through a symbolic link. The record of what SquadAI wrote
// comes with the repository, so it must not decide about such a file.
func LeadsOutside(projectDir, path string) bool {
	return fileutil.LeadsOutside(projectDir, path)
}

// LeaveLinks skips each action whose target a symbolic link forbids to change,
// and gives the others the project that fileutil checks each write against.
func LeaveLinks(projectDir string, actions []domain.PlannedAction) []domain.PlannedAction {
	out := slices.Clone(actions)
	for i, a := range out {
		out[i].ProjectDir = projectDir
		if a.TargetPath == "" {
			continue
		}
		link, why := fileutil.LinkProblem(projectDir, a.TargetPath)
		if link == "" && a.Action != domain.ActionSkip {
			link, why = fileutil.ReadOnlyLink(a.TargetPath)
		}
		if link != "" {
			out[i].Action, out[i].Mode = domain.ActionSkip, domain.ModeLeftAlone
			out[i].Description = fmt.Sprintf("leave %s alone: %s", link, why)
		}
	}
	return out
}

// LeftAlone returns why SquadAI leaves files alone, one line for each link.
func LeftAlone(actions []domain.PlannedAction) (lines []string) {
	for _, a := range actions {
		if a.Mode == domain.ModeLeftAlone && !slices.Contains(lines, a.Description) {
			lines = append(lines, a.Description)
		}
	}
	return lines
}

// inside reports whether path is below dir.
func inside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// WholeFileComponent returns the component that writes the file at path as a
// whole, or "" when SquadAI only owns parts of such a file.
func WholeFileComponent(projectDir, path string) domain.ComponentID {
	if projectDir == "" {
		return ""
	}
	if path == hooks.PiBudgetExtensionPath(projectDir) {
		return domain.ComponentHooks
	}
	for _, tool := range scan.AllAdapters() {
		if component := ToolComponent(tool, projectDir, path); component != "" {
			return component
		}
	}
	return ""
}

func init() { managed.RegisterCanKeep(CanKeep) }

// CanKeep reports whether the user can make the file at path their own.
func CanKeep(projectDir, path string) bool {
	switch WholeFileComponent(projectDir, path) {
	case domain.ComponentAgents, domain.ComponentCommands, domain.ComponentSkills, domain.ComponentWorkflows:
		return true
	}
	return false
}

// ToolComponent is WholeFileComponent for the role, skill, command and
// workflow folders of one tool.
func ToolComponent(tool domain.Adapter, projectDir, path string) domain.ComponentID {
	for component, dirs := range map[domain.ComponentID][]string{
		domain.ComponentAgents:    {tool.ProjectAgentsDir(projectDir)},
		domain.ComponentCommands:  {tool.ProjectCommandsDir(projectDir)},
		domain.ComponentWorkflows: {tool.WorkflowsDir(projectDir)},
		domain.ComponentSkills:    {tool.ProjectSkillsDir(projectDir), skills.LegacyProjectDir(tool.ID(), projectDir)},
	} {
		if slices.ContainsFunc(dirs, func(dir string) bool { return dir != "" && inside(dir, path) }) {
			return component
		}
	}
	return ""
}
