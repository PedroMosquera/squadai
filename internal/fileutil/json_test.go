package fileutil

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadJSONFile_NotExist_ReturnsNilNil(t *testing.T) {
	got, err := ReadJSONFile(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil map, got %v", got)
	}
}

func TestReadJSONFile_BlankFileHoldsAnEmptyObject(t *testing.T) {
	for _, content := range []string{"", " \n\t\r\n", "\uFEFF", "\uFEFF\n", "null"} {
		path := filepath.Join(t.TempDir(), "blank.json")
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadJSONFile(path); err != nil || got == nil || len(got) != 0 {
			t.Errorf("%q: got %v, %v, want an empty object", content, got, err)
		}
	}
}

func TestReadJSONFile_ValidJSON_ReturnsParsed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	data := []byte(`{"key": "value", "num": 42}`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadJSONFile(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got["key"] != "value" {
		t.Errorf(`got["key"] = %v, want "value"`, got["key"])
	}
}

func TestReadJSONFile_InvalidJSON_ReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte(`{not valid json`), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := ReadJSONFile(path)
	if err == nil {
		t.Fatal("expected error for invalid JSON, got nil")
	}
}

func TestDecodeJSONObject_SaysWhereAndWhyAFileCannotBeRewritten(t *testing.T) {
	mine := map[string]any{"a": 1.0, "url": "https://x//y /* no comment */"}
	const rest = "\"a\": 1,\n  \"url\": \"https://x//y /* no comment */\""
	for name, tc := range map[string]struct {
		data   string
		line   int
		reason string
		doc    map[string]any
	}{
		"line comment":            {"{\n  // why\n  " + rest + "\n}", 2, "comment", mine},
		"comment of an old Mac":   {"{\n  // why\r  " + rest + "\n}", 2, "comment", mine},
		"comment after a value":   {"{\n  " + rest + " // why, }\n}", 3, "comment", mine},
		"block comment":           {"{\n  " + rest + "\n/* a\n , b */}", 4, "comment", mine},
		"comment before the file": {"\uFEFF// mine\n{" + rest + "}", 1, "comment", mine},
		"comma before a brace":    {"{\n  " + rest + ",\n}", 3, "comma", mine},
		"comma before a bracket":  {"{\"a\": [\n1,\n2,\n]}", 3, "comma", map[string]any{"a": []any{1.0, 2.0}}},
		"comma after a text":      {"{\"a\": [\n\"x\",]}", 2, "comma", map[string]any{"a": []any{"x"}}},
		"comma, comment, brace":   {"{\n  " + rest + ", // why\n}", 3, "comma", mine},
		"only a comment":          {"\n// {}\n", 2, "comment", map[string]any{}},
		"key twice":               {"{\n  \"b\": {\"a\": 1},\n  \"a\": 1,\n  \"b\":\n 2}", 4, `"b" twice`, map[string]any{"a": 1.0, "b": 2.0}},
		"another encoding":        {"{\n  \"a\": \"Jos\xe9\"\n}", 2, "not in UTF-8", map[string]any{"a": "Jos\uFFFD"}},
		"half a character":        {"{\"a\":\n\"\\ud83d\"}", 2, "not in UTF-8", map[string]any{"a": "\uFFFD"}},
		"half beside a whole":     {"{\"a\":\n\"\\ufffd\\ud83d\"}", 2, "not in UTF-8", map[string]any{"a": "\uFFFD\uFFFD"}},
		"half beside a backslash": {`{"a": "\\ufffd\ud83d"}`, 1, "not in UTF-8", map[string]any{"a": `\ufffd` + "\uFFFD"}},
		"key twice after 1e400":   {"{\"n\": 1e400,\n\"b\": 1, \"b\": 2}", 2, `"b" twice`, map[string]any{"n": json.Number("1e400"), "b": 2.0}},
		"key twice in a list":     {"{\"a\": [{\"b\": 1}, {\"b\": [],\n\"\\u0062\": 2}]}", 2, `"b" twice`, map[string]any{"a": []any{map[string]any{"b": 1.0}, map[string]any{"b": 2.0}}}},
		"no comma":                {"{\n  \"a\": 1\n  \"b\": 2\n}", 3, "not valid JSON", nil},
		"comment and no comma":    {"{ // why\n  \"a\": 1\n  \"b\": 2\n}", 3, "not valid JSON", nil},
		"ends too early":          {"{\n  \"a\": 1,\n", 2, "not valid JSON", nil},
		"open comment":            {"{\n  \"a\": 1 /* why\n}", 2, "not valid JSON", nil},
		"open comment at the end": {"{\n  \"a\": 1\n}\n/* why *\n", 4, "not valid JSON", nil},
		"no end of a comment":     {"{\n  \"a\": 1\n}\n/*/", 4, "not valid JSON", nil},
		"only a comma in braces":  {"{\n  \"a\": {,}\n}", 2, "not valid JSON", nil},
		"only a comma in a list":  {"{\n  \"a\": [ // why\n,]\n}", 3, "not valid JSON", nil},
		"two values":              {"{}\n{}", 2, "not valid JSON", nil},
		"list":                    {"\n[1]", 2, "no JSON object", nil},
		"text":                    {"\"a\"", 1, "no JSON object", nil},
	} {
		doc, err := DecodeJSONObject([]byte(tc.data))
		var problem *JSONProblem
		if !errors.As(err, &problem) {
			t.Errorf("%s: err = %v, want a JSONProblem", name, err)
			continue
		}
		if problem.Line != tc.line || !strings.Contains(problem.Error(), tc.reason) {
			t.Errorf("%s: %v, want line %d and %q", name, problem, tc.line, tc.reason)
		}
		if !reflect.DeepEqual(doc, tc.doc) || problem.Broken != (tc.doc == nil) {
			t.Errorf("%s: doc = %v, broken = %v, want %v", name, doc, problem.Broken, tc.doc)
		}
	}
}

func TestReadJSONFile_KeepsWhatOpenCodeReplacesInItsOwnFile(t *testing.T) {
	for data, want := range map[string]string{
		`{"a": "{env:B} {file:./c.md} {file:{env:HOME}/<d>.md}", "{env:E}": 1}`: "",
		`{"a": "use {env: {NODE_ENV: \"production\"}} \u00e9"}`:                 "",
		"{\"a\": \"{env:B}\",\n\"b\": \"\\u007bfile:./c}\"}":                    "line 2 has",
		`{"a": "{file:B}", "\u007benv:C}": 1}`:                                  "line 1 has",
		`{"a": "{env:FO\u004f}"}`:                                               "line 1 has",
		`{"a": "{file:.\/b}"}`:                                                  "line 1 has",
		`{"n": 1e400, "a": "\u007bfile:b}"}`:                                    "line 1 has",
		`{"a": "{env:\u007d", "b": "}"}`:                                        "line 1 has",
		`{"a": "say \u007bfile: here"}`:                                         "line 1 has",
		`{"a": "{file:{env:HOME}/\u006eame}"}`:                                  "line 1 has",
		`{"a": "{file:{env:HOME}/name"}`:                                        "line 1 has",
		`{"a": "{env:USER", "b": true, "c": "{env:MODEL}"}`:                     "line 1 has",
	} {
		for _, name := range []string{"opencode.json", "settings.json"} {
			path := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(path, []byte("\uFEFF"+data), 0644); err != nil {
				t.Fatal(err)
			}
			_, err := ReadJSONFile(path)
			_, second := MarshalForFile("", path, map[string]any{"a": 1})
			if want == "" || name != "opencode.json" {
				if err != nil || second != nil {
					t.Errorf("%s with %s: %v, %v, want no problem", name, data, err, second)
				}
			} else if err == nil || second == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s with %s: %v, %v, want %q", name, data, err, second, want)
			}
		}
	}
}

func TestMarshalForFile_RefusesAFileItWouldDamage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{\n  // mine\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if data, err := MarshalForFile("", path, map[string]any{"a": 1}); err == nil {
		t.Errorf("rendered %q for a file with a comment", data)
	}
}

func TestMarshalForFile_KeepsTheByteOrderMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("\uFEFF{\"b\":{\"y\":1},\"a\":2}"), 0644); err != nil {
		t.Fatal(err)
	}
	doc, err := ReadJSONFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := MarshalForFile("", path, doc)
	want := "\uFEFF{\n  \"b\": {\n    \"y\": 1\n  },\n  \"a\": 2\n}\n"
	if err != nil || string(data) != want {
		t.Errorf("got %q, %v, want %q", data, err, want)
	}
}
