package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/tokenprofile"
	"github.com/PedroMosquera/squadai/internal/tokenprofile/tokenizer"
)

const topFilesHeading = "Top files by tokens"

type budgetFileRow struct {
	Path     string `json:"path"`
	Category string `json:"category"`
	Bytes    int    `json:"bytes"`
	Tokens   int    `json:"tokens"`
}

type budgetDoc struct {
	TotalBytes  int                                     `json:"total_bytes"`
	TotalTokens int                                     `json:"total_tokens"`
	Files       []budgetFileRow                         `json:"files"`
	ByCategory  map[string]tokenprofile.CategorySummary `json:"by_category"`
}

// installForBudget initialises and applies a real opencode install in a temp
// project with a temp HOME, and leaves the working directory in the project.
func installForBudget(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	var initOut bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode", "--json"}, &initOut); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, initOut.String())
	}
	var applyOut bytes.Buffer
	if err := RunApply([]string{"--no-review", "--json"}, &applyOut); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, applyOut.String())
	}
}

func budgetJSON(t *testing.T, args ...string) (budgetDoc, string) {
	t.Helper()
	var buf bytes.Buffer
	if err := RunTokenBudget(append([]string{"--json"}, args...), &buf); err != nil {
		t.Fatalf("RunTokenBudget %v: %v", args, err)
	}
	var doc budgetDoc
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	return doc, buf.String()
}

// resizeThreeFiles overwrites three installed files (unique base names) with
// content of clearly different sizes, largest to smallest in the order
// returned, and returns their base names.
func resizeThreeFiles(t *testing.T) [3]string {
	t.Helper()
	doc, _ := budgetJSON(t)
	baseCount := map[string]int{}
	for _, f := range doc.Files {
		baseCount[filepath.Base(f.Path)]++
	}
	var picked []budgetFileRow
	for _, f := range doc.Files {
		// Only markdown files: overwriting a JSON config would invalidate the install.
		if filepath.Ext(f.Path) == ".md" && baseCount[filepath.Base(f.Path)] == 1 && len(picked) < 3 {
			picked = append(picked, f)
		}
	}
	if len(picked) < 3 {
		t.Fatalf("need three installed files with unique base names, files array has %d usable of %d", len(picked), len(doc.Files))
	}
	sizes := []int{60000, 30000, 15000}
	var names [3]string
	for i, f := range picked {
		content := strings.Repeat("word ", sizes[i]/5)
		if err := os.WriteFile(f.Path, []byte(content), 0o644); err != nil {
			t.Fatalf("overwrite %s: %v", f.Path, err)
		}
		names[i] = filepath.Base(f.Path)
	}
	return names
}

// topFilesSection returns the lines after the per-file heading.
func topFilesSection(t *testing.T, out string) []string {
	t.Helper()
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if strings.Contains(l, topFilesHeading) {
			return lines[i+1:]
		}
	}
	t.Fatalf("output has no %q section:\n%s", topFilesHeading, out)
	return nil
}

func lineIndexContaining(lines []string, sub string) int {
	for i, l := range lines {
		if strings.Contains(l, sub) {
			return i
		}
	}
	return -1
}

func TestRunTokenBudget_HumanOutput_ListsLargestFileFirst(t *testing.T) {
	installForBudget(t)
	names := resizeThreeFiles(t) // names[0] largest ... names[2] smallest

	var buf bytes.Buffer
	if err := RunTokenBudget(nil, &buf); err != nil {
		t.Fatalf("RunTokenBudget: %v", err)
	}
	section := topFilesSection(t, buf.String())
	idx := [3]int{}
	for i, n := range names {
		idx[i] = lineIndexContaining(section, n)
		if idx[i] < 0 {
			t.Fatalf("%s missing from per-file section:\n%s", n, buf.String())
		}
	}
	if !(idx[0] < idx[1] && idx[1] < idx[2]) {
		t.Errorf("want %v ordered largest first, got line indexes %v:\n%s", names, idx, buf.String())
	}
}

func TestPrintTokenBudgetHuman_ShowsOnlyTopTenFiles(t *testing.T) {
	r := &tokenprofile.Report{ByCategory: map[string]tokenprofile.CategorySummary{}}
	for i := 1; i <= 12; i++ {
		r.Entries = append(r.Entries, tokenprofile.Entry{
			Path: fmt.Sprintf("pkg/f%02d.md", i), Category: "agents", Bytes: i * 40, Tokens: i * 10,
		})
	}
	r.ByCategory["agents"] = tokenprofile.CategorySummary{Files: 12, Bytes: 12 * 40, Tokens: 780}
	r.TotalBytes, r.TotalTokens = 12*40, 780

	var buf bytes.Buffer
	printTokenBudgetHuman(&buf, r)
	section := topFilesSection(t, buf.String())

	for i := 3; i <= 12; i++ {
		if lineIndexContaining(section, fmt.Sprintf("pkg/f%02d.md", i)) < 0 {
			t.Errorf("pkg/f%02d.md should be in the per-file section:\n%s", i, buf.String())
		}
	}
	for _, low := range []string{"pkg/f01.md", "pkg/f02.md"} {
		if lineIndexContaining(section, low) >= 0 {
			t.Errorf("%s is below the top 10 and must not be listed:\n%s", low, buf.String())
		}
	}
}

func TestPrintTokenBudgetHuman_FileRowsCarryApproximateMarker(t *testing.T) {
	build := func(approx bool) string {
		r := &tokenprofile.Report{
			Entries: []tokenprofile.Entry{{Path: "uniq/only.md", Category: "agents", Bytes: 3000, Tokens: 777}},
			ByCategory: map[string]tokenprofile.CategorySummary{
				"agents": {Files: 1, Bytes: 3000, Tokens: 5000},
			},
			TotalBytes: 3000, TotalTokens: 5000, Approximate: approx,
		}
		var buf bytes.Buffer
		printTokenBudgetHuman(&buf, r)
		return buf.String()
	}

	approxOut := build(true)
	rows := topFilesSection(t, approxOut)
	i := lineIndexContaining(rows, "uniq/only.md")
	if i < 0 {
		t.Fatalf("file row missing:\n%s", approxOut)
	}
	if !strings.Contains(rows[i], "~777") {
		t.Errorf("approximate file row should show ~777, got %q", rows[i])
	}

	exactOut := build(false)
	rows = topFilesSection(t, exactOut)
	i = lineIndexContaining(rows, "uniq/only.md")
	if i < 0 {
		t.Fatalf("file row missing:\n%s", exactOut)
	}
	if !strings.Contains(rows[i], "777") || strings.Contains(rows[i], "~") {
		t.Errorf("exact file row should show 777 without '~', got %q", rows[i])
	}
}

func TestRunTokenBudget_JSON_FilesSortedByTokensDescending(t *testing.T) {
	installForBudget(t)
	resizeThreeFiles(t)

	doc, _ := budgetJSON(t)
	if len(doc.Files) < 3 {
		t.Fatalf("files array should list the installed files, got %d", len(doc.Files))
	}
	sum := 0
	for i, f := range doc.Files {
		if f.Path == "" || f.Category == "" || f.Bytes <= 0 || f.Tokens <= 0 {
			t.Errorf("files[%d] incomplete: %+v", i, f)
		}
		if i > 0 && doc.Files[i-1].Tokens < f.Tokens {
			t.Errorf("files not sorted by tokens descending at %d: %d then %d", i, doc.Files[i-1].Tokens, f.Tokens)
		}
		sum += f.Tokens
	}
	if sum != doc.TotalTokens {
		t.Errorf("files tokens sum %d != total_tokens %d", sum, doc.TotalTokens)
	}
}

func TestRankFiles_EqualTokensOrderedByPathAscending(t *testing.T) {
	paths := []string{"d.md", "b.md", "e.md", "a.md", "c.md"}
	shuffles := [][]int{{0, 1, 2, 3, 4}, {4, 3, 2, 1, 0}, {2, 0, 4, 1, 3}}
	want := []string{"top.md", "a.md", "b.md", "c.md", "d.md", "e.md"}

	for _, order := range shuffles {
		r := &tokenprofile.Report{ByCategory: map[string]tokenprofile.CategorySummary{}}
		for _, i := range order {
			r.Entries = append(r.Entries, tokenprofile.Entry{Path: paths[i], Category: "agents", Bytes: 10, Tokens: 5})
		}
		r.Entries = append(r.Entries, tokenprofile.Entry{Path: "top.md", Category: "agents", Bytes: 99, Tokens: 50})

		var buf bytes.Buffer
		if err := printTokenBudgetJSON(&buf, r); err != nil {
			t.Fatalf("printTokenBudgetJSON: %v", err)
		}
		var doc budgetDoc
		if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		var got []string
		for _, f := range doc.Files {
			got = append(got, f.Path)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("order %v: got %v, want %v", order, got, want)
		}
	}
}

func TestRunTokenBudget_JSON_ModelRecountDrivesFiles(t *testing.T) {
	installForBudget(t)
	resizeThreeFiles(t)
	const model = "gpt-4o"

	doc, _ := budgetJSON(t, "--model="+model)
	if len(doc.Files) < 3 {
		t.Fatalf("files array should list the installed files, got %d", len(doc.Files))
	}
	counter := tokenizer.ForModel(model)
	for i, f := range doc.Files {
		data, err := os.ReadFile(f.Path)
		if err != nil {
			t.Fatalf("read %s: %v", f.Path, err)
		}
		if want := counter.Count(string(data)); f.Tokens != want {
			t.Errorf("files[%d] %s tokens = %d, want recounted %d", i, f.Path, f.Tokens, want)
		}
		if i > 0 && doc.Files[i-1].Tokens < f.Tokens {
			t.Errorf("files not in recounted order at %d: %d then %d", i, doc.Files[i-1].Tokens, f.Tokens)
		}
	}
}

func TestRenderTokenBudget_PlannedDuplicatePathAppearsOnceWithSummedTokens(t *testing.T) {
	r := &tokenprofile.Report{
		Entries: []tokenprofile.Entry{
			{Path: "proj/AGENTS.md", Category: "memory", Bytes: 100, Tokens: 10},
			{Path: "proj/AGENTS.md", Category: "efficiency", Bytes: 200, Tokens: 20},
			{Path: "proj/AGENTS.md", Category: "brand", Bytes: 300, Tokens: 30},
			{Path: "proj/other.md", Category: "rules", Bytes: 50, Tokens: 5},
		},
		ByCategory: map[string]tokenprofile.CategorySummary{
			"memory": {Files: 1, Bytes: 100, Tokens: 10}, "efficiency": {Files: 1, Bytes: 200, Tokens: 20},
			"brand": {Files: 1, Bytes: 300, Tokens: 30}, "rules": {Files: 1, Bytes: 50, Tokens: 5},
		},
		TotalBytes: 650, TotalTokens: 65,
	}

	var jbuf bytes.Buffer
	if err := printTokenBudgetJSON(&jbuf, r); err != nil {
		t.Fatalf("printTokenBudgetJSON: %v", err)
	}
	var doc budgetDoc
	if err := json.Unmarshal(jbuf.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	n := 0
	for _, f := range doc.Files {
		if f.Path == "proj/AGENTS.md" {
			n++
			if f.Tokens != 60 || f.Bytes != 600 {
				t.Errorf("AGENTS.md should sum to 60 tokens / 600 bytes, got %+v", f)
			}
		}
	}
	if n != 1 {
		t.Errorf("AGENTS.md should appear once in files, got %d: %+v", n, doc.Files)
	}

	var hbuf bytes.Buffer
	printTokenBudgetHuman(&hbuf, r)
	section := topFilesSection(t, hbuf.String())
	count := 0
	for _, l := range section {
		if strings.Contains(l, "proj/AGENTS.md") {
			count++
			if !strings.Contains(l, "60") {
				t.Errorf("AGENTS.md row should show summed 60 tokens: %q", l)
			}
		}
	}
	if count != 1 {
		t.Errorf("AGENTS.md should appear once in the per-file section, got %d:\n%s", count, hbuf.String())
	}
}

func TestRunTokenBudget_Planned_JSONFilesHaveUniquePaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	var initOut bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode", "--json"}, &initOut); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, initOut.String())
	}
	doc, _ := budgetJSON(t, "--planned")
	if len(doc.Files) == 0 {
		t.Fatalf("planned files array is empty")
	}
	seen := map[string]bool{}
	sum := 0
	for _, f := range doc.Files {
		if seen[f.Path] {
			t.Errorf("path %s appears more than once in files", f.Path)
		}
		seen[f.Path] = true
		sum += f.Tokens
	}
	if sum != doc.TotalTokens {
		t.Errorf("files tokens sum %d != total_tokens %d", sum, doc.TotalTokens)
	}
	if !sort.SliceIsSorted(doc.Files, func(i, j int) bool { return doc.Files[i].Tokens > doc.Files[j].Tokens }) {
		t.Errorf("planned files not sorted by tokens descending: %+v", doc.Files)
	}
}

func TestRunTokenBudget_EmptyInstall_EmptyFilesAndNoSection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())

	var jbuf bytes.Buffer
	if err := RunTokenBudget([]string{"--json"}, &jbuf); err != nil {
		t.Fatalf("RunTokenBudget --json: %v", err)
	}
	compact := strings.Join(strings.Fields(jbuf.String()), "")
	if !strings.Contains(compact, `"files":[]`) {
		t.Errorf(`JSON should contain "files": [] for an empty install:\n%s`, jbuf.String())
	}

	var hbuf bytes.Buffer
	if err := RunTokenBudget(nil, &hbuf); err != nil {
		t.Fatalf("RunTokenBudget: %v", err)
	}
	out := hbuf.String()
	if !strings.Contains(out, "Token Budget") || !strings.Contains(out, "TOTAL") {
		t.Errorf("human output should keep header and TOTAL row:\n%s", out)
	}
	if strings.Contains(out, topFilesHeading) {
		t.Errorf("empty install must not print a per-file section:\n%s", out)
	}
	if !strings.Contains(compact, `"files":[]`) {
		t.Errorf("files must be present as an empty array")
	}
}

func TestRunTokenBudget_JSON_KeepsExistingKeys(t *testing.T) {
	installForBudget(t)

	var buf bytes.Buffer
	if err := RunTokenBudget([]string{"--json"}, &buf); err != nil {
		t.Fatalf("RunTokenBudget: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, buf.String())
	}
	for _, k := range []string{"total_bytes", "total_tokens", "missing_files", "approximate", "by_category"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("JSON is missing key %q", k)
		}
	}
	var doc budgetDoc
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("typed decode: %v", err)
	}
	if len(doc.ByCategory) < 2 {
		t.Fatalf("by_category should map several categories, got %v", doc.ByCategory)
	}
	sum := 0
	for cat, s := range doc.ByCategory {
		if s.Files <= 0 || s.Bytes <= 0 || s.Tokens <= 0 {
			t.Errorf("by_category[%s] should have figures, got %+v", cat, s)
		}
		sum += s.Tokens
	}
	if sum != doc.TotalTokens {
		t.Errorf("total_tokens %d != sum of category tokens %d", doc.TotalTokens, sum)
	}
}
