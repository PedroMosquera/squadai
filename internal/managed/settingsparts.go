package managed

import (
	"maps"
	"slices"
)

// settingsRecord is what the settings component knows about its parts of one
// top-level key.
type settingsRecord struct {
	// Wrote holds the parts it wrote, with their values.
	Wrote any `json:"wrote,omitempty"`
	// Found holds the parts that the setup asks for and the file had already.
	Found any `json:"found,omitempty"`
	// Older holds such rules from the first run after an upgrade. Up to 0.11.0
	// the record does not tell the setup's from the user's, so the setup can add
	// to them, but a change needs consent and a removal leaves them.
	Older any `json:"older,omitempty"`
	// Mixed keys hold something the user would miss. They are not written to
	// managed_keys, because versions up to 0.11.0 replace those as a whole.
	Mixed bool `json:"mixed,omitempty"`
}

func (r settingsRecord) ours() bool { return r.Wrote != nil || r.Found != nil || r.Older != nil }

func (r settingsRecord) parts(key string) (wrote, found, older []part) {
	return partsOf(key, r.Wrote), partsOf(key, r.Found), partsOf(key, r.Older)
}

type SettingsOptions struct {
	// Overwrite lists the keys in which the user agreed to have values replaced.
	Overwrite []string
	// Elsewhere reports whether another component looks after a hook command or
	// a variable without a record.
	Elsewhere func(text string) bool
}

type SettingsMerge struct {
	// Values holds the new value of each key, nil for one to take out.
	Values map[string]any
	// Changed says whether Values differs from the file.
	Changed bool
	// Conflicts holds the keys with a value of the user's that was there first
	// and has to give way, as they are when the user agrees. Values keeps it.
	Conflicts map[string]any
	// Kept names the user's values that stand where the setup wants another,
	// Unsure those the setup dropped and SquadAI may not have written, first the
	// ones that let something through.
	Kept, Unsure []string
	// Others holds the parts of each key that other components have on record,
	// as paths beneath it.
	Others map[string][][]string
	// Gone holds those of Others that the caller took out of the file.
	Gone map[string][][]string

	records map[string]settingsRecord
	strict  []string // the part of Unsure that asks or denies
}

// Wrote returns the parts of key that are the settings component's own.
func (m SettingsMerge) Wrote(key string) any { return m.records[key].Wrote }

// Shared returns the parts of key that the setup asks for and that can be the user's.
func (m SettingsMerge) Shared(key string) any {
	_, found, older := m.records[key].parts(key)
	return valueOf(key, slices.Concat(found, older))
}

// Refuse leaves key as the file and the record have it. value is what it becomes
// when the user agrees.
func (m *SettingsMerge) Refuse(key string, value any) {
	m.Conflicts[key] = value
	delete(m.Values, key)
	delete(m.records, key)
	delete(m.Gone, key)
}

// MergeSettings merges the values that the setup declares into have, part by
// part, and takes out those it no longer declares. What the user added stays.
// So does a part that the user changed when its key is one of yielding, or when
// it is a stricter rule. The record does not change: see RecordSettings.
func MergeSettings(projectRoot, configFile string, yielding []string, want, have map[string]any, opts SettingsOptions) (SettingsMerge, error) {
	mu.Lock()
	doc, _, rel, err := loadFor(projectRoot, configFile)
	mu.Unlock()
	if err != nil {
		return SettingsMerge{}, err
	}
	entry := doc.ManagedFiles[rel]
	m := SettingsMerge{Values: make(map[string]any), Conflicts: make(map[string]any), Others: make(map[string][][]string), records: make(map[string]settingsRecord)}
	keys := slices.Concat(yielding, slices.Collect(maps.Keys(want)), slices.Collect(maps.Keys(entry.Settings)))
	for _, key := range union(keys, nil) {
		_, declared := want[key]
		record, onRecord := entry.Settings[key]
		if declared || onRecord || entry.whole(key) && have[key] != nil {
			m.merge(key, want[key], have[key], entry, record, onRecord, !slices.Contains(yielding, key), opts)
		}
	}
	m.Unsure = append(m.Unsure, m.strict...)
	return m, nil
}

func (m *SettingsMerge) merge(key string, want, have any, entry managedFileEntry, record settingsRecord, onRecord, firm bool, opts SettingsOptions) {
	forms := inOneForm(key, want, have, record.Wrote, record.Found, record.Older)
	inFile := have
	want, have, record.Wrote, record.Found, record.Older = forms[0], forms[1], forms[2], forms[3], forms[4]
	doc := map[string]any{key: clone(have)}
	if have == nil {
		delete(doc, key)
	}
	paths, narrowed := entry.recorded(key, have)
	oldClaim := !onRecord && (narrowed || entry.whole(key) || entry.incomplete())
	elsewhere := func(p part) bool {
		text := p.path[len(p.path)-1]
		if p.kind == hook {
			fields, _ := p.value.(map[string]any)
			text, _ = fields["command"].(string)
		}
		return opts.Elsewhere != nil && p.kind != element && opts.Elsewhere(text)
	}

	wroteParts, foundParts, olderParts := record.parts(key)
	recorded, fromOlder := make(map[string]any), make(map[string]bool)
	for _, p := range olderParts {
		fromOlder[p.id] = true
	}
	for _, p := range wroteParts {
		recorded[p.id] = p.value
	}
	asked := make(map[string]bool)
	wanted := slices.DeleteFunc(partsOf(key, want), func(p part) bool {
		before := asked[p.id]
		asked[p.id] = true
		return before
	})
	for _, p := range wroteParts {
		current, state := p.find(doc)
		if asked[p.id] || state != present || !same(current, p.value) || p.among(paths) {
			continue
		}
		if rule := entry.ruleBelow(p); rule != "" {
			p.value = rule
			p.set(doc, nil)
		} else {
			p.drop(doc)
		}
	}
	paths, _ = entry.recorded(key, doc[key])

	for _, p := range wanted {
		if current, state := p.find(doc); oldClaim && state == present && same(current, p.value) && ruleSet(p.path) != nil && !p.among(paths) {
			olderParts, fromOlder[p.id] = append(olderParts, p), true
		}
	}

	// A new rule can weaken those for the same tool that the user had first, wherever it goes.
	rulesFirst := func(p part) bool {
		set := ruleSet(p.path)
		if set == nil || entry.whole(key) {
			return false
		}
		beside := func(q part) bool {
			return slices.Equal(ruleSet(q.path), set) && sameTool(p.path[len(set):], q.path[len(set):])
		}
		if slices.ContainsFunc(wroteParts, beside) {
			return false
		}
		older := slices.ContainsFunc(olderParts, beside)
		return slices.ContainsFunc(partsOf(key, have), func(q part) bool {
			switch {
			case !beside(q) || q.among(paths):
				return false
			case !older:
				return true
			}
			settled := slices.ContainsFunc(wanted, func(w part) bool { return w.id == q.id && same(w.value, q.value) })
			stronger := RuleStrength(q.value) - RuleStrength(p.value)
			return !settled && (stronger < 0 || stronger > 0 && coversTools(q.path[len(set):], p.path[len(set):]))
		})
	}
	agreed := slices.Contains(opts.Overwrite, key)
	var wrote, found, older, clashes []part
	mine := make(map[string]bool)
	for _, p := range wanted {
		current, state := p.find(doc)
		before, wasMine := recorded[p.id]
		claimed := wasMine || !onRecord && entry.whole(key)
		there := p
		there.value = current
		switch {
		case state == present && same(current, p.value):
			mine[p.id] = wasMine && same(before, current) || !onRecord && entry.whole(key) && !p.protects()
		case agreed && (firm || state != blocked),
			state == absent && !rulesFirst(p),
			state == present && wasMine && same(before, current),
			firm && state == present && there.among(paths),
			firm && claimed && !p.weakens(current):
			mine[p.id] = true
			p.set(doc, func(id string) bool { return mine[id] })
		case firm && !p.weakens(current):
			clashes = append(clashes, p)
			continue
		default:
			m.Kept = append(m.Kept, p.label())
			continue
		}
		switch {
		case mine[p.id]:
			wrote = append(wrote, p)
		case p.among(paths):
		case fromOlder[p.id]:
			older = append(older, p)
		default:
			found = append(found, p)
		}
	}
	for _, p := range slices.Concat(foundParts, olderParts) {
		if current, state := p.find(doc); !asked[p.id] && state == present && same(current, p.value) {
			m.unsure(p)
		}
	}
	if len(clashes) > 0 {
		agreedTo := map[string]any{key: clone(doc[key])}
		for _, p := range clashes {
			p.set(agreedTo, func(string) bool { return false })
		}
		m.Conflicts[key] = agreedTo[key]
	}

	// Of a part that an older version may have written, nothing is lost when one
	// replaces the key by what the setup asks for.
	settled := oldClaim || onRecord && !record.Mixed
	harmless := make(map[string]bool)
	for _, p := range older {
		harmless[p.id] = true
	}
	for _, p := range found {
		harmless[p.id] = oldClaim || settled && slices.ContainsFunc(foundParts, func(q part) bool { return q.id == p.id })
	}
	next := settingsRecord{Wrote: valueOf(key, wrote), Found: valueOf(key, found), Older: valueOf(key, older)}
	for _, p := range partsOf(key, doc[key]) {
		if mine[p.id] || harmless[p.id] || p.among(paths) || elsewhere(p) && (settled || p.kind == hook) {
			continue
		}
		next.Mixed = true
		if oldClaim && !asked[p.id] && (!p.protects() || slices.ContainsFunc(wanted, p.loosens)) {
			m.unsure(p)
		}
	}
	m.records[key], m.Others[key] = next, paths
	if same(doc[key], have) {
		m.Values[key] = inFile
		return
	}
	m.Values[key], m.Changed = doc[key], true
}

func (m *SettingsMerge) unsure(p part) {
	if p.protects() {
		m.strict = append(m.strict, p.label())
	} else {
		m.Unsure = append(m.Unsure, p.label())
	}
}

// among reports whether one of paths, as in ManagedPaths, names p or an object
// or list that p is in.
func (p part) among(paths [][]string) bool {
	path := p.path[1:]
	if p.kind == hook {
		return false
	}
	text, isText := p.value.(string)
	return slices.ContainsFunc(paths, func(q []string) bool {
		return len(q) <= len(path) && slices.Equal(q, path[:len(q)]) || isText && slices.Equal(q, append(slices.Clone(path), text))
	})
}

// whole reports whether entry claims all of key, as versions up to 0.11.0 did
// for what the settings component wrote.
func (entry managedFileEntry) whole(key string) bool {
	_, narrowed := entry.recorded(key, nil)
	_, onRecord := entry.Settings[key]
	return !narrowed && !onRecord && slices.Contains(entry.ManagedKeys, key)
}

// incomplete reports whether a version before 0.11.0 made entry. Its permissions
// step could drop what other components had on record.
func (entry managedFileEntry) incomplete() bool {
	for key, rule := range legacyOwned {
		if _, paths := entry.ManagedPaths[key]; !paths && slices.Contains(entry.ManagedKeys, key) && slices.Contains(entry.ManagedKeys, rule.marker) {
			return true
		}
	}
	return false
}

// WithoutSettingsRecord reports whether configFile is on record without a word
// about settings, as versions up to 0.11.0 leave it.
func WithoutSettingsRecord(projectRoot, configFile string) (bool, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, configFile)
	entry, known := doc.ManagedFiles[configFile]
	return known && len(entry.Settings) == 0, err
}

// RecordSettings stores what m says about the parts of each key, and writes
// nothing when that is on record already.
func RecordSettings(projectRoot, configFile string, m SettingsMerge) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}
	if doc.ManagedFiles == nil {
		doc.ManagedFiles = make(map[string]managedFileEntry)
	}
	entry := doc.ManagedFiles[configFile]
	records := make(map[string]settingsRecord)
	maps.Copy(records, entry.Settings)
	for key, record := range m.records {
		if m.Values[key] == nil {
			delete(records, key)
		} else {
			records[key] = record
		}
	}
	forgotten := false
	for key := range m.records {
		if paths, byPath := entry.ManagedPaths[key]; m.Values[key] == nil && byPath && len(paths) == 0 {
			delete(entry.ManagedPaths, key)
			forgotten = true
		}
	}
	for key, gone := range m.Gone {
		if len(gone) == 0 {
			continue
		}
		paths, byPath := entry.ManagedPaths[key]
		if !byPath {
			paths = m.Others[key] // what an older version has on record as a whole
		}
		others := slices.DeleteFunc(slices.Clone(paths), func(p []string) bool {
			return slices.ContainsFunc(gone, func(q []string) bool { return slices.Equal(p, q) })
		})
		if entry.ManagedPaths == nil {
			entry.ManagedPaths = make(map[string][][]string)
		}
		entry.ManagedPaths[key], forgotten = others, true
	}
	if !forgotten && (textOf(records) == textOf(entry.Settings) || len(records) == 0 && len(entry.Settings) == 0) {
		return nil
	}
	entry.Settings = records
	for key := range m.records {
		_, others := entry.recorded(key, nil)
		if m.Values[key] == nil && len(entry.ManagedPaths[key])+len(entry.ManagedEntries[key]) == 0 {
			others = false
		}
		if others || records[key].ours() {
			entry.ManagedKeys = union(entry.ManagedKeys, []string{key})
		} else {
			entry.ManagedKeys = slices.DeleteFunc(entry.ManagedKeys, func(k string) bool { return k == key })
		}
	}
	if doc.ManagedFiles[configFile] = entry; len(entry.ManagedKeys)+len(entry.Settings) == 0 {
		delete(doc.ManagedFiles, configFile)
	}
	return writeDoc(projectRoot, file, doc)
}

// WithoutSettings returns value, the one configFile has for key, without the
// parts that the settings component wrote.
func WithoutSettings(projectRoot, configFile, key string, value any) (any, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, err
	}
	return without(key, value, doc.ManagedFiles[configFile].Settings[key].Wrote), nil
}

// forOlderVersions returns doc with its mixed keys in the form that versions
// up to 0.11.0 do no harm with. complete is the way back.
func (doc sidecarDoc) forOlderVersions() sidecarDoc {
	files := make(map[string]managedFileEntry, len(doc.ManagedFiles))
	for file, entry := range doc.ManagedFiles {
		entry.ManagedKeys = slices.DeleteFunc(slices.Clone(entry.ManagedKeys), func(key string) bool { return entry.Settings[key].Mixed })
		if entry.ManagedKeys == nil {
			entry.ManagedKeys = []string{}
		}
		entry.ManagedEntries = maps.Clone(entry.ManagedEntries)
		for key, record := range entry.Settings {
			if record.Mixed && entry.ManagedEntries[key] == nil {
				if entry.ManagedEntries == nil {
					entry.ManagedEntries = make(map[string][]string)
				}
				entry.ManagedEntries[key] = []string{}
			}
		}
		files[file] = entry
	}
	if doc.ManagedFiles != nil {
		doc.ManagedFiles = files
	}
	return doc
}

func (doc sidecarDoc) complete() {
	for file, entry := range doc.ManagedFiles {
		for key, record := range entry.Settings {
			if names, ok := entry.ManagedEntries[key]; record.Mixed && ok && len(names) == 0 {
				delete(entry.ManagedEntries, key)
			}
			if record.ours() {
				entry.ManagedKeys = union(entry.ManagedKeys, []string{key})
			}
		}
		// An empty path would claim all of its key.
		for key, paths := range entry.ManagedPaths {
			entry.ManagedPaths[key] = slices.DeleteFunc(paths, func(path []string) bool { return len(path) == 0 })
		}
		keys := slices.Concat(slices.Collect(maps.Keys(entry.ManagedEntries)), slices.Collect(maps.Keys(entry.ManagedPaths)))
		if missing := slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(entry.ManagedKeys, k) }); len(missing) > 0 {
			entry.ManagedKeys = union(entry.ManagedKeys, missing)
		}
		doc.ManagedFiles[file] = entry
	}
}
