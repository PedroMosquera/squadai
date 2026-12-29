package managed

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// startField is the name on record for what a server starts.
const startField = "start"

// keptDigests is how many values of a field stay on record. The file can be
// older than the record, which is committed when a file with tokens is not.
const keptDigests = 8

// EntryFields holds, by field, digests of the values that SquadAI gave it, the
// newest last. The values themselves can be secrets.
type EntryFields map[string][]string

// Started reports whether SquadAI wrote a server that starts like this one, in
// any version of its package. Version 0.11 wrote some that start nothing. The
// start proves nothing for those, so all of their fields have to be on record.
func (f EntryFields) Started(server map[string]any) bool {
	start := codexconfig.StartOf(server)
	return f.Wrote(startField, codexconfig.AnyVersion(start)) && (len(start) > 0 || len(f.notWritten(server)) == 0)
}

// LacksStart reports whether server starts nothing, as SquadAI wrote it once.
// The rest of it can be the user's.
func (f EntryFields) LacksStart(server map[string]any) bool {
	start := codexconfig.StartOf(server)
	return len(start) == 0 && f.Wrote(startField, codexconfig.AnyVersion(start))
}

// Wrote reports whether SquadAI gave field this value.
func (f EntryFields) Wrote(field string, value any) bool {
	return slices.Contains(f[field], fieldDigest(field, value))
}

// With returns f with a server that starts like this one, and these values.
func (f EntryFields) With(server, values map[string]any) EntryFields {
	out := EntryFields{}
	maps.Copy(out, f)
	add := func(field string, value any) {
		if sum := fieldDigest(field, value); !slices.Contains(out[field], sum) {
			sums := append(slices.Clone(out[field]), sum)
			out[field] = sums[max(0, len(sums)-keptDigests):]
		}
	}
	add(startField, codexconfig.AnyVersion(codexconfig.StartOf(server)))
	for field, value := range values {
		add(field, value)
	}
	return out
}

func fieldDigest(field string, value any) string {
	data, _ := json.Marshal([]any{field, value})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// ReadEntryFields returns what is on record for the children of key in
// configFile. A child that an older version recorded is missing.
func ReadEntryFields(projectRoot, configFile, key string) (map[string]EntryFields, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, err
	}
	return doc.ManagedFiles[configFile].EntryFields[key], nil
}

// WriteEntryFields records exactly entries as the children that SquadAI owns
// under key in configFile. It leaves a record that already says so alone.
func WriteEntryFields(projectRoot, configFile, key string, entries map[string]EntryFields) error {
	names := slices.Sorted(maps.Keys(entries))
	was, tracked, err := ReadManagedEntries(projectRoot, configFile, key)
	if err != nil {
		return err
	}
	fields, err := ReadEntryFields(projectRoot, configFile, key)
	if err != nil {
		return err
	}
	same := func(a, b EntryFields) bool { return maps.EqualFunc(a, b, slices.Equal[[]string]) }
	if tracked && slices.Equal(was, names) && maps.EqualFunc(fields, entries, same) {
		return nil
	}
	if err := WriteManagedEntries(projectRoot, configFile, key, names); err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}
	entry := doc.ManagedFiles[configFile]
	if entry.EntryFields == nil {
		entry.EntryFields = map[string]map[string]EntryFields{}
	}
	entry.EntryFields[key] = entries
	doc.ManagedFiles[configFile] = entry
	return writeDoc(projectRoot, file, doc)
}

// UserFields names what the user added to or changed in the children that go when
// SquadAI's part of the file at path does, as in "context7 (env.KEY, timeout)".
// With keys, only what is under those counts. For a child without a record of its
// values it names every variable and header, and says that their origin is not known.
func UserFields(projectRoot, path string, keys ...string) ([]string, error) {
	var out []string
	if codexconfig.IsConfig(path) {
		p, err := codexconfig.PlanFor(path, projectRoot, nil)
		fields := p.UserFields()
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			if len(fields[name]) > 0 {
				out = append(out, domain.OneLine(fmt.Sprintf("%s (%s)", name, strings.Join(fields[name], ", "))))
			}
		}
		return out, err
	}
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return nil, nil
	}
	stale, _, err := InspectStaleParts(projectRoot, path, keys...)
	if err != nil || !stale.Found {
		return nil, err
	}
	before, err := fileutil.ReadJSONFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	after, err := fileutil.DecodeJSONObject(stale.Stripped)
	if err != nil {
		return nil, fmt.Errorf("read what is left of %s: %w", path, err)
	}
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, path)
	if err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(before)) {
		children, _ := before[key].(map[string]any)
		left, _ := after[key].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(children)) {
			if left[name] != nil {
				continue
			}
			child, _ := children[name].(map[string]any)
			record, origin := doc.ManagedFiles[configFile].EntryFields[key][name], ""
			if !record.Started(child) {
				child, origin = keysOf(child), ", nothing on record says who set this"
			}
			if added := record.notWritten(child); len(added) > 0 {
				out = append(out, domain.OneLine(fmt.Sprintf("%s (%s%s)", name, strings.Join(added, ", "), origin)))
			}
		}
	}
	return out, nil
}

// keysOf returns the parts of server that hold variables and headers.
func keysOf(server map[string]any) map[string]any {
	out := map[string]any{}
	for _, field := range []string{"env", "environment", "headers"} {
		if entries, _ := server[field].(map[string]any); len(entries) > 0 {
			out[field] = entries
		}
	}
	return out
}

func (f EntryFields) notWritten(child map[string]any) []string {
	var out []string
	for field, value := range child {
		if f.Wrote(field, value) {
			continue
		}
		entries, _ := value.(map[string]any)
		for entry, v := range entries {
			if !f.Wrote(field+"."+entry, v) {
				out = append(out, field+"."+entry)
			}
		}
		if len(entries) == 0 {
			out = append(out, field)
		}
	}
	slices.Sort(out)
	return out
}
