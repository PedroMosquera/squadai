package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/exitcode"
)

const conflictStart = "<<<<<<< HEAD\n"

var commandsThatReadTheRecord = map[string]func(io.Writer) error{
	"apply":            func(w io.Writer) error { return RunApply([]string{"--no-review"}, w) },
	"plan":             func(w io.Writer) error { return RunPlan(nil, w) },
	"verify":           func(w io.Writer) error { return RunVerify(nil, w) },
	"verify --ci":      func(w io.Writer) error { return RunVerify([]string{"--ci"}, w) },
	"verify --strict":  func(w io.Writer) error { return RunVerify([]string{"--strict"}, w) },
	"diff":             func(w io.Writer) error { return RunDiff(nil, w) },
	"remove":           func(w io.Writer) error { return RunRemove([]string{"--force"}, w) },
	"remove --dry-run": func(w io.Writer) error { return RunRemove([]string{"--dry-run"}, w) },
	"remove one tool":  func(w io.Writer) error { return RunRemove([]string{"--force", "--agent=codex"}, w) },
}

func TestBrokenRecord_EveryCommandNamesTheFileAndTheWayOut(t *testing.T) {
	_, project := setUpTeam(t)
	record := filepath.Join(project, ".squadai", "managed.json")
	good := readFile(t, record)
	for state, tt := range map[string]struct {
		content string
		want    []string
	}{
		"merge conflict": {"{\n" + conflictStart + good[2:], []string{"merge conflict", "both sides", "squadai apply"}},
		"cut off":        {good[:len(good)/2], []string{"not valid JSON", "git checkout HEAD -- .squadai/managed.json", "squadai apply"}},
	} {
		writeUserFile(t, record, tt.content)
		before := projectFiles(t, project)
		for name, run := range commandsThatReadTheRecord {
			t.Run(state+"/"+name, func(t *testing.T) {
				var out bytes.Buffer
				err := run(&out)
				var shown *exitcode.AppError
				if !errors.As(err, &shown) {
					t.Fatalf("error = %v, want one with advice", err)
				}
				text := shown.Msg + "\n" + shown.Hint
				for _, want := range append(tt.want, ".squadai/managed.json", "not delete") {
					if !strings.Contains(text, want) {
						t.Errorf("the error does not say %q:\n%s", want, text)
					}
				}
				if strings.Contains(text, "project.json") {
					t.Errorf("the error points at another file:\n%s", text)
				}
				sameFiles(t, projectFiles(t, project), before)
				if got := readFile(t, record); got != tt.content {
					t.Error("the record changed")
				}
			})
		}
	}
}

func TestDeletedRecord_VerifyWarnsAndRemoveSaysWhatItLeaves(t *testing.T) {
	_, project := setUpTeam(t)
	record := filepath.Join(project, ".squadai", "managed.json")
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{nil, {"--ci"}} {
		var out bytes.Buffer
		if err := RunVerify(flags, &out); err != nil {
			t.Errorf("verify %v: %v", flags, err)
		}
		if text := out.String(); !strings.Contains(text, "WARN") || !strings.Contains(text, ".squadai/managed.json is missing") {
			t.Errorf("verify %v does not mention the missing record:\n%s", flags, text)
		}
	}

	servers := filepath.Join(project, ".mcp.json")
	out := removeOutput(t, "--dry-run")
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, servers) {
			line = l
		}
	}
	if !strings.Contains(line, "kept:") || strings.Contains(line, "no SquadAI content") || !strings.Contains(line, "managed.json") {
		t.Errorf("remove says about the servers it leaves: %q", line)
	}

	var plan removeResult
	if err := json.Unmarshal([]byte(removeOutput(t, "--dry-run", "--json")), &plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan.Kept, "\n"), servers) {
		t.Errorf("kept = %v, want %s in it", plan.Kept, servers)
	}

	before := readFile(t, servers)
	removeOutput(t, "--force")
	if got := readFile(t, servers); got != before {
		t.Errorf("remove changed servers that may be the user's:\n%s", got)
	}
}

func TestVerify_WithTheRecord_DoesNotWarnAboutIt(t *testing.T) {
	setUpTeam(t)
	var out bytes.Buffer
	if err := RunVerify(nil, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "managed.json") {
		t.Errorf("verify warns about a record that is there:\n%s", out.String())
	}
}

func addServer(name string) func(map[string]any) {
	return func(cfg map[string]any) { object(cfg, "mcp")[name] = testServer(name + "@1.0.0") }
}

// twoBranches leaves a project after a merge in which each side added a
// server: everything is merged, except the record.
func twoBranches(t *testing.T) (project, base, ours, theirs string) {
	t.Helper()
	_, project = setUpTeam(t)
	record := filepath.Join(project, ".squadai", "managed.json")
	setup := filepath.Join(project, ".squadai", "project.json")
	base = readFile(t, record)
	before := readFile(t, setup)
	editProject(t, project, addServer("alpha"))
	applyProject(t)
	ours = readFile(t, record)
	writeUserFile(t, setup, before)
	applyProject(t)
	editProject(t, project, addServer("beta"))
	applyProject(t)
	theirs = readFile(t, record)
	editProject(t, project, addServer("alpha"))
	applyProject(t)
	return project, base, ours, theirs
}

func mergeRecords(t *testing.T, base, ours, theirs string, flags ...string) string {
	t.Helper()
	dir := t.TempDir()
	args := append([]string{"merge-file", "-p"}, flags...)
	for name, body := range map[string]string{"ours": ours, "base": base, "theirs": theirs} {
		writeUserFile(t, filepath.Join(dir, name), body)
	}
	cmd := exec.Command("git", append(args, "ours", "base", "theirs")...)
	cmd.Dir = dir
	out, _ := cmd.Output()
	if !strings.Contains(string(out), "<<<<<<<") {
		t.Fatalf("precondition: no conflict in\n%s", out)
	}
	return string(out)
}

func TestRecordWithAMergeConflict_ApplyKeepsBothSides(t *testing.T) {
	for name, flags := range map[string][]string{"two sides": nil, "with the base": {"--diff3"}} {
		t.Run(name, func(t *testing.T) {
			project, base, ours, theirs := twoBranches(t)
			record := filepath.Join(project, ".squadai", "managed.json")
			good := parseJSON(t, readFile(t, record))
			writeUserFile(t, record, mergeRecords(t, base, ours, theirs, flags...))
			for _, flags := range [][]string{nil, {"--ci"}} {
				var out bytes.Buffer
				if err := RunVerify(flags, &out); err == nil || !strings.Contains(out.String(), "merge conflict") || !strings.Contains(out.String(), "squadai apply") {
					t.Errorf("verify %v (%v) does not say what to do:\n%s", flags, err, out.String())
				}
			}

			applyProject(t)
			if got := parseJSON(t, readFile(t, record)); !reflect.DeepEqual(got["managed_files"], good["managed_files"]) {
				t.Errorf("record = %v\nwant %v", got["managed_files"], good["managed_files"])
			}
			passesEveryVerify(t)
			removeProject(t)
			if left := projectFiles(t, project); len(left) > 0 {
				t.Errorf("a full remove leaves %v", slices.Sorted(maps.Keys(left)))
			}
		})
	}
}

func verifyOutput(t *testing.T, flags ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunVerify(flags, &out); err != nil {
		t.Errorf("verify %v: %v\n%s", flags, err, out.String())
	}
	return out.String()
}

func TestEntriesThatAreNotOnRecord_AreNamedUntilTheyAre(t *testing.T) {
	for name, lose := range map[string]func(t *testing.T) (project, server string){
		"one side of a merge": func(t *testing.T) (string, string) {
			project, _, ours, _ := twoBranches(t)
			writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"), ours)
			applyProject(t)
			return project, "beta"
		},
		"record deleted, then an apply that writes": func(t *testing.T) (string, string) {
			_, project := setUpTeam(t)
			if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
				t.Fatal(err)
			}
			editProject(t, project, addServer("alpha"))
			applyProject(t)
			return project, "context7"
		},
	} {
		t.Run(name, func(t *testing.T) {
			project, server := lose(t)
			servers := filepath.Join(project, ".mcp.json")
			for _, flags := range [][]string{nil, {"--ci"}} {
				found := false
				for _, line := range strings.Split(verifyOutput(t, flags...), "\n") {
					found = found || strings.Contains(line, "WARN") && strings.Contains(line, ".mcp.json") && strings.Contains(line, server)
				}
				if !found {
					t.Errorf("verify %v does not name %s in .mcp.json", flags, server)
				}
			}
			var plan removeResult
			if err := json.Unmarshal([]byte(removeOutput(t, "--dry-run", "--json")), &plan); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(plan.Kept, servers) {
				t.Errorf("kept = %v, want %s in it", plan.Kept, servers)
			}
			named := false
			for _, line := range strings.Split(removeOutput(t, "--dry-run"), "\n") {
				named = named || strings.Contains(line, "kept:") && strings.Contains(line, servers) && strings.Contains(line, server)
			}
			if !named {
				t.Errorf("remove does not name %s in .mcp.json", server)
			}

			doc := parseJSON(t, readFile(t, servers))
			delete(object(doc, "mcpServers"), server)
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, servers, string(data))
			applyProject(t)
			for _, line := range strings.Split(verifyOutput(t), "\n") {
				if strings.Contains(line, "WARN") && strings.Contains(line, ".mcp.json") {
					t.Errorf("verify still says: %s", line)
				}
			}
			removeProject(t)
			if body, err := os.ReadFile(servers); err == nil && strings.Contains(string(body), server) {
				t.Errorf("remove leaves %s:\n%s", server, body)
			}
		})
	}
}
