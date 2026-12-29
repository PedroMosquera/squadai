package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// codexProject sets up a project with Codex on and context7 and squadai as MCP
// servers, in a home where config is Codex's own configuration. It returns the
// path of that file.
func codexProject(t *testing.T, config string) string {
	t.Helper()
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	path := filepath.Join(home, ".codex", "config.toml")
	writeUserFile(t, path, config)

	var out bytes.Buffer
	if err := RunInit([]string{"--agents=codex", "--mcp=context7,squadai", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	setup := readProjectSetup(t)
	if servers := setup["mcp"].(map[string]any); servers["context7"] == nil || servers["squadai"] == nil {
		t.Fatalf("precondition: servers in the setup are %v", servers)
	}
	return path
}

func readProjectSetup(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(".squadai", "project.json"))
	if err != nil {
		t.Fatal(err)
	}
	var setup map[string]any
	if err := json.Unmarshal(data, &setup); err != nil {
		t.Fatal(err)
	}
	return setup
}

func changeProjectSetup(t *testing.T, change func(setup map[string]any)) {
	t.Helper()
	setup := readProjectSetup(t)
	change(setup)
	data, err := json.Marshal(setup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".squadai", "project.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func codexServers(t *testing.T, path string) map[string]map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Servers map[string]map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(data, &config); err != nil {
		t.Fatalf("Codex cannot read its configuration: %v\n%s", err, data)
	}
	for name, server := range config.Servers {
		if server["command"] == nil && server["url"] == nil {
			t.Fatalf("Codex does not start: %s has neither a command nor a URL\n%s", name, data)
		}
	}
	return config.Servers
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, text...), 0o600); err != nil {
		t.Fatal(err)
	}
}

const ownContext7 = "model = \"x\"\n\n[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n"

func TestCodexConfig_ApplyKeepsTheUsersServerOfTheSameName(t *testing.T) {
	path := codexProject(t, ownContext7)

	out := runApplyOutput(t)

	servers := codexServers(t, path)
	if servers["context7"]["url"] != "https://mcp.context7.com/mcp" || servers["squadai"] == nil {
		t.Errorf("servers = %v", servers)
	}
	if !strings.Contains(out, "own context7 server") {
		t.Errorf("apply does not say that it left context7 to the user:\n%s", out)
	}
	if again := runApplyOutput(t); strings.Contains(again, "own context7 server") {
		t.Errorf("nothing changed, yet apply repeats itself:\n%s", again)
	}
	var report bytes.Buffer
	if err := RunVerify(nil, &report); err != nil {
		t.Errorf("RunVerify: %v\n%s", err, report.String())
	}

	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != ownContext7 {
		t.Errorf("after remove: %q", data)
	}
}

func TestCodexConfig_RemoveKeepsAFileThatHasNothingOfSquadAIs(t *testing.T) {
	const own = ownContext7 + "\n[mcp_servers.squadai]\ncommand = \"my-squadai\"\n"
	path := codexProject(t, own)
	runApplyOutput(t)

	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if data, err := os.ReadFile(path); err != nil || string(data) != own {
		t.Errorf("after remove: err = %v, content = %q", err, data)
	}
}

func TestCodexConfig_VerifyFindsAndApplyRepairsADuplicateServer(t *testing.T) {
	broken := ownContext7 + "\n# squadai:mcp:start\n[mcp_servers.context7]\ncommand = \"npx\"\n\n[mcp_servers.squadai]\ncommand = \"squadai\"\n# squadai:mcp:end\n"
	path := codexProject(t, broken)

	var report bytes.Buffer
	if err := RunVerify(nil, &report); err == nil || !strings.Contains(report.String(), "config.toml") {
		t.Errorf("verify err = %v, want a failure about config.toml:\n%s", err, report.String())
	}
	runApplyOutput(t)
	if servers := codexServers(t, path); servers["context7"]["url"] == nil || servers["context7"]["command"] != nil {
		t.Errorf("context7 = %v", servers["context7"])
	}
}

func TestCodexConfig_ServerAddedWithCodexSurvivesApplyAndRemove(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const mine = "\n[mcp_servers.mine]\ncommand = \"my-server\"\n"
	const closing = "# squadai:mcp:end"
	if strings.Count(string(data), closing) != 1 {
		t.Fatalf("precondition: no block in\n%s", data)
	}
	writeUserFile(t, path, strings.Replace(string(data), closing, mine+closing, 1))

	runApplyOutput(t)
	if servers := codexServers(t, path); servers["mine"] == nil || servers["context7"] == nil {
		t.Errorf("after apply: %v", servers)
	}
	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if servers := codexServers(t, path); servers["mine"] == nil || len(servers) != 1 {
		t.Errorf("after remove: %v", servers)
	}
}

func TestCodexConfig_ToolApprovalDoesNotOutliveItsServer(t *testing.T) {
	const approval = "\n[mcp_servers.context7.tools.query-docs]\napproval_mode = \"approve\"\n"
	for name, drop := range map[string]func(t *testing.T){
		"remove": func(t *testing.T) {
			if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
		},
		"server dropped from the setup": func(t *testing.T) {
			changeProjectSetup(t, func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "context7") })
			runApplyOutput(t)
		},
		"Codex switched off": func(t *testing.T) {
			changeProjectSetup(t, func(setup map[string]any) {
				setup["adapters"].(map[string]any)["codex"] = map[string]any{"enabled": false}
			})
			runApplyOutput(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexProject(t, "model = \"x\"\n")
			runApplyOutput(t)
			appendTo(t, path, approval)
			runApplyOutput(t)
			if codexServers(t, path)["context7"]["tools"] == nil {
				t.Fatal("apply dropped the approval of a server in use")
			}
			drop(t)
			if servers := codexServers(t, path); servers["context7"] != nil {
				t.Errorf("servers = %v", servers)
			}
		})
	}
}

func TestCodexConfig_ApplyLeavesAFileItCannotRead(t *testing.T) {
	const broken = "model = \"x\"\n\n[tui\ntheme = \"dark\"\n"
	path := codexProject(t, broken)

	out := runApplyOutput(t)

	if data, _ := os.ReadFile(path); string(data) != broken {
		t.Errorf("the file changed:\n%s", data)
	}
	if !strings.Contains(out, "line 3") || !strings.Contains(out, "config.toml") {
		t.Errorf("apply does not say what is wrong:\n%s", out)
	}
	if _, err := os.Stat("AGENTS.md"); err != nil {
		t.Errorf("apply did not write the rest: %v", err)
	}
	if err := RunVerify(nil, &bytes.Buffer{}); err == nil {
		t.Error("verify passes although Codex cannot read its configuration")
	}
}

// inOtherProject runs do in a second project of the same user, set up with the
// given servers.
func inOtherProject(t *testing.T, servers string, do func()) {
	t.Helper()
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := RunInit([]string{"--agents=codex", "--mcp=" + servers, "--json"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	do()
	t.Chdir(here)
}

func serverNames(t *testing.T, path string) string {
	t.Helper()
	return strings.Join(slices.Sorted(maps.Keys(codexServers(t, path))), ",")
}

func TestCodexConfig_ProjectsKeepEachOthersServers(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	want := func(names string) {
		t.Helper()
		if got := serverNames(t, path); got != names {
			t.Fatalf("servers = %s, want %s", got, names)
		}
	}

	inOtherProject(t, "context7,memory", func() {
		runApplyOutput(t)
		want("context7,memory,squadai")
		if err := RunVerify(nil, &bytes.Buffer{}); err != nil {
			t.Errorf("verify in the second project: %v", err)
		}
		if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		want("context7,squadai")
	})
	if err := RunVerify(nil, &bytes.Buffer{}); err != nil {
		t.Errorf("verify in the first project: %v", err)
	}

	inOtherProject(t, "context7", func() {
		runApplyOutput(t)
		changeProjectSetup(t, func(setup map[string]any) {
			setup["adapters"].(map[string]any)["codex"] = map[string]any{"enabled": false}
		})
		runApplyOutput(t)
		want("context7,squadai")
	})

	inOtherProject(t, "context7", func() {
		runApplyOutput(t)
	})
	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	want("context7")
}

func TestCodexConfig_AProjectThatGivesUpAServerNoLongerHoldsIt(t *testing.T) {
	noServers := func(t *testing.T) {
		if err := RunInit([]string{"--force", "--agents=codex", "--mcp=none", "--json"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		runApplyOutput(t)
	}
	for name, giveUp := range map[string]func(t *testing.T){
		"servers off": noServers,
		"removed and set up again": func(t *testing.T) {
			if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if err := RunInit([]string{"--agents=claude-code", "--mcp=none", "--json"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexProject(t, "model = \"x\"\n")
			runApplyOutput(t)
			inOtherProject(t, "context7", func() {
				runApplyOutput(t)
				giveUp(t)
			})
			if got := serverNames(t, path); got != "context7,squadai" {
				t.Fatalf("the first project lost servers: %s", got)
			}

			noServers(t)

			if got := serverNames(t, path); got != "" {
				t.Errorf("servers = %s, but no project needs one", got)
			}
		})
	}
}

func TestCodexConfig_ServersOfADeletedProjectGo(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	inOtherProject(t, "memory", func() {
		runApplyOutput(t)
		if err := os.RemoveAll(".squadai"); err != nil {
			t.Fatal(err)
		}
	})
	if got := serverNames(t, path); got != "context7,memory,squadai" {
		t.Fatalf("precondition: servers = %s", got)
	}
	if err := RunVerify(nil, &bytes.Buffer{}); err != nil {
		t.Errorf("verify fails over what another project left: %v", err)
	}
	runApplyOutput(t)
	if got := serverNames(t, path); got != "context7,squadai" {
		t.Errorf("servers = %s", got)
	}
}

func TestCodexConfig_SwitchingEveryServerOffTakesThemOut(t *testing.T) {
	for name, switchOff := range map[string]func(t *testing.T){
		"init --mcp=none": func(t *testing.T) {
			if err := RunInit([]string{"--force", "--agents=codex", "--mcp=none", "--json"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
		},
		"every server off": func(t *testing.T) {
			changeProjectSetup(t, func(setup map[string]any) {
				for _, server := range setup["mcp"].(map[string]any) {
					server.(map[string]any)["enabled"] = false
				}
			})
		},
		"the MCP part off": func(t *testing.T) {
			changeProjectSetup(t, func(setup map[string]any) {
				setup["components"].(map[string]any)["mcp"] = map[string]any{"enabled": false}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexProject(t, ownContext7)
			runApplyOutput(t)
			if got := serverNames(t, path); got != "context7,squadai" {
				t.Fatalf("precondition: servers = %s", got)
			}
			switchOff(t)

			runApplyOutput(t)

			if data, _ := os.ReadFile(path); string(data) != ownContext7 {
				t.Errorf("after apply: %q", data)
			}
			if again := runApplyOutput(t); strings.Contains(again, "config.toml") {
				t.Errorf("apply does not settle:\n%s", again)
			}
		})
	}
}

func TestCodexConfig_RemoveTakesOutTheBlockOfAnOlderVersion(t *testing.T) {
	block := "\n# squadai:mcp:start\n[mcp_servers.context7]\ncommand = \"npx\"\n# squadai:mcp:end\n"
	path := codexProject(t, ownContext7+block)
	if err := RunInit([]string{"--force", "--agents=codex", "--mcp=none", "--json"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if servers := codexServers(t, path); servers["context7"]["url"] == nil || len(servers) != 1 {
		t.Errorf("after remove: %v", servers)
	}
}

func TestCodexConfig_RemoveSaysThatItLeavesAFileItCannotRead(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	appendTo(t, path, "\n[tui\n")
	before := readFile(t, path)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatal(err)
	}

	if readFile(t, path) != before {
		t.Error("the file changed")
	}
	if !strings.Contains(out.String(), "kept:    "+path) {
		t.Errorf("remove does not say that SquadAI's servers are still there:\n%s", out.String())
	}
}

// changeServers changes the servers in the setup of the current project.
func changeServers(t *testing.T, servers map[string]any) {
	t.Helper()
	changeProjectSetup(t, func(setup map[string]any) {
		maps.Copy(setup["mcp"].(map[string]any), servers)
	})
}

func TestCodexConfig_AServerThatStopsCodexIsLeftOutOrMadeToFit(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	changeServers(t, map[string]any{
		"empty":  map[string]any{"enabled": true, "type": "stdio"},
		"remote": map[string]any{"enabled": true, "type": "remote", "url": "https://a.b", "environment": map[string]any{"KEY": "v"}},
	})

	out := runApplyOutput(t)

	servers := codexServers(t, path)
	if servers["empty"] != nil || !maps.Equal(servers["remote"], map[string]any{"url": "https://a.b"}) || servers["context7"] == nil {
		t.Errorf("servers = %v", servers)
	}
	for _, says := range []string{`server "empty" has no command`, "the remote server"} {
		if !strings.Contains(out, says) {
			t.Errorf("the output does not say %q:\n%s", says, out)
		}
	}
	changeProjectSetup(t, func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "empty") })
	if err := RunVerify(nil, &bytes.Buffer{}); err != nil {
		t.Errorf("verify: %v", err)
	}
}

func TestCodexConfig_TheHomeFolderAsAProject(t *testing.T) {
	const user = "model = \"x\"\n"
	path := codexProject(t, user)
	t.Chdir(os.Getenv("HOME"))
	if err := RunInit([]string{"--agents=codex", "--mcp=context7", "--json"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	runApplyOutput(t)
	if again := runApplyOutput(t); strings.Contains(again, "config.toml") {
		t.Errorf("apply does not settle:\n%s", again)
	}
	if got := serverNames(t, path); got != "context7" {
		t.Errorf("servers = %s", got)
	}
	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != user {
		t.Errorf("after remove: %q", got)
	}
}

func TestCodexConfig_RestoreBringsBackTheFileAndItsRecord(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	before := readFile(t, path)
	record := filepath.Join(os.Getenv("HOME"), ".squadai", "codex-servers.json")
	known := readFile(t, record)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, change := range map[string]func(*bytes.Buffer) error{
		"apply": func(out *bytes.Buffer) error {
			changeServers(t, map[string]any{"context7": map[string]any{"enabled": false}})
			return RunApply([]string{"--json"}, out)
		},
		"remove": func(out *bytes.Buffer) error { return RunRemove([]string{"--force", "--json"}, out) },
		"remove one tool": func(out *bytes.Buffer) error {
			return RunRemove([]string{"--force", "--json", "--agent=codex"}, out)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := change(&out); err != nil {
				t.Fatal(err)
			}
			if readFile(t, path) == before || readFile(t, record) == known {
				t.Fatal("precondition: nothing changed")
			}
			var report struct {
				ID string `json:"backup_id"`
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.ID == "" {
				t.Fatalf("no backup in the report (%v):\n%s", err, out.String())
			}
			if err := RunRestore([]string{report.ID}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			copies, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".squadai", "backups", report.ID, "files", "*"))
			if err != nil || len(copies) == 0 {
				t.Fatalf("precondition: the backup has files, got %v, %v", copies, err)
			}
			for _, file := range append(copies, path, record) {
				if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
					t.Errorf("%s may hold a secret: mode %v, %v", file, info.Mode().Perm(), err)
				}
			}
			if readFile(t, path) != before || readFile(t, record) != known {
				t.Errorf("the file:\n%s\nthe record:\n%s", readFile(t, path), readFile(t, record))
			}
		})
	}
}

func TestCodexConfig_SwitchingCodexOffWithABrokenFileSaysWhatIsWrong(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	appendTo(t, path, "\n[tui\n")
	before := readFile(t, path)
	changeProjectSetup(t, func(setup map[string]any) {
		setup["adapters"].(map[string]any)["codex"] = map[string]any{"enabled": false}
	})

	out := runApplyOutput(t)

	line := strings.Count(before, "\n")
	if readFile(t, path) != before || !strings.Contains(out, fmt.Sprintf("line %d", line)) || !strings.Contains(out, "config.toml") {
		t.Errorf("the output does not name line %d:\n%s", line, out)
	}
}

func TestCodexConfig_SaysWhichProjectDecidesOverASharedServer(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	changeServers(t, map[string]any{"api": map[string]any{"enabled": true, "command": []string{"first"}}})
	runApplyOutput(t)
	first, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	inOtherProject(t, "context7", func() {
		changeServers(t, map[string]any{"api": map[string]any{"enabled": true, "command": []string{"second"}}})
		for run, args := range map[string][]string{"dry run": {"--dry-run"}, "first": nil, "second": nil} {
			if out := runApplyOutput(t, args...); !strings.Contains(out, "one api server") || !strings.Contains(out, first) || !strings.Contains(out, "To change it") {
				t.Errorf("%s: the output does not name %s or the way out:\n%s", run, first, out)
			}
		}
		if err := RunVerify(nil, &bytes.Buffer{}); err != nil {
			t.Errorf("verify: %v", err)
		}
	})

	if got := codexServers(t, path)["api"]["command"]; got != "first" {
		t.Errorf("api = %v", got)
	}
}

func TestCodexConfig_SaysWhoseServerTheCatalogsReplaces(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	command := codexServers(t, path)["context7"]
	args := append([]any{command["command"]}, command["args"].([]any)...)
	changeServers(t, map[string]any{"context7": map[string]any{"enabled": true, "command": args, "environment": map[string]string{"KEY": "k"}}})
	runApplyOutput(t)
	first, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if codexServers(t, path)["context7"]["env"] == nil {
		t.Fatal("precondition: the first project has not got its key")
	}

	inOtherProject(t, "context7", func() {
		for _, args := range [][]string{{"--dry-run"}, nil} {
			if out := runApplyOutput(t, args...); !strings.Contains(out, "replaces the one that") || !strings.Contains(out, first) {
				t.Errorf("%v: the output does not name %s:\n%s", args, first, out)
			}
		}
	})
	if out := runApplyOutput(t); !strings.Contains(out, "one context7 server") {
		t.Errorf("the first project is not told:\n%s", out)
	}
}

func TestCodexConfig_NamesTheSettingsThatDoNotGoToAnotherServer(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	setURL := func(url string) {
		changeServers(t, map[string]any{"api": map[string]any{"enabled": true, "type": "remote", "url": url}})
	}
	setURL("https://one")
	runApplyOutput(t)
	writeUserFile(t, path, strings.Replace(readFile(t, path), "url = \"https://one\"", "url = \"https://one\"\nbearer_token = \"SECRET\"", 1))
	setURL("https://two")

	for _, args := range [][]string{{"--dry-run"}, nil} {
		if out := runApplyOutput(t, args...); !strings.Contains(out, "bearer_token") || strings.Contains(out, "SECRET") {
			t.Errorf("%v: the output must name the setting and not its value:\n%s", args, out)
		}
	}
	if api := codexServers(t, path)["api"]; api["url"] != "https://two" || api["bearer_token"] != nil {
		t.Errorf("api = %v", api)
	}

	writeUserFile(t, path, strings.Replace(readFile(t, path), "url = \"https://two\"", "url = \"https://two\"\nbearer_token = \"SECRET\"", 1))
	changeServers(t, map[string]any{"api": map[string]any{"enabled": true, "type": "remote", "url": "https://two", "headers": map[string]string{"X": "1"}}})
	for _, args := range [][]string{{"--dry-run"}, nil} {
		if out := runApplyOutput(t, args...); !strings.Contains(out, "settings for it stay") || !strings.Contains(out, "bearer_token") || strings.Contains(out, "SECRET") {
			t.Errorf("%v: nobody hears that the key stays:\n%s", args, out)
		}
	}
	if api := codexServers(t, path)["api"]; api["bearer_token"] != "SECRET" {
		t.Errorf("api = %v", api)
	}
}

func TestCodexConfig_NamesTheSettingsThatGoWithTheServer(t *testing.T) {
	path := codexProject(t, "")
	runApplyOutput(t)
	writeUserFile(t, path, strings.Replace(readFile(t, path), "[mcp_servers.context7]\n", "[mcp_servers.context7]\nenv = { TOKEN = \"SECRET\" }\n", 1))
	for _, args := range [][]string{{"--profile=cheap", "--dry-run"}, {"--profile=cheap"}} {
		out := runApplyOutput(t, args...)
		if len(linesWith(out, "Note: ", "context7 server", path, ": env.TOKEN.")) != 1 || strings.Count(out, "together with") != 1 || strings.Contains(out, "SECRET") {
			t.Errorf("%v: nobody hears that the key goes:\n%s", args, out)
		}
	}
	if out := runApplyOutput(t); strings.Contains(out, "TOKEN") {
		t.Errorf("a later apply names it again:\n%s", out)
	}
	if out := runApplyOutput(t, "--profile=cheap"); strings.Contains(readFile(t, path), "[mcp_servers.context7]") || strings.Contains(out, "together with") {
		t.Errorf("a server with nothing of the user's needs no note:\n%s", out)
	}
}

func TestCodexConfig_NamesTheValuesThatNoRecordExplains(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n\n# squadai:mcp:start\n[mcp_servers.context7]\ncommand = \"npx\"\nargs = [\"-y\", \"@upstash/context7-mcp@4.3.0\"]\nenv = { TOKEN = \"SECRET\" }\n# squadai:mcp:end\n")
	for _, args := range [][]string{{"--dry-run"}, nil} {
		if out := runApplyOutput(t, args...); len(linesWith(out, "Note: ", "context7", path, "env.TOKEN", "so they stay")) != 1 || strings.Contains(out, "SECRET") {
			t.Errorf("%v: nobody hears about it:\n%s", args, out)
		}
	}
	if out := runApplyOutput(t); strings.Contains(out, "env.TOKEN") || !strings.Contains(readFile(t, path), "SECRET") {
		t.Errorf("the value is gone or named again:\n%s", out)
	}
}

func TestCodexConfig_NamesTheApprovalsThatHaveNoServer(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n\n# squadai:mcp:start\n# squadai:mcp:end\n\n[mcp_servers.github.tools.create_issue]\napproval_mode = \"approve\"\n")
	for _, args := range [][]string{{"--dry-run"}, nil} {
		if out := runApplyOutput(t, args...); !strings.Contains(out, "no github server") || !strings.Contains(out, "tools.create_issue") {
			t.Errorf("%v: nobody hears about it:\n%s", args, out)
		}
	}
	if strings.Contains(readFile(t, path), "create_issue") {
		t.Error("Codex does not start with this")
	}
}

func TestCodexConfig_SaysWhenItChangesAServerOfAnOlderVersion(t *testing.T) {
	codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	record := filepath.Join(os.Getenv("HOME"), ".squadai", "codex-servers.json")
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	changeServers(t, map[string]any{"context7": map[string]any{"enabled": true, "command": []string{"my-context"}}})
	for _, args := range [][]string{{"--dry-run"}, nil} {
		if out := runApplyOutput(t, args...); !strings.Contains(out, "context7 server in ") {
			t.Errorf("%v: nobody hears about it:\n%s", args, out)
		}
	}
}

func TestCodexConfig_AfterAnUpgradeTheReasonForLeavingSettingsOutIsTrue(t *testing.T) {
	for name, c := range map[string]struct {
		server map[string]any
		says   string
		not    string
	}{
		"other values":    {map[string]any{"enabled": true, "command": []string{"npx", "-y", "foo@1.0.0"}, "environment": map[string]string{"A": "1", "B": "2"}}, "other values", "something else"},
		"another command": {map[string]any{"enabled": true, "command": []string{"npx", "-y", "foo@2.0.0"}, "environment": map[string]string{"A": "1"}}, "something else", "other values"},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexProject(t, "model = \"x\"\n\n# squadai:mcp:start\n[mcp_servers.foo]\ncommand = \"npx\"\nargs = [\"-y\", \"foo@1.0.0\"]\nenv = { A = \"1\", KEY = \"SECRET\" }\n# squadai:mcp:end\n")
			changeServers(t, map[string]any{"foo": c.server})
			out := runApplyOutput(t)
			if strings.Contains(readFile(t, path)+out, "SECRET") {
				t.Fatalf("precondition: the key goes to a server that another setup changed:\n%s", readFile(t, path))
			}
			if lines := linesWith(out, "foo server", path, "env.KEY"); len(lines) != 1 || !strings.Contains(lines[0], c.says) || strings.Contains(lines[0], c.not) {
				t.Errorf("the reason is not true: %q", lines)
			}
		})
	}
}

func TestCodexConfig_AKeyThatTheUserFilledInSurvivesAnUpgrade(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n\n# squadai:mcp:start\n[mcp_servers.foo]\ncommand = \"npx\"\nargs = [\"-y\", \"foo@1.0.0\"]\nenv = { KEY = \"SECRET\", MODE = \"a\" }\n# squadai:mcp:end\n")
	changeServers(t, map[string]any{"foo": map[string]any{"enabled": true, "command": []string{"npx", "-y", "foo@1.0.0"}, "environment": map[string]string{"KEY": "put-yours-here", "MODE": "a"}}})
	if out := runApplyOutput(t); len(linesWith(out, "Note: ", "foo", path, "env.KEY")) != 1 || strings.Contains(out, "env.MODE") || strings.Contains(out, "SECRET") {
		t.Errorf("nobody hears that the key differs from the setup:\n%s", out)
	}
	runApplyOutput(t)
	if got, want := codexServers(t, path)["foo"]["env"], any(map[string]any{"KEY": "SECRET", "MODE": "a"}); !reflect.DeepEqual(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
}

func TestCodexConfig_VerifyFindsWhatThisProjectLeftBehind(t *testing.T) {
	path := codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	changeServers(t, map[string]any{"context7": map[string]any{"enabled": false}})

	var report bytes.Buffer
	if err := RunVerify(nil, &report); err == nil || !strings.Contains(report.String(), path) {
		t.Errorf("err = %v:\n%s", err, report.String())
	}
}

func TestCodexConfig_RestoringSomethingElseLeavesTheRecord(t *testing.T) {
	codexProject(t, "model = \"x\"\n")
	runApplyOutput(t)
	record := filepath.Join(os.Getenv("HOME"), ".squadai", "codex-servers.json")
	if err := os.Remove("AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunApply([]string{"--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		ID string `json:"backup_id"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.ID == "" {
		t.Fatalf("no backup in the report (%v):\n%s", err, out.String())
	}
	inOtherProject(t, "memory", func() { runApplyOutput(t) })
	known := readFile(t, record)

	if err := RunRestore([]string{report.ID}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if readFile(t, record) != known {
		t.Error("the record went back although the file did not")
	}
}

func TestRemove_NamesWhatTheUserAddedToACodexServer(t *testing.T) {
	path := codexProject(t, "model = \"gpt-6.2-sol\"\n")
	mustRun(t, runApply, "--no-review")
	config := readFile(t, path)
	if _, _, found := strings.Cut(config, "[mcp_servers.context7]\n"); !found {
		t.Fatalf("precondition: no context7 in\n%s", config)
	}
	changed := strings.Replace(config, "[mcp_servers.context7]\n", "[mcp_servers.context7]\nstartup_timeout_sec = 90\n\"bad\\nkept: x\\u001b[2J\" = 1\n", 1)
	writeUserFile(t, path, changed+"\n[mcp_servers.context7.env]\nMINE = \"1\"\n\n[mcp_servers.context7.tools.search]\napproval_mode = \"approve\"\n")
	for _, flag := range []string{"--dry-run", "--force"} {
		out := mustRun(t, runRemove, flag)
		if !strings.Contains(out, "config.toml: context7 (bad?kept: x?[2J, env.MINE, startup_timeout_sec)") {
			t.Errorf("remove %s does not name what goes:\n%s", flag, out)
		}
	}
}

func TestCodexConfig_AC_3_AC_4_NamesTheProjectWhereAServerWouldStopCodex(t *testing.T) {
	other := t.TempDir()
	path := codexProject(t, fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n", other))
	runApplyOutput(t)
	if servers := codexServers(t, path); servers["context7"] == nil {
		t.Fatalf("precondition: servers %v", servers)
	}
	file := filepath.Join(other, ".codex", "config.toml")
	writeUserFile(t, file, "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n")

	var out bytes.Buffer
	if err := RunVerify(nil, &out); err == nil || !strings.Contains(out.String(), file) {
		t.Errorf("verify does not name %s (%v):\n%s", file, err, out.String())
	}
	if said := runApplyOutput(t); !strings.Contains(said, file) || !strings.Contains(said, "context7") {
		t.Errorf("apply does not name %s:\n%s", file, said)
	}
	if servers := codexServers(t, path); servers["context7"] != nil || servers["squadai"] == nil {
		t.Errorf("servers %v", servers)
	}
	out.Reset()
	if err := RunVerify(nil, &out); err != nil {
		t.Errorf("verify after apply: %v\n%s", err, out.String())
	}
}
