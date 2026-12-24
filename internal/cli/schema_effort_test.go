package cli

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestProjectSchema_EffortEnum_AC_2(t *testing.T) {
	data, err := buildProjectSchema()
	if err != nil {
		t.Fatal(err)
	}
	var schema any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	enums := enumsOfProperty(schema, "effort")
	if len(enums) == 0 {
		t.Fatal("schema has no effort enum")
	}
	for _, enum := range enums {
		for _, level := range []string{"low", "medium", "high", "xhigh", "max", "normal"} {
			if !slices.Contains(enum, any(level)) {
				t.Errorf("effort enum %v lacks %q", enum, level)
			}
		}
	}
}

func enumsOfProperty(node any, name string) [][]any {
	var out [][]any
	switch n := node.(type) {
	case map[string]any:
		for k, v := range n {
			if m, ok := v.(map[string]any); ok && k == name {
				if enum, ok := m["enum"].([]any); ok {
					out = append(out, enum)
				}
			}
			out = append(out, enumsOfProperty(v, name)...)
		}
	case []any:
		for _, v := range n {
			out = append(out, enumsOfProperty(v, name)...)
		}
	}
	return out
}
