package managed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func object(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return out
}

func TestShareKeys_OwnsAKeyOnlyAsFarAsTheRecordSays(t *testing.T) {
	for name, tc := range map[string]struct {
		record, have, want string
		out                string
		owned              bool
	}{
		"no record":                         {`{}`, `{"k":{"MY":"x"}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1"}}`, false},
		"key alone":                         {`{"managed_keys":["k"]}`, `{"k":{"A":"0"}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1"}}`, true},
		"entry beside the user's":           {`{"managed_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":{"MY":"x","e":1}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1","e":1}}`, false},
		"entry and nothing else":            {`{"managed_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":{"e":1}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1","e":1}}`, true},
		"entry the user took out":           {`{"managed_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":{"MY":"x"}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1"}}`, false},
		"entry of a whole key":              {`{"managed_keys":["k"],"whole_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":{"OLD":"x","e":1}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1","e":1}}`, true},
		"list entry beside the user's":      {`{"managed_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":["mine","e"]}`, `{"k":["a"]}`, `{"k":["a","e"]}`, false},
		"list entry and nothing else":       {`{"managed_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":["e"]}`, `{"k":["a"]}`, `{"k":["a","e"]}`, true},
		"text of the user's under an entry": {`{"managed_keys":["k"],"managed_entries":{"k":["e"]}}`, `{"k":"mine"}`, `{"k":"a"}`, `{"k":"a"}`, false},
		"text the user changed":             {`{"managed_keys":["k"],"managed_paths":{"k":[["V","1"]]}}`, `{"k":{"V":"0"}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1","V":"0"}}`, false},
		"text as written":                   {`{"managed_keys":["k"],"managed_paths":{"k":[["V","1"]]}}`, `{"k":{"V":"1"}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1","V":"1"}}`, true},
		"declared text wins":                {`{"managed_keys":["k"],"managed_paths":{"k":[["V","1"]]}}`, `{"k":{"V":"1"}}`, `{"k":{"V":"2"}}`, `{"k":{"V":"2"}}`, true},
		"nested list in file order":         {`{"managed_keys":["k"],"managed_paths":{"k":[["deny","a"],["deny","b"]]}}`, `{"k":{"deny":["b","a"]}}`, `{"k":{"deny":["c"],"allow":["x"]}}`, `{"k":{"deny":["c","b","a"],"allow":["x"]}}`, true},
		"user's rule in a nested list":      {`{"managed_keys":["k"],"managed_paths":{"k":[["deny","a"]]}}`, `{"k":{"deny":["mine","a"]}}`, `{"k":{"allow":["x"]}}`, `{"k":{"deny":["a"],"allow":["x"]}}`, false},
		"tracked and empty":                 {`{"managed_keys":["k"],"managed_paths":{"k":[]}}`, `{"k":{"MY":"x"}}`, `{"k":{"A":"1"}}`, `{"k":{"A":"1"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			var entry managedFileEntry
			if err := json.Unmarshal([]byte(tc.record), &entry); err != nil {
				t.Fatal(err)
			}
			if err := writeSidecar(project, sidecarDoc{ManagedFiles: map[string]managedFileEntry{"s.json": entry}}); err != nil {
				t.Fatal(err)
			}
			have := object(t, tc.have)
			out, owned, err := ShareKeys(project, filepath.Join(project, "s.json"), object(t, tc.want), have)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(out, object(t, tc.out)) {
				t.Errorf("out = %v, want %s", out, tc.out)
			}
			if slices.Contains(owned, "k") != tc.owned {
				t.Errorf("owned = %v, want k in it: %v", owned, tc.owned)
			}
			if !reflect.DeepEqual(have, object(t, tc.have)) {
				t.Errorf("have was changed to %v", have)
			}
		})
	}
}

func TestForgetKeys_LeavesAWholeKeyOnRecord(t *testing.T) {
	project := t.TempDir()
	if err := ClaimKeys(project, "s.json", []string{"plugin", "model"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedEntries(project, "s.json", "plugin", []string{"p"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedEntries(project, "s.json", "mcp", []string{"m"}); err != nil {
		t.Fatal(err)
	}
	if err := ForgetKeys(project, "s.json", "plugin", "mcp"); err != nil {
		t.Fatal(err)
	}
	if keys, err := ReadManagedKeys(project, "s.json"); err != nil || !slices.Equal(keys, []string{"model", "plugin"}) {
		t.Errorf("keys = %v, %v, want model and plugin", keys, err)
	}
	if _, tracked, _ := ReadManagedEntries(project, "s.json", "plugin"); tracked {
		t.Error("the entries of plugin are still on record")
	}
}

func TestInspectStaleParts_LeavesTheRestOfAWholeKey(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "s.json")
	if err := os.WriteFile(path, []byte(`{"plugin":["declared","p"],"model":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ClaimKeys(project, path, []string{"plugin", "model"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedEntries(project, path, "plugin", []string{"p"}); err != nil {
		t.Fatal(err)
	}
	stale, _, err := InspectStaleParts(project, path, "plugin")
	if err != nil {
		t.Fatal(err)
	}
	if got := object(t, string(stale.Stripped)); !reflect.DeepEqual(got, object(t, `{"plugin":["declared"],"model":"x"}`)) {
		t.Errorf("stripped = %v", got)
	}
}
