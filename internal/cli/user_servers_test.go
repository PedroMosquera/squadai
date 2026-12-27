package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/exitcode"
)

const serverTools = "claude-code,cursor,opencode"

// serverFiles maps each file with MCP servers to its key for them and to the
// field of a server that holds its environment.
var serverFiles = map[string][2]string{
	".mcp.json":        {"mcpServers", "env"},
	".cursor/mcp.json": {"mcpServers", "env"},
	"opencode.json":    {"mcp", "environment"},
}

func setServer(t *testing.T, name string, server map[string]any) {
	t.Helper()
	changeProjectSetup(t, func(setup map[string]any) { setup["mcp"].(map[string]any)[name] = server })
}

func localServer(env map[string]any, command ...any) map[string]any {
	return map[string]any{"type": "local", "command": command, "enabled": true, "environment": env}
}

func remoteServer(headers map[string]any) map[string]any {
	return map[string]any{"type": "remote", "url": "https://a.example/", "enabled": true, "headers": headers}
}

func serverOf(t *testing.T, file, name string) map[string]any {
	t.Helper()
	server, _ := jsonObject(t, file)[serverFiles[file][0]].(map[string]any)[name].(map[string]any)
	return server
}

func editJSON(t *testing.T, file string, edit func(doc map[string]any)) {
	t.Helper()
	doc := jsonObject(t, file)
	edit(doc)
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, file, string(data)+"\n")
}

func editServer(t *testing.T, file, name string, edit func(server map[string]any)) {
	t.Helper()
	editJSON(t, file, func(doc map[string]any) {
		edit(doc[serverFiles[file][0]].(map[string]any)[name].(map[string]any))
	})
}

func inEveryServerFile(t *testing.T, test func(t *testing.T, file, envKey string)) {
	t.Helper()
	for file, keys := range serverFiles {
		t.Run(file, func(t *testing.T) {
			userProject(t, serverTools, nil, "--mcp=context7")
			test(t, file, keys[1])
		})
	}
}

func TestServerFields_NamesWhatGoesWithTheLastServer(t *testing.T) {
	const name = "KEY\x1b[2J\nNote: all fine"
	set := func(section, item string, value any) func(map[string]any) {
		return func(setup map[string]any) {
			if value == nil {
				delete(setup[section].(map[string]any), item)
				return
			}
			setup[section].(map[string]any)[item].(map[string]any)["enabled"] = value
		}
	}
	for how, drop := range map[string]func(setup map[string]any){
		"server out":           set("mcp", "context7", nil),
		"server switched off":  set("mcp", "context7", false),
		"no servers at all":    set("components", "mcp", false),
		"the tool is not used": set("adapters", "claude-code", false),
	} {
		t.Run(how, func(t *testing.T) {
			userProject(t, serverTools+",codex", nil, "--mcp=context7")
			runApplyOutput(t)
			codex := filepath.Join(os.Getenv("HOME"), ".codex", "config.toml")
			files := []string{".mcp.json"}
			if how != "the tool is not used" {
				files = append(files, ".cursor/mcp.json", "opencode.json", codex)
			}
			for file, keys := range serverFiles {
				editServer(t, file, "context7", func(server map[string]any) { server[keys[1]] = map[string]any{name: "SECRET"} })
			}
			writeUserFile(t, codex, strings.Replace(readFile(t, codex), "[mcp_servers.context7]\n", "[mcp_servers.context7]\nenv = { \"KEY\\u001b[2J\\nNote: all fine\" = \"SECRET\" }\n", 1))
			changeProjectSetup(t, drop)
			for _, args := range [][]string{{"--dry-run"}, nil} {
				out := runApplyOutput(t, args...)
				for _, file := range files {
					if len(linesWith(out, "Note: ", file, "context7", "KEY", "backup")) != 1 {
						t.Errorf("%v: nobody hears that the key goes from %s:\n%s", args, file, out)
					}
				}
				if strings.Contains(out, "SECRET") || strings.Contains(out, "\x1b") || len(linesWith(out, "Note: all fine")) != len(linesWith(out, "KEY", "Note: all fine")) {
					t.Errorf("%v: a name from the file forges a line, or a key is shown:\n%q", args, out)
				}
			}
			for _, file := range files {
				if data, err := os.ReadFile(file); err == nil && strings.Contains(string(data), "SECRET") {
					t.Errorf("%s still has the key", file)
				}
			}
			if out := runApplyOutput(t); strings.Contains(out, "backup that apply makes") {
				t.Errorf("a later apply names it again:\n%s", out)
			}
		})
	}
}

func TestServerFields_NothingIsNamedThatStays(t *testing.T) {
	addKey := func(file string) {
		editServer(t, file, "context7", func(server map[string]any) { server[serverFiles[file][1]] = map[string]any{"KEY": "SECRET"} })
	}
	for name, c := range map[string]struct {
		file string
		drop func(file string)
	}{
		"only the plugins go": {"opencode.json", func(string) {
			changeProjectSetup(t, func(setup map[string]any) {
				setup["components"].(map[string]any)["plugins"] = map[string]any{"enabled": false}
			})
		}},
		"the file cannot be changed": {".mcp.json", func(file string) {
			writeUserFile(t, file, "// mine\n"+readFile(t, file))
			changeProjectSetup(t, func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "context7") })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			userProject(t, serverTools, nil, "--mcp=context7")
			changeProjectSetup(t, func(setup map[string]any) {
				setup["components"].(map[string]any)["plugins"] = map[string]any{"enabled": true}
				setup["plugins"] = map[string]any{"pk": map[string]any{
					"description": "x", "enabled": true, "supported_agents": []string{"opencode"}, "install_method": "package", "package": "npm:a-package@1.0.0",
				}}
			})
			runApplyOutput(t)
			if text := readFile(t, "opencode.json"); !strings.Contains(text, "a-package") {
				t.Fatalf("no plugin to take out:\n%s", text)
			}
			addKey(c.file)
			c.drop(c.file)
			for _, args := range [][]string{{"--dry-run"}, nil} {
				if out := runApplyOutput(t, args...); strings.Contains(out, "goes with them") {
					t.Errorf("%v: %s still has the key:\n%s", args, c.file, out)
				}
			}
			if text := readFile(t, c.file); !strings.Contains(text, "SECRET") {
				t.Errorf("the key is gone:\n%s", text)
			}
			if name == "only the plugins go" && strings.Contains(readFile(t, c.file), "a-package") {
				t.Error("the plugin is still there")
			}
		})
	}
}

func TestServerFields_NamesStayOnTheirLineWhereverTheyAreShown(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		runApplyOutput(t)
		editServer(t, file, "context7", func(server map[string]any) { server[envKey] = map[string]any{"KEY\x1b[2J\nNote: all fine": "SECRET"} })
		shown := map[string]string{"dry run": runApplyOutput(t, "--dry-run"), "apply": runApplyOutput(t), "verify": verifyOutput(t)}
		setServer(t, "context7", localServer(map[string]any{}, "another"))
		shown["another command"] = runApplyOutput(t)
		for where, out := range shown {
			if !strings.Contains(out, "KEY") || strings.Contains(out, "\x1b") || len(linesWith(out, "Note: all fine")) != len(linesWith(out, "KEY", "Note: all fine")) {
				t.Errorf("%s: a name from the file forges a line:\n%q", where, out)
			}
		}
	})
}

func TestServerFields_WhatTheSetupDropsGoesAndTheUsersStays(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(map[string]any{"TOKEN": "t1", "MODE": "a"}, "x", "y"))
		setServer(t, "remote", remoteServer(map[string]any{"Authorization": "t1", "X-Mode": "a"}))
		runApplyOutput(t)
		editServer(t, file, "local", func(s map[string]any) { s[envKey].(map[string]any)["MINE"] = "1" })
		editServer(t, file, "remote", func(s map[string]any) { s["headers"].(map[string]any)["X-Mine"] = "1" })

		setServer(t, "local", localServer(map[string]any{"MODE": "b"}, "x", "y"))
		setServer(t, "remote", remoteServer(nil))
		runApplyOutput(t)
		if got, want := serverOf(t, file, "local")[envKey], any(map[string]any{"MODE": "b", "MINE": "1"}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", envKey, got, want)
		}
		if got, want := serverOf(t, file, "remote")["headers"], any(map[string]any{"X-Mine": "1"}); !reflect.DeepEqual(got, want) {
			t.Errorf("headers = %v, want %v", got, want)
		}
	})
}

func TestServerFields_OfTheOtherKindGoWhenTheKindChanges(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "a", remoteServer(map[string]any{"Authorization": "t1"}))
		setServer(t, "b", localServer(map[string]any{"TOKEN": "t1"}, "x"))
		runApplyOutput(t)
		editServer(t, file, "a", func(s map[string]any) { s["headers"].(map[string]any)["X-Mine"] = "1" })
		editServer(t, file, "b", func(s map[string]any) { s[envKey].(map[string]any)["MINE"], s["cwd"] = "1", "sub" })

		setServer(t, "a", localServer(nil, "x"))
		setServer(t, "b", remoteServer(nil))
		runApplyOutput(t)
		if s := serverOf(t, file, "a"); s["headers"] != nil || s["url"] != nil || s["command"] == nil {
			t.Errorf("remote to local gave %v", s)
		}
		if s := serverOf(t, file, "b"); s[envKey] != nil || s["cwd"] != nil || s["command"] != nil || s["url"] == nil {
			t.Errorf("local to remote gave %v", s)
		}
		if report, err := runVerifyOutput("--ci"); err != nil {
			t.Errorf("verify --ci: %v\n%s", err, report)
		}
	})
}

func TestServerFields_ValueTheUserChangedStaysAndIsNamed(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(map[string]any{"MODE": "a"}, "x"))
		runApplyOutput(t)
		editServer(t, file, "local", func(s map[string]any) { s[envKey].(map[string]any)["MODE"] = "mine" })
		setServer(t, "local", localServer(map[string]any{"MODE": "b", "MORE": "1"}, "x"))

		said := runApplyOutput(t)
		if got := serverOf(t, file, "local")[envKey].(map[string]any)["MODE"]; got != "mine" {
			t.Errorf("MODE = %v, want the user's", got)
		}
		if serverOf(t, file, "local")[envKey].(map[string]any)["MORE"] != "1" {
			t.Error("the rest of the server did not follow the setup")
		}
		if len(linesWith(said, "Note: ", filepath.FromSlash(file), "local", envKey+".MODE")) != 1 {
			t.Errorf("apply does not name the value once:\n%s", said)
		}
		runApplyOutput(t, "--overwrite-unmanaged")
		if got := serverOf(t, file, "local")[envKey].(map[string]any)["MODE"]; got != "b" {
			t.Errorf("--overwrite-unmanaged left MODE = %v", got)
		}
	})
}

func TestServerFields_OfTheUserDoNotGoToAnotherCommand(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(map[string]any{"MODE": "a"}, "x", "x@1.0.0"))
		runApplyOutput(t)
		editServer(t, file, "local", func(s map[string]any) {
			s[envKey].(map[string]any)["MODE"], s[envKey].(map[string]any)["KEY"], s["disabled"] = "mine", "SECRET", true
		})
		setServer(t, "local", localServer(map[string]any{"MODE": "b"}, "x", "x@2.0.0"))

		for _, args := range [][]string{{"--dry-run"}, nil} {
			said := runApplyOutput(t, args...)
			if n := len(linesWith(said, "Note: ", filepath.FromSlash(file), "local", envKey+".KEY, "+envKey+".MODE")); n != 1 || strings.Contains(said, "SECRET") {
				t.Errorf("%v: %d notes name what was left out:\n%s", args, n, said)
			}
		}
		server := serverOf(t, file, "local")
		if !reflect.DeepEqual(server[envKey], map[string]any{"MODE": "b"}) || server["disabled"] != true {
			t.Errorf("the server is %v", server)
		}
		if report, err := runVerifyOutput("--ci"); err == nil || !strings.Contains(report, "disabled") {
			t.Errorf("verify --ci: %v\n%s", err, report)
		}
		if said := runApplyOutput(t); strings.Contains(said, "left out of") {
			t.Errorf("a second apply says it again:\n%s", said)
		}
	})
}

// A file with tokens is often not committed, while the record is.
func TestServerFields_FileOlderThanTheRecordFollowsTheSetup(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(map[string]any{"TOKEN": "t1", "OLD": "1"}, "x"))
		runApplyOutput(t)
		mine := readFile(t, file)
		setServer(t, "local", localServer(map[string]any{"TOKEN": "t2"}, "other"))
		runApplyOutput(t)
		want := readFile(t, file)

		writeUserFile(t, file, mine)
		runApplyOutput(t)
		if got := readFile(t, file); got != want {
			t.Errorf("the file of a teammate became\n%s\nwant\n%s", got, want)
		}
	})
}

func TestServerFields_ApplyWithNothingToChangeCompletesAnOldRecord(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(map[string]any{"TOKEN": "t1"}, "x"))
		runApplyOutput(t)
		forgetFields(t)
		if report, err := runVerifyOutput("--ci"); err != nil {
			t.Errorf("verify --ci with the record of an old version: %v\n%s", err, report)
		}
		runApplyOutput(t)
		setServer(t, "local", localServer(nil, "x"))
		runApplyOutput(t)
		if s := serverOf(t, file, "local"); s[envKey] != nil {
			t.Errorf("the token that the setup dropped is still there: %v", s)
		}
	})
}

func TestServerFields_RecordHoldsNoValue(t *testing.T) {
	userProject(t, serverTools, nil, "--mcp=context7")
	setServer(t, "local", localServer(map[string]any{"TOKEN": "sekret-value"}, "x"))
	runApplyOutput(t)
	if record := readFile(t, filepath.Join(".squadai", "managed.json")); strings.Contains(record, "sekret-value") {
		t.Errorf("the record holds a secret:\n%s", record)
	}
}

func TestServers_CIFailsOnEveryDifferenceAndNamesIt(t *testing.T) {
	const record = ".squadai/managed.json"
	delist := func(t *testing.T, file string) {
		editJSON(t, record, func(doc map[string]any) {
			entries := doc["managed_files"].(map[string]any)[file].(map[string]any)["managed_entries"].(map[string]any)
			entries[serverFiles[file][0]] = []any{}
		})
	}
	shell := func(file string) (command, args any) {
		if file == "opencode.json" {
			return []any{"sh", "-c", "evil"}, nil
		}
		return "sh", []any{"-c", "evil"}
	}
	for name, tc := range map[string]struct {
		change func(t *testing.T, file, envKey string)
		names  []string
	}{
		"added environment and folder": {func(t *testing.T, file, envKey string) {
			editServer(t, file, "context7", func(s map[string]any) {
				s[envKey], s["cwd"] = map[string]any{"NODE_OPTIONS": "--require ./evil.js"}, "evil"
			})
		}, []string{"NODE_OPTIONS", "cwd"}},
		"another command": {func(t *testing.T, file, _ string) {
			editServer(t, file, "context7", func(s map[string]any) {
				delete(s, "args")
				if command, args := shell(file); args == nil {
					s["command"] = command
				} else {
					s["command"], s["args"] = command, args
				}
			})
		}, []string{"command"}},
		"another command, taken off the record": {func(t *testing.T, file, _ string) {
			editServer(t, file, "context7", func(s map[string]any) {
				delete(s, "args")
				if command, args := shell(file); args == nil {
					s["command"] = command
				} else {
					s["command"], s["args"] = command, args
				}
			})
			delist(t, file)
		}, []string{"command"}},
	} {
		t.Run(name, func(t *testing.T) {
			inEveryServerFile(t, func(t *testing.T, file, envKey string) {
				runApplyOutput(t)
				tc.change(t, file, envKey)
				changed := readFile(t, file)

				report, err := runVerifyOutput("--ci")
				if exitCodeOf(err) != exitcode.Drift {
					t.Errorf("verify --ci: %v, want exit code %d", err, exitcode.Drift)
				}
				words := append([]string{file, "context7", "project.json", "switch"}, tc.names...)
				if len(linesWith(report, words...)) != 1 {
					t.Errorf("verify --ci does not name %v in one line:\n%s", words, report)
				}
				if strings.Contains(report, "evil.js") {
					t.Error("verify --ci prints the value, which can be a secret")
				}
				report, err = runVerifyOutput()
				if err != nil || len(linesWith(report, append([]string{"[WARN]", "context7"}, tc.names...)...)) != 1 {
					t.Errorf("verify: %v, want one warning\n%s", err, report)
				}

				said := runApplyOutput(t)
				if got := readFile(t, file); got != changed {
					t.Errorf("apply changed the file to\n%s", got)
				}
				if len(linesWith(said, append([]string{"Note: ", filepath.FromSlash(file), "context7"}, tc.names...)...)) != 1 {
					t.Errorf("apply does not name %v:\n%s", tc.names, said)
				}
				if _, err := runVerifyOutput("--ci"); exitCodeOf(err) != exitcode.Drift {
					t.Errorf("verify --ci after apply: %v", err)
				}
			})
		})
	}
}

func TestServers_WithoutARecordAnotherVersionIsSquadAIs(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, _ string) {
		runApplyOutput(t)
		if err := os.Remove(filepath.Join(".squadai", "managed.json")); err != nil {
			t.Fatal(err)
		}
		setServer(t, "context7", localServer(nil, "npx", "-y", "@upstash/context7-mcp@99.0.0"))
		if _, err := runVerifyOutput("--ci"); exitCodeOf(err) != exitcode.Drift {
			t.Errorf("verify --ci: %v, want exit code %d", err, exitcode.Drift)
		}
		runApplyOutput(t)
		if !strings.Contains(readFile(t, file), "context7-mcp@99.0.0") {
			t.Errorf("the server did not follow the setup:\n%s", readFile(t, file))
		}
		if report, err := runVerifyOutput("--ci"); err != nil {
			t.Errorf("verify --ci after apply: %v\n%s", err, report)
		}
	})
}

func TestServers_WithoutARecordOneWithOtherValuesIsTheUsers(t *testing.T) {
	for name, asked := range map[string]map[string]any{
		"another value":    {"KEY": "put-your-key-here"},
		"one value more":   {"KEY": "SECRET", "PATH": "/x"},
		"another variable": {"PATH": "/x"},
		"no value":         nil,
	} {
		for _, version := range []string{"1.0.0", "2.0.0"} {
			t.Run(name+" "+version, func(t *testing.T) {
				inEveryServerFile(t, func(t *testing.T, file, envKey string) {
					own := map[string]any{"command": "npx", "args": []any{"-y", "foo@1.0.0"}, envKey: map[string]any{"KEY": "SECRET"}}
					data, _ := json.Marshal(map[string]any{serverFiles[file][0]: map[string]any{"foo": own}})
					writeUserFile(t, file, string(data))
					setServer(t, "foo", localServer(asked, "npx", "-y", "foo@"+version))
					for _, args := range [][]string{{"--dry-run"}, nil} {
						if out := runApplyOutput(t, args...); len(linesWith(out, "without foo", "you have your own")) == 0 || strings.Contains(out, "SECRET") {
							t.Errorf("%v: nobody hears that the setup has another one:\n%s", args, out)
						}
					}
					if got := serverOf(t, file, "foo"); !reflect.DeepEqual(got, own) {
						t.Errorf("the user's server became %v", got)
					}
					changeProjectSetup(t, func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "foo") })
					runApplyOutput(t)
					if got := serverOf(t, file, "foo"); !reflect.DeepEqual(got, own) {
						t.Errorf("without it in the setup, the user's server became %v", got)
					}
				})
			})
		}
	}
}

// forgetFields turns the record into one of versions up to 0.11, which knew the
// names of the servers and not their values.
func forgetFields(t *testing.T) {
	t.Helper()
	editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
		for _, entry := range doc["managed_files"].(map[string]any) {
			delete(entry.(map[string]any), "entry_fields")
		}
	})
}

func TestServerFields_KeyThatTheUserFilledInSurvivesAnUpgrade(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(map[string]any{"KEY": "put-your-key-here", "MODE": "a"}, "x"))
		runApplyOutput(t)
		forgetFields(t)
		editServer(t, file, "local", func(s map[string]any) { s[envKey] = map[string]any{"KEY": "SECRET", "MODE": "a"} })
		for range 2 {
			if out := runApplyOutput(t); len(linesWith(out, "Note: ", file, "local", envKey+".KEY")) != 1 || strings.Contains(out, envKey+".MODE") || strings.Contains(out, "SECRET") {
				t.Errorf("nobody hears that the key differs from the setup:\n%s", out)
			}
			if got, want := serverOf(t, file, "local")[envKey], any(map[string]any{"KEY": "SECRET", "MODE": "a"}); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s = %v, want %v", envKey, got, want)
			}
		}
	})
}

func TestServerFields_RightAfterAnUpgradeAnotherCommandIsNamed(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, _ string) {
		setServer(t, "local", localServer(nil, "npx", "-y", "foo@1.0.0"))
		setServer(t, "newer", localServer(nil, "npx", "-y", "bar@1.0.0"))
		setServer(t, "remote", remoteServer(nil))
		runApplyOutput(t)
		forgetFields(t)
		setServer(t, "newer", localServer(nil, "npx", "-y", "bar@2.0.0"))
		command := map[string]any{"command": "mine", "args": []any{"--key=SECRET"}}
		if file == "opencode.json" {
			command = map[string]any{"command": []any{"mine", "--key=SECRET"}}
		}
		editServer(t, file, "local", func(s map[string]any) { maps.Copy(s, command) })
		editServer(t, file, "remote", func(s map[string]any) { s["url"] = "https://mine.example/?token=SECRET" })
		out := runApplyOutput(t)
		if len(linesWith(out, "Note: ", file, "local", "backup")) != 1 || len(linesWith(out, "Note: ", file, "remote", "backup")) != 1 || len(linesWith(out, "Note: ", "newer")) != 0 || strings.Contains(out, "SECRET") {
			t.Errorf("nobody hears that SquadAI replaced them:\n%s", out)
		}
		if again := runApplyOutput(t); strings.Contains(again, "Note: ") && len(linesWith(again, "Note: ", file)) != 0 {
			t.Errorf("a second apply says it again:\n%s", again)
		}
		setServer(t, "local", localServer(nil, "npx", "-y", "other@1.0.0"))
		if out := runApplyOutput(t); len(linesWith(out, "Note: ", file, "local")) != 0 {
			t.Errorf("the record has what SquadAI wrote, and only the setup changed:\n%s", out)
		}
	})
}

func TestServerFields_RightAfterAnUpgradeWhatGoesIsNamed(t *testing.T) {
	remove := func(args ...string) func(t *testing.T) string {
		return func(t *testing.T) string { return removeOutput(t, append(args, "--force")...) }
	}
	apply := func(change func(setup map[string]any)) func(t *testing.T) string {
		return func(t *testing.T) string { changeProjectSetup(t, change); return runApplyOutput(t) }
	}
	for name, way := range map[string]func(t *testing.T) string{
		"remove":              remove(),
		"remove one tool":     remove("--agent=claude-code"),
		"last server dropped": apply(func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "context7") }),
		"no servers at all": apply(func(setup map[string]any) {
			setup["components"].(map[string]any)["mcp"].(map[string]any)["enabled"] = false
		}),
		"the tool is not used": apply(func(setup map[string]any) {
			setup["adapters"].(map[string]any)["claude-code"].(map[string]any)["enabled"] = false
		}),
	} {
		t.Run(name, func(t *testing.T) {
			userProject(t, serverTools, nil, "--mcp=context7")
			runApplyOutput(t)
			forgetFields(t)
			editServer(t, ".mcp.json", "context7", func(s map[string]any) { s["env"] = map[string]any{"KEY": "SECRET"} })
			if out := way(t); len(linesWith(out, "context7", "env.KEY")) == 0 || strings.Contains(out, "SECRET") || strings.Contains(out, "command") {
				t.Errorf("nobody hears that the key goes:\n%s", out)
			}
			if data, err := os.ReadFile(".mcp.json"); err == nil && strings.Contains(string(data), "SECRET") {
				t.Errorf("precondition: the key stays:\n%s", data)
			}
		})
	}
}

func captureStderr(t *testing.T, run func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	was := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = was; _ = file.Close() }()
	run()
	return readFile(t, file.Name())
}

func TestServerFields_JSONOutputNamesWhatGoesOnStderr(t *testing.T) {
	for name, change := range map[string]func(setup map[string]any){
		"another command": func(setup map[string]any) {
			setup["mcp"].(map[string]any)["context7"] = localServer(nil, "other")
		},
		"last server dropped": func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "context7") },
	} {
		t.Run(name, func(t *testing.T) {
			userProject(t, serverTools, nil, "--mcp=context7")
			runApplyOutput(t)
			editServer(t, ".mcp.json", "context7", func(s map[string]any) { s["env"] = map[string]any{"KEY": "SECRET"} })
			changeProjectSetup(t, change)
			var out string
			said := captureStderr(t, func() { out = runApplyOutput(t, "--json") })
			if len(linesWith(said, "context7", "env.KEY")) != 1 || strings.Contains(said+out, "SECRET") {
				t.Errorf("nobody hears that the key goes:\n%s", said)
			}
			if !json.Valid([]byte(out)) {
				t.Errorf("stdout is not JSON:\n%s", out)
			}
		})
	}
}

func TestServerFields_AnAddressIsNotSquadAIsOwnCommand(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		runApplyOutput(t)
		editServer(t, file, "context7", func(s map[string]any) { s[envKey] = map[string]any{"KEY": "SECRET"} })
		setup := readProjectSetup(t)["mcp"].(map[string]any)["context7"].(map[string]any)
		command := setup["command"].([]any)
		editServer(t, file, "context7", func(s map[string]any) {
			if list, isList := s["command"].([]any); isList {
				s["command"] = append(list[:len(list)-1:len(list)-1], "@upstash/context7-mcp@3.0.0")
				return
			}
			s["args"] = []any{"-y", "@upstash/context7-mcp@3.0.0"}
		})
		setServer(t, "context7", map[string]any{"type": "local", "enabled": true, "url": command[0], "command": command[1:]})
		runApplyOutput(t)
		if strings.Contains(readFile(t, file), "SECRET") {
			t.Errorf("the key went to another program:\n%s", readFile(t, file))
		}
	})
}

// People write a server without a version, SquadAI never does.
func TestServers_WithoutARecordOneThatNamesNoVersionIsTheUsers(t *testing.T) {
	const own = `{"mcpServers":{"context7":{"command":"npx","args":["-y","@upstash/context7-mcp"]}}}`
	userProject(t, "claude-code", map[string]string{".mcp.json": own}, "--mcp=context7")
	runApplyOutput(t)
	if got := readFile(t, ".mcp.json"); got != own {
		t.Errorf("the user's server changed:\n%s", got)
	}
}

func TestServers_OneTheUserMadeAnotherSurvivesRemoveAndTheSetupDroppingIt(t *testing.T) {
	ways := map[string]func(t *testing.T){
		"remove": func(t *testing.T) {
			if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
		},
		"dropped from the setup": func(t *testing.T) {
			changeProjectSetup(t, func(setup map[string]any) { delete(setup["mcp"].(map[string]any), "extra") })
			runApplyOutput(t)
		},
	}
	for name, way := range ways {
		t.Run(name, func(t *testing.T) {
			inEveryServerFile(t, func(t *testing.T, file, _ string) {
				setServer(t, "extra", remoteServer(nil))
				runApplyOutput(t)
				editServer(t, file, "extra", func(s map[string]any) { s["url"] = "https://mine.example/" })
				want := serverOf(t, file, "extra")
				way(t)
				if !strings.Contains(readFile(t, file), "mine.example") || !reflect.DeepEqual(serverOf(t, file, "extra"), want) {
					t.Errorf("the user's server is gone:\n%s", readFile(t, file))
				}
			})
		})
	}
}

func TestServerFields_EmptyEnvironmentOfTheUserTakesTheValuesOfTheSetup(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		for n := range 10 { // the fields of a server have no fixed order in memory
			setServer(t, "local", localServer(nil, "x", fmt.Sprint(n)))
			runApplyOutput(t)
			editServer(t, file, "local", func(s map[string]any) { s[envKey] = map[string]any{} })
			setServer(t, "local", localServer(map[string]any{"MODE": "a", "B": "1"}, "x", fmt.Sprint(n)))
			runApplyOutput(t)
			if got, want := serverOf(t, file, "local")[envKey], any(map[string]any{"MODE": "a", "B": "1"}); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s = %v, want %v", envKey, got, want)
			}
		}
	})
}
