package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/exitcode"
)

const allJSONTools = "claude-code,cursor,opencode,vscode-copilot"

// jsonFiles are the JSON files of the user's that SquadAI adds settings to.
var jsonFiles = []string{
	".mcp.json",
	".claude/settings.json",
	".cursor/mcp.json",
	".vscode/settings.json",
	"opencode.json",
}

// ownPart is something of what SquadAI adds to each.
var ownPart = map[string]string{
	".mcp.json":             "context7 server",
	".claude/settings.json": "permissions deny Read(**/secrets/**)",
	".cursor/mcp.json":      "context7 server",
	".vscode/settings.json": "chat.tools.autoApprove: false",
	"opencode.json":         "permission read **/secrets/**",
}

func runVerifyOutput(args ...string) (string, error) {
	var out bytes.Buffer
	err := RunVerify(args, &out)
	return out.String(), err
}

func runDiffOutput(args ...string) (string, error) {
	var out bytes.Buffer
	err := RunDiff(args, &out)
	return out.String(), err
}

func exitCodeOf(err error) int {
	var app *exitcode.AppError
	switch {
	case err == nil:
		return exitcode.OK
	case errors.As(err, &app):
		return app.Code
	}
	return exitcode.Unexpected
}

func linesWith(text string, words ...string) []string {
	var found []string
	for _, line := range strings.Split(text, "\n") {
		all := true
		for _, w := range words {
			all = all && strings.Contains(line, w)
		}
		if all {
			found = append(found, line)
		}
	}
	return found
}

func jsonObject(t *testing.T, path string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(readFile(t, path), "\uFEFF")), &doc); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return doc
}

func TestUserJSON_OneFileSquadAICannotWriteStopsNothingElse(t *testing.T) {
	for name, tc := range map[string]struct {
		content, line, reason string
		broken                bool
	}{
		"comment":        {"{\n  // why it is so\n  \"mine\": 17\n}\n", "line 2", "comment", false},
		"block comment":  {"/* mine */ {\"mine\": 17}", "line 1", "comment", false},
		"trailing comma": {"{\n  \"mine\": [1, 2],\n}\n", "line 2", "comma", false},
		"key twice":      {"{\n  \"mine\": 17,\n  \"deep\": [{\"a\": 1, \"\\u0061\": 2}]\n}\n", "line 3", `"a" twice`, false},
		"broken":         {"{\n  \"mine\": 17\n  \"other\": 1\n}\n", "line 3", "not valid JSON", true},
		"cut off":        {"{\n  \"mine\": 17,\n", "line 2", "not valid JSON", true},
		"a list":         {"[\"mine\"]\n", "line 1", "no JSON object", true},
	} {
		for _, path := range jsonFiles {
			t.Run(name+"/"+path, func(t *testing.T) {
				userProject(t, allJSONTools, map[string]string{path: tc.content})
				says := []string{path, tc.line, tc.reason, "not as set up: "}
				if tc.broken {
					says = says[:3]
				} else {
					says = append(says, ownPart[path])
				}

				out := runApplyOutput(t)
				if again := runApplyOutput(t); len(linesWith(again, "Note: ", path)) != 1 {
					t.Errorf("the second apply does not name the file once:\n%s", again)
				}

				if got := readFile(t, path); got != tc.content {
					t.Errorf("%s changed:\n%s", path, got)
				}
				if notes := linesWith(out, append(says, "Note: ")...); len(notes) != 1 {
					t.Errorf("apply gives %d notes on the file, want one:\n%s", len(notes), out)
				}
				for _, other := range jsonFiles {
					if other != path && len(jsonObject(t, other)) == 0 {
						t.Errorf("apply wrote nothing to %s", other)
					}
				}

				report, err := runVerifyOutput()
				if (err != nil) != tc.broken {
					t.Errorf("verify: err = %v\n%s", err, report)
				}
				if len(linesWith(report, says...)) != 1 {
					t.Errorf("verify does not name the file, line and reason once:\n%s", report)
				}
				report, err = runVerifyOutput("--ci")
				if exitCodeOf(err) != exitcode.Drift {
					t.Errorf("verify --ci: err = %v, want exit code %d\n%s", err, exitcode.Drift, report)
				}
				if len(linesWith(report, says...)) != 1 {
					t.Errorf("verify --ci does not name the file, line and reason once:\n%s", report)
				}
				diff, err := runDiffOutput("--exit-code")
				if err != nil {
					t.Errorf("diff --exit-code: %v\n%s", err, diff)
				}
				if len(linesWith(diff, path, tc.line, tc.reason)) != 1 {
					t.Errorf("diff does not name the file once:\n%s", diff)
				}

				if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
					t.Errorf("RunRemove: %v", err)
				}
				if got := readFile(t, path); got != tc.content {
					t.Errorf("remove changed %s:\n%s", path, got)
				}
				for _, other := range jsonFiles {
					if _, err := os.Stat(other); other != path && !os.IsNotExist(err) {
						t.Errorf("remove left %s behind:\n%s", other, readFile(t, other))
					}
				}
			})
		}
	}
}

func TestUserJSON_CommentAddedAfterApply(t *testing.T) {
	for _, path := range jsonFiles {
		t.Run(path, func(t *testing.T) {
			userProject(t, allJSONTools, nil)
			runApplyOutput(t)
			commented := "// mine\n" + readFile(t, path)
			writeUserFile(t, path, commented)

			for _, args := range [][]string{nil, {"--ci"}} {
				report, err := runVerifyOutput(args...)
				if err != nil {
					t.Errorf("verify %v: %v\n%s", args, err, report)
				}
				if found := linesWith(report, "[WARN]", path, "line 1", "comment"); len(found) != 1 || strings.Contains(found[0], "missing") {
					t.Errorf("verify %v says %q", args, found)
				}
			}
			runApplyOutput(t)

			var out bytes.Buffer
			if err := RunRemove([]string{"--force"}, &out); err != nil {
				t.Fatalf("RunRemove: %v", err)
			}
			if got := readFile(t, path); got != commented {
				t.Errorf("%s changed:\n%s", path, got)
			}
			if len(linesWith(out.String(), path, "line 1", "comment")) != 1 {
				t.Errorf("remove does not say why %s stays:\n%s", path, out.String())
			}
		})
	}
}

func TestUserJSON_EscapedReferenceStaysOnlyWhereOpenCodeReadsIt(t *testing.T) {
	for _, path := range jsonFiles {
		t.Run(path, func(t *testing.T) {
			userProject(t, allJSONTools, nil)
			runApplyOutput(t)
			mine := strings.Replace(readFile(t, path), "{", "{\n  \"mine\": \"\\u007benv:A}\",", 1)
			writeUserFile(t, path, mine)
			report, err := runVerifyOutput()
			if err != nil {
				t.Errorf("verify: %v\n%s", err, report)
			}
			runApplyOutput(t)
			var out bytes.Buffer
			if err := RunRemove([]string{"--force"}, &out); err != nil {
				t.Fatalf("RunRemove: %v", err)
			}

			opencode := path == "opencode.json"
			if stays := readFile(t, path) == mine; stays != opencode {
				t.Errorf("remove leaves the file: %v, want %v\n%s", stays, opencode, readFile(t, path))
			}
			for command, output := range map[string]string{"verify": report, "remove": out.String()} {
				if says := len(linesWith(output, path, "line 2", "{env:...}")) == 1; says != opencode {
					t.Errorf("%s names the reference: %v, want %v\n%s", command, says, opencode, output)
				}
			}
		})
	}
}

func TestUserJSON_BlankFilesAndByteOrderMarks(t *testing.T) {
	const bom = "\uFEFF"
	for name, before := range map[string]string{
		"empty": "", "whitespace": " \n\t\r\n", "mark only": bom, "mark and settings": bom + "{\n  \"mine\": 17\n}\n",
	} {
		for _, path := range jsonFiles {
			t.Run(name+"/"+path, func(t *testing.T) {
				userProject(t, allJSONTools, map[string]string{path: before})
				runApplyOutput(t)

				first := readFile(t, path)
				if strings.HasPrefix(first, bom) != strings.HasPrefix(before, bom) {
					t.Errorf("byte order mark: before %q, after %q", before, first)
				}
				doc := jsonObject(t, path)
				if len(doc) < 2 && doc["mine"] != nil || len(doc) == 0 {
					t.Errorf("SquadAI's settings are missing:\n%s", first)
				}
				runApplyOutput(t)
				if again := readFile(t, path); again != first {
					t.Errorf("the second apply changed the file:\n%s", again)
				}
				for _, args := range [][]string{nil, {"--ci"}} {
					if report, err := runVerifyOutput(args...); err != nil || len(linesWith(report, "[WARN]", path)) > 0 {
						t.Errorf("verify %v: %v\n%s", args, err, report)
					}
				}

				if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				after := map[string]any{}
				if data := strings.TrimPrefix(readFile(t, path), bom); strings.TrimSpace(data) != "" {
					after = jsonObject(t, path)
				}
				want := map[string]any{}
				if strings.Contains(before, "mine") {
					want["mine"] = 17.0
				}
				if !reflect.DeepEqual(after, want) {
					t.Errorf("after remove: %v, want %v", after, want)
				}
				if _, err := os.Stat(path); err != nil {
					t.Errorf("remove deleted a file the user made: %v", err)
				}
			})
		}
	}
}

func TestUserJSON_VerifyCIAnnotatesTheFile(t *testing.T) {
	const path = ".vscode/settings.json"
	userProject(t, "vscode-copilot", map[string]string{path: "{\n// mine\n}\n"})
	runApplyOutput(t)
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_WORKSPACE", "")
	report, err := runVerifyOutput("--ci")
	if exitCodeOf(err) != exitcode.Drift || len(linesWith(report, "::error file="+path)) != 1 {
		t.Errorf("verify --ci: %v, want exit code %d and an annotation for the file:\n%s", err, exitcode.Drift, report)
	}
	writeUserFile(t, path, `{"mine": 1}`)
	runApplyOutput(t)
	writeUserFile(t, path, "// mine\n"+readFile(t, path))
	if report, err = runVerifyOutput("--ci"); err != nil {
		t.Errorf("verify --ci: %v\n%s", err, report)
	}
	if len(linesWith(report, "::warning file="+path)) != 1 {
		t.Errorf("no annotation for the file:\n%s", report)
	}
}

const ownServer = `{"mcpServers":{"context7":{"command":"my-own","env":{"KEY":"mine"}}}}`

func TestUserServer_StaysAndEveryCommandAgrees(t *testing.T) {
	userProject(t, "claude-code", map[string]string{".mcp.json": ownServer}, "--mcp=context7,squadai")
	servers := func() map[string]any {
		t.Helper()
		return jsonObject(t, ".mcp.json")["mcpServers"].(map[string]any)
	}
	mine := servers()["context7"]

	if out := runApplyOutput(t); len(linesWith(out, "Note: ", ".mcp.json", "context7 server (args, command, env.KEY)")) != 1 {
		t.Errorf("apply does not say that the user's server stays:\n%s", out)
	}
	agree := func(when string) {
		t.Helper()
		if got := servers(); !reflect.DeepEqual(got["context7"], mine) || got["squadai"] == nil {
			t.Errorf("%s: servers = %v", when, got)
		}
		before := readFile(t, ".mcp.json")
		if out := runApplyOutput(t); len(linesWith(out, "without context7 (you have your own)")) != 1 {
			t.Errorf("%s: apply does not say what it leaves out:\n%s", when, out)
		}
		if after := readFile(t, ".mcp.json"); after != before {
			t.Errorf("%s: apply changed the file:\n%s", when, after)
		}
		if report, err := runVerifyOutput(); err != nil || len(linesWith(report, "[WARN]", "context7 server (args, command, env.KEY)")) != 1 {
			t.Errorf("%s: verify: %v\n%s", when, err, report)
		}
		report, err := runVerifyOutput("--ci")
		if exitCodeOf(err) != exitcode.Drift || len(linesWith(report, "[FAIL]", ".mcp.json", "context7 server (args, command, env.KEY)")) != 1 {
			t.Errorf("%s: verify --ci: %v\n%s", when, err, report)
		}
		if diff, err := runDiffOutput("--exit-code"); err != nil {
			t.Errorf("%s: diff: %v\n%s", when, err, diff)
		}
	}
	agree("after apply")
	if err := os.Remove(filepath.Join(".squadai", "managed.json")); err != nil {
		t.Fatal(err)
	}
	agree("without a record")

	if out := runApplyOutput(t, "--overwrite-unmanaged", "--dry-run"); len(linesWith(out, "update", "MCP server configuration")) != 1 {
		t.Errorf("the dry run does not show the overwrite:\n%s", out)
	}
	if !reflect.DeepEqual(servers()["context7"], mine) {
		t.Error("the dry run changed the file")
	}
	runApplyOutput(t, "--overwrite-unmanaged")
	if got := servers()["context7"]; strings.Contains(fmt.Sprint(got), "my-own") {
		t.Errorf("--overwrite-unmanaged kept %v", got)
	}
}

func TestUserServer_RemoveGivesTheFileBack(t *testing.T) {
	userProject(t, "claude-code", map[string]string{".mcp.json": ownServer}, "--mcp=context7,squadai")
	want := jsonObject(t, ".mcp.json")
	runApplyOutput(t)
	runApplyOutput(t)
	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := jsonObject(t, ".mcp.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("after remove: %v, want %v", got, want)
	}
}

func TestUserServer_FieldsAddedToSquadAIsServerStay(t *testing.T) {
	userProject(t, "claude-code", nil, "--mcp=context7,squadai")
	runApplyOutput(t)
	doc := jsonObject(t, ".mcp.json")
	context7 := doc["mcpServers"].(map[string]any)["context7"].(map[string]any)
	context7["env"] = map[string]any{"API_KEY": "mine"}
	context7["headers"] = map[string]any{"Authorization": "mine"}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, ".mcp.json", string(data))

	if report, err := runVerifyOutput(); err != nil || len(linesWith(report, "[WARN]", "context7", "env.API_KEY, headers.Authorization")) != 1 {
		t.Errorf("verify: %v\n%s", err, report)
	}
	changeProjectSetup(t, func(setup map[string]any) {
		setup["mcp"].(map[string]any)["squadai"].(map[string]any)["environment"] = map[string]any{"MODE": "team"}
	})
	runApplyOutput(t)
	servers := jsonObject(t, ".mcp.json")["mcpServers"].(map[string]any)
	if !reflect.DeepEqual(servers["context7"], any(context7)) {
		t.Errorf("context7 = %v, want %v", servers["context7"], context7)
	}
	if env := servers["squadai"].(map[string]any)["env"]; !reflect.DeepEqual(env, map[string]any{"MODE": "team"}) {
		t.Errorf("SquadAI's own server was not updated: env = %v", env)
	}
}

func TestUserSetting_AutoApproveIsTheUsersChoice(t *testing.T) {
	const path, key = ".vscode/settings.json", "chat.tools.autoApprove"
	for name, before := range map[string]string{
		"on":  `{"chat.tools.autoApprove": true, "files.readonlyInclude": {"mine/**": true}}`,
		"off": `{"chat.tools.autoApprove": false}`,
		"map": `{"chat.tools.autoApprove": {"mine": true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			userProject(t, "vscode-copilot", map[string]string{path: before})
			want := jsonObject(t, path)
			out := runApplyOutput(t)
			runApplyOutput(t)

			got := jsonObject(t, path)
			if !reflect.DeepEqual(got[key], want[key]) {
				t.Errorf("%s = %v, want the user's %v", key, got[key], want[key])
			}
			if protected, _ := got["files.readonlyInclude"].(map[string]any); protected["**/secrets/**"] != true {
				t.Errorf("SquadAI's other protection is missing: %v", got)
			}
			report, err := runVerifyOutput()
			if err != nil {
				t.Errorf("verify: %v\n%s", err, report)
			}
			differs := name != "off"
			if said := len(linesWith(out, key, "you set it yourself")) == 1; said != differs {
				t.Errorf("apply names the user's choice: %v, want %v\n%s", said, differs, out)
			}
			if said := len(linesWith(report, "[WARN]", path, key)) == 1; said != differs {
				t.Errorf("verify names the user's choice: %v, want %v\n%s", said, differs, report)
			}
			report, err = runVerifyOutput("--ci")
			if err != nil {
				t.Errorf("verify --ci: %v", err)
			}
			if said := len(linesWith(report, "[WARN]", path, key)) == 1; said != differs {
				t.Errorf("verify --ci names the user's choice: %v, want %v\n%s", said, differs, report)
			}

			if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if after := jsonObject(t, path); !reflect.DeepEqual(after, want) {
				t.Errorf("after remove: %v, want %v", after, want)
			}
		})
	}
}

func TestUserSetting_AutoApproveIsOffUnlessTheUserSetsIt(t *testing.T) {
	const path, key = ".vscode/settings.json", "chat.tools.autoApprove"
	userProject(t, "vscode-copilot", map[string]string{path: `{"mine": 1}`})
	runApplyOutput(t)
	doc := jsonObject(t, path)
	if doc[key] != false {
		t.Fatalf("%s = %v, want false", key, doc[key])
	}

	doc[key] = true
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))
	runApplyOutput(t)
	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if after := jsonObject(t, path); !reflect.DeepEqual(after, map[string]any{"mine": 1.0, key: true}) {
		t.Errorf("after remove: %v, want what the user has, without SquadAI's", after)
	}
}

func TestUserSettings_RulesAreCheckedAndNotOnlyTheMark(t *testing.T) {
	const path, rule = ".claude/settings.json", "Read(**/secrets/**)"
	for name, comment := range map[string]string{"plain": "", "commented": "// mine\n"} {
		t.Run(name, func(t *testing.T) {
			userProject(t, "claude-code", map[string]string{path: comment + `{"_squadai_permissions": "managed", "permissions": {"allow": ["Bash(ls)"]}}`})
			report, _ := runVerifyOutput()
			if len(linesWith(report, "[PASS]", "permissions-overlay-present")) != 0 || len(linesWith(report, path, rule)) != 1 {
				t.Errorf("verify does not say that the rules are missing:\n%s", report)
			}
			if report, err := runVerifyOutput("--ci"); exitCodeOf(err) != exitcode.Drift || len(linesWith(report, "[FAIL]", path)) == 0 {
				t.Errorf("verify --ci: %v, want exit code %d\n%s", err, exitcode.Drift, report)
			}
			runApplyOutput(t)
			if added := strings.Contains(readFile(t, path), rule); added != (comment == "") {
				t.Errorf("apply added the rules: %v\n%s", added, readFile(t, path))
			}
			_, err := runVerifyOutput("--ci")
			if want := map[bool]int{true: exitcode.OK, false: exitcode.Drift}[comment == ""]; exitCodeOf(err) != want {
				t.Errorf("verify --ci after apply: %v, want exit code %d", err, want)
			}
		})
	}
}

func TestUnwritableFile_NamesWhatTheSetupDropped(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=claude-code", "--mcp=context7,github")
	editProjectConfig(t, project, func(cfg map[string]any) {
		cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
		cfg["adapters"].(map[string]any)["claude-code"].(map[string]any)["settings"] = map[string]any{"sandbox": map[string]any{"enabled": true}}
	})
	applyProject(t)
	for _, name := range []string{".mcp.json", ".claude/settings.json"} {
		path := filepath.Join(project, filepath.FromSlash(name))
		writeUserFile(t, path, "// mine\n"+readFile(t, path))
	}
	editProjectConfig(t, project, func(cfg map[string]any) {
		delete(cfg["mcp"].(map[string]any), "github")
		delete(cfg["adapters"].(map[string]any)["claude-code"].(map[string]any), "settings")
	})
	applyProject(t)

	var out bytes.Buffer
	if err := RunVerify([]string{"--ci"}, &out); err == nil {
		t.Error("CI passes although a server and a setting that the setup dropped still work")
	}
	report := out.String()
	for file, part := range map[string]string{".mcp.json": "github server (no longer in the setup)", ".claude/settings.json": "sandbox"} {
		if len(linesWith(report, "[FAIL]", file, part)) != 1 {
			t.Errorf("want %s named for %s in\n%s", part, file, report)
		}
	}
}

func TestUnwritableFile_NamesTheUsersFieldOnASquadAIServerAsWithoutAComment(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=claude-code", "--mcp=context7")
	path := filepath.Join(project, ".mcp.json")
	doc := jsonObject(t, path)
	object(object(doc, "mcpServers"), "context7")["env"] = map[string]any{"MY": "1"}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))
	for _, comment := range []string{"", "// mine\n"} {
		writeUserFile(t, path, comment+string(data))
		report, err := runVerifyOutput("--ci")
		if exitCodeOf(err) != exitcode.Drift || len(linesWith(report, "[FAIL]", ".mcp.json", "context7 server (env.MY)")) != 1 || strings.Contains(report, "missing") {
			t.Errorf("with %q before it CI says %v\n%s", comment, err, report)
		}
	}
}
