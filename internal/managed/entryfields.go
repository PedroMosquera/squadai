package managed

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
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
// any version of its package.
func (f EntryFields) Started(server map[string]any) bool {
	return f.Wrote(startField, codexconfig.AnyVersion(codexconfig.StartOf(server)))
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
