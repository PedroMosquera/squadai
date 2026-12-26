package fileutil

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadJSONFile_KeepsNumbersThatFloat64Rounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	const content = `{"big":12345678901234567890,"id":[9007199254740993],"long":0.12345678901234567891,"huge":1e999,"tiny":1e-999}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := ReadJSONFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &want); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("written back as %s, want %s", out, content)
	}
}

func TestDecodeJSONObject_OrdinaryNumbersAreFloat64(t *testing.T) {
	doc, err := DecodeJSONObject([]byte(`{"n":[0,10,2.5,1.10,1e3,9007199254740992]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"n": []any{0.0, 10.0, 2.5, 1.1, 1000.0, 9007199254740992.0}}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("got %#v, want %#v", doc, want)
	}
}

func TestDecodeJSONObject_RejectsWhatIsNotOneObject(t *testing.T) {
	for _, data := range []string{"[]", "{} {}", "{", `"x"`} {
		if doc, err := DecodeJSONObject([]byte(data)); err == nil || doc != nil {
			t.Errorf("%q decoded to %v, want an error", data, doc)
		}
	}
	for _, data := range []string{"", "null"} {
		if doc, err := DecodeJSONObject([]byte(data)); len(doc) != 0 || err != nil {
			t.Errorf("%q decoded to %v, %v, want no keys", data, doc, err)
		}
	}
}
