package fileutil

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestKeyOrder_AC_1_MarshalKeepsOrderAtEveryLevel(t *testing.T) {
	original := []byte(`{"z":1,"a":{"n":"x","b":{"y":1,"c":2}},"gone":true,"m":[{"q":1,"d":2}]}`)
	var doc map[string]any
	if err := json.Unmarshal(original, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "gone")
	doc["new2"], doc["new1"] = "<b>&", map[string]any{}
	doc["a"].(map[string]any)["added"] = nil

	got, err := ReadKeyOrder(original).Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "z": 1,
  "a": {
    "n": "x",
    "b": {
      "y": 1,
      "c": 2
    },
    "added": null
  },
  "m": [
    {
      "d": 2,
      "q": 1
    }
  ],
  "new1": {},
  "new2": "<b>&"
}
`
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestKeyOrder_AC_2_SortedOrMissingInputMatchesMarshalIndent(t *testing.T) {
	doc := map[string]any{"b": 1.5, "a": map[string]any{"d": []any{}, "c": "x"}, "e": map[string]string{"z": "1", "y": "2"}, "n": map[string]any(nil)}
	sorted, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := string(sorted) + "\n"
	for name, original := range map[string]string{"empty": "", "not JSON": "{\"b\": tru", "array": "[1]", "sorted": want} {
		got, err := ReadKeyOrder([]byte(original)).Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s input: got:\n%s\nwant:\n%s", name, got, want)
		}
	}
	got, err := MarshalForFile("", filepath.Join(t.TempDir(), "missing.json"), doc)
	if err != nil || string(got) != want {
		t.Errorf("missing file: err %v, got:\n%s", err, got)
	}
}

func TestKeyOrder_RepeatedKeyKeepsFirstPlaceAndLastValue(t *testing.T) {
	order := ReadKeyOrder([]byte(`{"a":{"x":1},"b":1,"a":{"z":1,"y":2}}`))
	if got := order.Keys(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("keys = %v", got)
	}
	if got := order.Child("a").Keys(); !reflect.DeepEqual(got, []string{"z", "y"}) {
		t.Errorf("keys under a = %v, want those of the value JSON parsers keep", got)
	}
}

func TestKeyOrder_ReadsPastArrays(t *testing.T) {
	order := ReadKeyOrder([]byte(`{"z":[1,"x",[],{"b":[2]}],"y":{"d":[{}],"c":2},"a":2}`))
	if got := strings.Join(order.Keys(), " "); got != "z y a" {
		t.Errorf("keys = %q", got)
	}
	if got := strings.Join(order.Child("y").Keys(), " "); got != "d c" {
		t.Errorf("keys under y = %q", got)
	}
}

func TestMarshalForFile_UnreadableFileIsAnError(t *testing.T) {
	if _, err := MarshalForFile("", t.TempDir(), map[string]any{}); err == nil {
		t.Error("a path that cannot be read must not silently fall back to sorted keys")
	}
}

func TestKeyOrder_ChangesToACloneLeaveTheOriginalAlone(t *testing.T) {
	const doc = `{"z": {"b": 1, "a": 2, "c": 3}, "y": 1}`
	order := ReadKeyOrder([]byte(doc))
	clone := order.Clone()
	clone.Remove("z")
	clone.Child("z").Remove("b")
	clone.Child("z").Insert(0, "new")
	if got := order.Keys(); !slices.Equal(got, []string{"z", "y"}) {
		t.Errorf("keys = %v", got)
	}
	if got := order.Child("z").Keys(); !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Errorf("keys of z = %v", got)
	}
	if got := clone.Child("z").Keys(); !slices.Equal(got, []string{"new", "a", "c"}) {
		t.Errorf("keys of z in the clone = %v", got)
	}
}

func TestReadKeyOrder_ANumberThatIsTooLargeKeepsTheOrder(t *testing.T) {
	order := ReadKeyOrder([]byte(`{"b": {"limit": 1e400, "a": 1}, "a": [-1e999]}`))
	if got, want := order.Keys(), []string{"b", "a"}; !slices.Equal(got, want) {
		t.Errorf("got the keys %v, want %v", got, want)
	}
	if got, want := order.Child("b").Keys(), []string{"limit", "a"}; !slices.Equal(got, want) {
		t.Errorf("got the keys %v in b, want %v", got, want)
	}
}
