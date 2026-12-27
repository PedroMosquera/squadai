package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

func setClaudeAdapter(t *testing.T, project, field string, value any) {
	t.Helper()
	editProjectConfig(t, project, func(cfg map[string]any) {
		cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
		cfg["adapters"].(map[string]any)["claude-code"].(map[string]any)[field] = value
	})
}

func claudeDoc(t *testing.T, project string) map[string]any {
	t.Helper()
	doc, _ := readExact(t, filepath.Join(project, ".claude", "settings.json")).(map[string]any)
	return doc
}

func editClaudeDoc(t *testing.T, project string, edit func(doc map[string]any)) {
	t.Helper()
	doc := claudeDoc(t, project)
	edit(doc)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), string(data))
}

func TestSettings_ShareAKeyWithOtherComponents(t *testing.T) {
	declare := func(env, allow string) map[string]any {
		return map[string]any{"env": map[string]any{env: "1"}, "permissions": map[string]any{"allow": []any{allow}}}
	}
	for name, first := range map[string]func(t *testing.T, project string){
		"together": func(*testing.T, string) {},
		"settings last": func(t *testing.T, project string) {
			setAgentTeams(t, project, true)
			mustRun(t, runApply, "--no-review")
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := setupHooksProject(t, nil)
			first(t, project)
			settled := func(env, allow string, teams bool) {
				t.Helper()
				setAgentTeams(t, project, teams)
				setClaudeAdapter(t, project, "settings", declare(env, allow))
				mustRun(t, runApply, "--no-review")
				mustRun(t, runVerify)
				for _, a := range planActions(t) {
					if a.Action != domain.ActionSkip && strings.HasSuffix(a.TargetPath, "settings.json") {
						t.Errorf("%s, %s, teams %v: still planned after apply: %s %s", env, allow, teams, a.Component, a.Action)
					}
				}
				doc := claudeDoc(t, project)
				want := map[string]any{env: "1"}
				if teams {
					want[agentTeamsVar] = "1"
				}
				if !reflect.DeepEqual(doc["env"], any(want)) {
					t.Errorf("env = %v, want %v", doc["env"], want)
				}
				permissions, _ := doc["permissions"].(map[string]any)
				deny, _ := permissions["deny"].([]any)
				if !reflect.DeepEqual(permissions["allow"], []any{allow}) || len(deny) == 0 {
					t.Errorf("permissions = %v, want %q allowed and SquadAI's deny rules", permissions, allow)
				}
			}
			settled("FOO", "Read(a)", true)
			settled("BAR", "Read(b)", true)
			settled("BAR", "Read(b)", false)
			settled("BAR", "Read(b)", true)

			mustRun(t, runRemove, "--force")
			if data, err := os.ReadFile(filepath.Join(project, ".claude", "settings.json")); !os.IsNotExist(err) {
				t.Errorf("remove left %s, %v", data, err)
			}
		})
	}
}

func TestSettings_RecordOfAnOlderVersionStaysWholeWithAgentTeams(t *testing.T) {
	project := setupHooksProject(t, map[string]string{filepath.Join(".claude", "settings.json"): `{"env":{"FOO":"1"}}`})
	writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"), `{"managed_files":{".claude/settings.json":{"managed_keys":["env"]}}}`)
	setAgentTeams(t, project, true)
	for _, name := range []string{"FOO", "BAR"} {
		setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{name: "1"}})
		mustRun(t, runApply, "--no-review")
		mustRun(t, runVerify)
		if got, want := claudeDoc(t, project)["env"], any(map[string]any{name: "1", agentTeamsVar: "1"}); !reflect.DeepEqual(got, want) {
			t.Errorf("env = %v, want %v", got, want)
		}
	}
}

func TestSettings_ValueReplacedWithConsentFollowsTheSetup(t *testing.T) {
	project := setupHooksProject(t, map[string]string{filepath.Join(".claude", "settings.json"): `{"env":{"MY":"x","FOO":"mine"},"model":"m"}`})
	setAgentTeams(t, project, true)
	mustRun(t, runApply, "--no-review")
	setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": "1"}})
	mustRun(t, runApply, "--no-review")
	if got := claudeDoc(t, project)["env"].(map[string]any)["FOO"]; got != "mine" {
		t.Errorf("without consent, FOO = %v", got)
	}
	if said := mustRun(t, runApply, "--no-review", "--overwrite-unmanaged"); strings.Contains(said, "keeps your own") {
		t.Errorf("says that it kept what it replaced:\n%s", said)
	}
	if got := claudeDoc(t, project)["env"].(map[string]any)["FOO"]; got != "1" {
		t.Errorf("with consent, FOO = %v", got)
	}
	setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"BAR": "1"}})
	mustRun(t, runApply, "--no-review")
	mustRun(t, runVerify)
	if got, want := claudeDoc(t, project)["env"], any(map[string]any{"MY": "x", "BAR": "1", agentTeamsVar: "1"}); !reflect.DeepEqual(got, want) {
		t.Errorf("env = %v, want %v", got, want)
	}
	mustRun(t, runRemove, "--force")
	if got, want := claudeDoc(t, project), (map[string]any{"model": "m", "env": map[string]any{"MY": "x"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("after remove the file holds %v, want %v", got, want)
	}
}

func TestAgentTeamsEnv_ValueTheUserChangedLaterStays(t *testing.T) {
	setups := map[string]func(t *testing.T, project string){
		"agent teams alone": func(*testing.T, string) {},
		"settings declare env too": func(t *testing.T, project string) {
			setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": "1"}})
		},
	}
	ways := map[string]func(t *testing.T, project string){
		"remove": func(t *testing.T, _ string) { mustRun(t, runRemove, "--force") },
		"Claude Code switched off": func(t *testing.T, project string) {
			setClaudeAdapter(t, project, "enabled", false)
			mustRun(t, runApply, "--no-review")
		},
		"agent teams switched off": func(t *testing.T, project string) {
			setAgentTeams(t, project, false)
			mustRun(t, runApply, "--no-review")
		},
		"another apply": func(t *testing.T, _ string) { mustRun(t, runApply, "--no-review"); mustRun(t, runVerify) },
	}
	for setup, prepare := range setups {
		for way, out := range ways {
			t.Run(setup+", "+way, func(t *testing.T) {
				project := setupHooksProject(t, nil)
				prepare(t, project)
				setAgentTeams(t, project, true)
				mustRun(t, runApply, "--no-review")
				editClaudeDoc(t, project, func(doc map[string]any) { doc["env"].(map[string]any)[agentTeamsVar] = "0" })

				out(t, project)
				env, _ := claudeDoc(t, project)["env"].(map[string]any)
				if env[agentTeamsVar] != "0" {
					t.Errorf("env = %v, want the user's 0", env)
				}
				if _, declared := env["FOO"]; declared && (way == "remove" || way == "Claude Code switched off") {
					t.Errorf("env = %v still has what the setup declared", env)
				}
			})
		}
	}
}

func TestPermissions_OfAnotherShapeStayAndAreNamed(t *testing.T) {
	for value, reason := range map[string]string{
		`{"deny":"Bash(rm *)"}`:                   `"deny" under "permissions" is not a list`,
		`{"deny":{"Bash":"rm *"},"allow":["x"]}`:  `"deny" under "permissions" is not a list`,
		`{"deny":["Read(mine)"],"ask":"Bash(x)"}`: `"ask" under "permissions" is not a list`,
		`["Bash(rm *)"]`:                          `"permissions" is not an object`,
	} {
		t.Run(value, func(t *testing.T) {
			rel := filepath.Join(".claude", "settings.json")
			user := `{"permissions":` + value + `}`
			project := setupHooksProject(t, map[string]string{rel: user})
			setAgentTeams(t, project, true)
			want := parseExactJSON(t, value)
			for _, when := range []string{"after apply", "after a second apply"} {
				said := mustRun(t, runApply, "--no-review")
				if note := "Note: left " + filepath.Join(project, rel) + " as it is: " + reason; strings.Count(said, note) != 1 {
					t.Errorf("%s: want one line with %q:\n%s", when, note, said)
				}
				doc := claudeDoc(t, project)
				if !reflect.DeepEqual(doc["permissions"], want) {
					t.Errorf("%s: permissions = %v, want %v", when, doc["permissions"], want)
				}
				if env, _ := doc["env"].(map[string]any); env[agentTeamsVar] != "1" {
					t.Errorf("%s: the rest of the file was not set up: %v", when, doc)
				}
			}
			mustRun(t, runVerify)
			mustRun(t, runRemove, "--force")
			if now := claudeDoc(t, project); !reflect.DeepEqual(any(now), parseExactJSON(t, user)) {
				t.Errorf("after remove the file holds %v, was %s", now, user)
			}
		})
	}
}

func TestSettings_DeclaredStartAgentReplacesTheOneOfSquadAI(t *testing.T) {
	project := setupHooksProject(t, nil)
	editProjectConfig(t, project, func(cfg map[string]any) {
		cfg["claude"] = map[string]any{"start_with_orchestrator": true}
	})
	mustRun(t, runApply, "--no-review")
	if got := claudeDoc(t, project)["agent"]; got != "orchestrator" {
		t.Fatalf("precondition: agent = %v", got)
	}
	setClaudeAdapter(t, project, "settings", map[string]any{"agent": "mine"})
	mustRun(t, runApply, "--no-review")
	if got := claudeDoc(t, project)["agent"]; got != "mine" {
		t.Errorf("agent = %v, want the declared one", got)
	}
}

func TestPermissions_OwnAskGivesWayToADeclaredDenyAndComesBack(t *testing.T) {
	project := setUpTDD(t)
	declare := func(permission map[string]any) {
		editProjectConfig(t, project, func(cfg map[string]any) {
			object(cfg, "components")["settings"] = map[string]any{"enabled": true}
			object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"permission": permission}
		})
		mustRun(t, runApply, "--no-review")
	}
	rules := func() any {
		return object(jsonObject(t, filepath.Join(project, "opencode.json")), "permission")["bash"]
	}
	for name, declared := range map[string]map[string]any{
		"word":    {"bash": "deny", "webfetch": "ask"},
		"section": {"bash": map[string]any{"*": "deny", "ls": "allow"}},
		"command": {"bash": map[string]any{"sudo *": "deny"}},
		"all":     {"*": "deny"},
	} {
		t.Run(name, func(t *testing.T) {
			declare(declared)
			if bash, _ := rules().(map[string]any); bash["sudo rm*"] != nil {
				t.Errorf("the ask of SquadAI weakens the declared deny: %v", bash)
			}
			passesEveryVerify(t)
			declare(map[string]any{"webfetch": "ask"})
			if bash, _ := rules().(map[string]any); bash["sudo rm*"] != "ask" {
				t.Errorf("the rules of SquadAI are not back: %v", rules())
			}
			passesEveryVerify(t)
		})
	}
	for name, declared := range map[string]map[string]any{
		"allow":                     {"bash": "allow"},
		"deny with a section apart": {"*": "deny", "bash": map[string]any{"*": "ask"}},
	} {
		t.Run(name, func(t *testing.T) {
			declare(declared)
			if bash, _ := rules().(map[string]any); bash["*"] == nil || bash["sudo rm*"] != "ask" {
				t.Errorf("the ask of SquadAI must stay: %v", rules())
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_DeclaredRulesBesideTheOnesOfSquadAISettleAtOnce(t *testing.T) {
	const force = "git push --force*"
	for name, c := range map[string]struct {
		declared map[string]any
		command  string
		want     string
	}{
		"ask below a deny of everything": {map[string]any{"*": "deny", force: "ask"}, "git push --force x", "ask"},
		"ask below a deny":               {map[string]any{"git push*": "deny", force: "ask"}, "git push --force x", "deny"},
		"ask below an allow":             {map[string]any{"git push*": "allow", force: "ask"}, "git push --force x", "ask"},
		"deny below an allow":            {map[string]any{"git push*": "allow", force: "deny"}, "git push --force x", "deny"},
		"ask below an allow of all":      {map[string]any{"*": "allow", force: "ask"}, "git push --force x", "ask"},
		"another ask below its deny":     {map[string]any{"sudo *": "deny", "sudo rm*": "ask"}, "sudo rm x", "ask"},
		"not one of SquadAI's":           {map[string]any{"npm publish*": "allow", "npm publish --dry*": "ask"}, "npm publish --dry x", "ask"},
		"deny of the bare command":       {map[string]any{"git push *": "allow", "git push": "deny"}, "git push", "deny"},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			editProjectConfig(t, project, func(cfg map[string]any) {
				object(cfg, "components")["settings"] = map[string]any{"enabled": true}
				object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"permission": map[string]any{"bash": c.declared}}
			})
			file := filepath.Join(project, "opencode.json")
			var first string
			for n := range 3 {
				mustRun(t, runApply, "--no-review")
				body := readFile(t, file)
				if n == 0 {
					first = body
				}
				if body != first {
					t.Errorf("apply %d changed the file again:\n%s\nwas\n%s", n+1, body, first)
				}
				if got := effectOf(t, body, c.command); got != c.want {
					t.Errorf("after apply %d %q gets %s, want %s:\n%s", n+1, c.command, got, c.want, body)
				}
				passesEveryVerify(t)
			}
		})
	}
}

// effectOf returns what OpenCode does with command: the last rule that matches counts,
// and a " *" at the end of a pattern also matches nothing.
func effectOf(t *testing.T, config, command string) string {
	t.Helper()
	order := fileutil.ReadKeyOrder([]byte(config)).Child("permission").Child("bash")
	rules := object(parseJSON(t, config), "permission", "bash")
	effect := "allow"
	for _, glob := range order.Keys() {
		pattern := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(glob))
		if start, optional := strings.CutSuffix(pattern, " .*"); optional {
			pattern = start + "( .*)?"
		}
		if regexp.MustCompile("^" + pattern + "$").MatchString(command) {
			effect = rules[glob].(string)
		}
	}
	return effect
}

func TestPermissions_ADeclaredRuleCountsAlsoInAFileThatAnOlderVersionSorted(t *testing.T) {
	const force = "git push --force*"
	for name, c := range map[string]struct {
		declared map[string]any
		mine     map[string]any
		command  string
		want     string
	}{
		"deny below an allow":    {map[string]any{"git push*": "allow", force: "deny"}, nil, "git push --force x", "deny"},
		"ask below an allow":     {map[string]any{"git push*": "allow", force: "ask"}, nil, "git push --force x", "ask"},
		"deny below an ask":      {map[string]any{"git push*": "ask", "git push origin*": "deny"}, nil, "git push origin x", "deny"},
		"not one of SquadAI's":   {map[string]any{"npm publish*": "allow", "npm publish --dry*": "deny"}, nil, "npm publish --dry x", "deny"},
		"two below one":          {map[string]any{"git push*": "allow", force: "ask", "git push --force-with-lease*": "deny"}, nil, "git push --force-with-lease x", "deny"},
		"beside one of the user": {map[string]any{"git push*": "allow", force: "deny"}, map[string]any{"git push --dry*": "deny"}, "git push --force x", "deny"},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			declareForOpenCode(t, project, map[string]any{"bash": c.declared})
			mustRun(t, runApply, "--no-review")
			file := filepath.Join(project, "opencode.json")
			doc := jsonObject(t, file)
			maps.Copy(object(doc, "permission", "bash"), c.mine)
			sorted, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, file, string(sorted))
			asRecordedBy0_11(t, project, "opencode.json")
			if got := effectOf(t, string(sorted), c.command); got == c.want {
				t.Fatalf("precondition: %q gets %s already", c.command, got)
			}
			var first string
			for n := range 3 {
				mustRun(t, runApply, "--no-review")
				body := readFile(t, file)
				if n == 0 {
					first = body
				}
				if body != first {
					t.Errorf("apply %d changed the file again:\n%s\nwas\n%s", n+1, body, first)
				}
				if got := effectOf(t, body, c.command); got != c.want {
					t.Errorf("after apply %d %q gets %s, want %s:\n%s", n+1, c.command, got, c.want, body)
				}
				order := fileutil.ReadKeyOrder([]byte(body)).Child("permission").Child("bash").Keys()
				for glob := range c.mine {
					if slices.Index(order, glob) > slices.Index(order, "git push*") {
						t.Errorf("the user's own rule is in another place:\n%s", body)
					}
				}
			}
		})
	}
}

func TestPermissions_ADeclaredRuleThatLostItsEffectGetsItBack(t *testing.T) {
	const force = "git push --force*"
	for name, c := range map[string]struct {
		behind map[string]any
		want   string
	}{
		"to a wider allow":       {map[string]any{"git *": "allow"}, "deny"},
		"to an allow of all":     {map[string]any{"*": "allow"}, "deny"},
		"in part, to one of its": {map[string]any{"git push --force x*": "allow"}, "allow"},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			declareForOpenCode(t, project, map[string]any{"bash": map[string]any{force: "deny"}})
			mustRun(t, runApply, "--no-review")
			file := filepath.Join(project, "opencode.json")
			for glob, effect := range c.behind {
				editJSONRules(t, file, glob, effect.(string))
			}
			if got := effectOf(t, readFile(t, file), "git push --force x"); got != "allow" {
				t.Fatalf("precondition: it is still %s", got)
			}
			if _, err := runVerifyOutput("--ci"); (err != nil) != (c.want == "deny") {
				t.Errorf("verify --ci: %v", err)
			}
			mustRun(t, runApply, "--no-review")
			body := readFile(t, file)
			if got := effectOf(t, body, "git push --force x"); got != c.want {
				t.Errorf("it is %s, want %s:\n%s", got, c.want, body)
			}
			mustRun(t, runApply, "--no-review")
			if again := readFile(t, file); again != body {
				t.Errorf("the second apply changed the file:\n%s\nwas\n%s", again, body)
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_ADeclaredRuleCountsInAFileThatAnOlderVersionSorted(t *testing.T) {
	agent := []string{"agent", "build", "permission"}
	for name, c := range map[string]struct {
		at          []string
		want        string
		also, users map[string]any
	}{
		"deny of an agent":                    {agent, "deny", nil, nil},
		"ask of an agent":                     {agent, "ask", nil, nil},
		"ask of an agent, and another deny":   {agent, "ask", map[string]any{"curl *": "deny"}, nil},
		"ask, and another deny":               {[]string{"permission"}, "ask", map[string]any{"curl *": "deny"}, nil},
		"ask, and another deny of the user":   {[]string{"permission"}, "ask", nil, map[string]any{"aws *": "deny"}},
		"ask, and a deny on both sides of it": {[]string{"permission"}, "ask", map[string]any{"curl *": "deny"}, map[string]any{"zip *": "deny"}},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			rules := map[string]any{"npm publish*": "allow", "npm publish --tag*": c.want}
			maps.Copy(rules, c.also)
			editProjectConfig(t, project, func(cfg map[string]any) {
				object(cfg, "components")["settings"] = map[string]any{"enabled": true}
				settings := map[string]any{}
				object(settings, c.at...)["bash"] = rules
				object(cfg, "adapters", "opencode")["settings"] = settings
			})
			mustRun(t, runApply, "--no-review")
			file := filepath.Join(project, "opencode.json")
			doc := jsonObject(t, file)
			maps.Copy(object(doc, append(slices.Clone(c.at), "bash")...), c.users)
			sorted, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, file, string(sorted))
			asRecordedBy0_11(t, project, "opencode.json")
			counts := func() bool {
				at := fileutil.ReadKeyOrder([]byte(readFile(t, file)))
				for _, key := range c.at {
					at = at.Child(key)
				}
				keys := at.Child("bash").Keys()
				return slices.Index(keys, "npm publish*") < slices.Index(keys, "npm publish --tag*")
			}
			if counts() {
				t.Fatal("precondition: an older version sorts the narrow rule ahead of the wide one")
			}
			if _, err := runVerifyOutput("--ci"); err == nil {
				t.Error("verify --ci passes while the rule has no effect")
			}
			for range 2 {
				mustRun(t, runApply, "--no-review")
				if !counts() {
					t.Errorf("the rule still has no effect:\n%s", readFile(t, file))
				}
				passesEveryVerify(t)
			}
		})
	}
}

func TestPermissions_DeclaredRulesOfAToolGoBehindAWeakerRuleForAllTools(t *testing.T) {
	deny := map[string]any{"npm publish*": "deny"}
	for name, c := range map[string]struct {
		declared, users map[string]any
		all             any
		last            string
	}{
		"allow":                               {deny, nil, "allow", "bash"},
		"allow, as a section":                 {deny, nil, map[string]any{"*": "allow"}, "bash"},
		"a deny in it":                        {deny, nil, map[string]any{"*": "allow", "*prod*": "deny"}, "*"},
		"just as strict":                      {deny, nil, "deny", "*"},
		"ask":                                 {deny, nil, "ask", "bash"},
		"ask, and a declared allow":           {map[string]any{"npm publish*": "deny", "go test*": "allow"}, nil, "ask", "*"},
		"ask, and an allow of the user":       {deny, map[string]any{"npm test*": "allow"}, "ask", "*"},
		"ask in a section, and another allow": {deny, map[string]any{"npm test*": "allow"}, map[string]any{"*": "ask"}, "*"},
		"ask with any letter in it":           {deny, map[string]any{"npm test*": "allow"}, map[string]any{"*": "allow", "npm te?t*": "ask"}, "*"},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			declareForOpenCode(t, project, map[string]any{"bash": c.declared})
			mustRun(t, runApply, "--no-review")
			file := filepath.Join(project, "opencode.json")
			order, doc := fileutil.ReadKeyOrder([]byte(readFile(t, file))), jsonObject(t, file)
			maps.Copy(object(doc, "permission", "bash"), c.users)
			object(doc, "permission")["*"] = c.all
			sections := order.Child("permission")
			sections.Insert(len(sections.Keys()), "*")
			text, err := order.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, file, string(text))
			var first string
			for n := range 2 {
				mustRun(t, runApply, "--no-review")
				body := readFile(t, file)
				if n == 0 {
					first = body
				}
				keys := slices.DeleteFunc(fileutil.ReadKeyOrder([]byte(body)).Child("permission").Keys(), func(key string) bool { return key != "*" && key != "bash" })
				if keys[len(keys)-1] != c.last || body != first {
					t.Errorf("apply %d: order %v, want %s last and nothing changed by the second one\n%s", n+1, keys, c.last, body)
				}
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_ADeclaredRuleStaysAheadOfOneThatIsJustAsStrict(t *testing.T) {
	project := setUpTDD(t)
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"npm publish*": "deny"}})
	mustRun(t, runApply, "--no-review")
	file := filepath.Join(project, "opencode.json")
	writeUserFile(t, file, strings.Replace(readFile(t, file), `"npm publish*": "deny"`, `"ls *": "ask", "npm publish*": "deny", "npm *": "deny"`, 1))
	order := func() []string {
		return fileutil.ReadKeyOrder([]byte(readFile(t, file))).Child("permission").Child("bash").Keys()
	}
	before := order()
	mustRun(t, runApply, "--no-review")
	if after := order(); !slices.Contains(before, "npm *") || !slices.Equal(before, after) {
		t.Errorf("a rule moved without need:\n%v\n%v", before, after)
	}
}

func TestPermissions_ADeclaredDenyCountsTheSameInAnOldAndANewProject(t *testing.T) {
	for name, declared := range map[string]map[string]any{
		"part of a command":        {"bash": map[string]any{"*prod*": "deny"}},
		"middle of a command":      {"bash": map[string]any{"git * origin*": "deny", "git status": "allow"}},
		"after an allow":           {"bash": map[string]any{"*": "allow", "*prod*": "deny"}},
		"in every section":         {"*": map[string]any{"*prod*": "deny"}},
		"under the new name bash":  {"shell": "deny"},
		"both names, one a word":   {"bash": map[string]any{"git *": "ask", "rm *": "deny", "git push *": "ask"}, "shell": "allow"},
		"the new name, a section":  {"shell": map[string]any{"git * origin*": "deny"}},
		"an allow for one command": {"bash": map[string]any{"sudo rm x*": "allow"}},
	} {
		t.Run(name, func(t *testing.T) {
			rules := func(existing bool) string {
				newMachineWithEveryTool(t)
				project := t.TempDir()
				t.Chdir(project)
				if err := RunInit([]string{"--methodology=tdd", everyTool, "--json"}, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				if existing {
					mustRun(t, runApply, "--no-review")
				}
				editProjectConfig(t, project, func(cfg map[string]any) {
					object(cfg, "components")["settings"] = map[string]any{"enabled": true}
					object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"permission": declared}
				})
				mustRun(t, runApply, "--no-review")
				passesEveryVerify(t)
				path := filepath.Join(project, "opencode.json")
				settled := readFile(t, path)
				if mustRun(t, runApply, "--no-review"); readFile(t, path) != settled {
					t.Errorf("a second apply changes\n%s\nto\n%s", settled, readFile(t, path))
				}
				return openCodeEffects(t, path)
			}
			first, later := rules(false), rules(true)
			if first != later || !strings.Contains(later, "deny") && !strings.Contains(later, "sudo rm x: allow") {
				t.Errorf("a new project:\n%s\none that SquadAI set up before:\n%s", first, later)
			}
		})
	}
}

// openCodeEffects lists what the rules at path say to some commands. OpenCode
// applies the last match, and version 2 reads bash as shell.
func openCodeEffects(t *testing.T, path string) string {
	t.Helper()
	order, rules := fileutil.ReadKeyOrder([]byte(readFile(t, path))).Child("permission"), object(jsonObject(t, path), "permission")
	var out strings.Builder
	for _, tool := range []string{"bash", "shell"} {
		for _, command := range []string{"ls", "ls prod", "sudo rm prod", "sudo rm x", "git push -f origin", "git push --force prod", "dd if=x", "rm x"} {
			effect := "none"
			for _, name := range order.Keys() {
				if name != "*" && name != tool && (tool != "shell" || name != "bash") {
					continue
				}
				if word, isWord := rules[name].(string); isWord {
					effect = word
				}
				for _, glob := range order.Child(name).Keys() {
					if permissions.Covers(glob, command) {
						effect = fmt.Sprint(object(rules, name)[glob])
					}
				}
			}
			fmt.Fprintf(&out, "%s %s: %s\n", tool, command, effect)
		}
	}
	return out.String()
}

func TestPermissions_AnAskOfTheUserStaysAfterOneOfSquadAIGaveWay(t *testing.T) {
	project := setUpTDD(t)
	editProjectConfig(t, project, func(cfg map[string]any) {
		object(cfg, "components")["settings"] = map[string]any{"enabled": true}
		object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"permission": map[string]any{"bash": map[string]any{"*": "deny"}}}
	})
	mustRun(t, runApply, "--no-review")
	path := filepath.Join(project, "opencode.json")
	writeUserFile(t, path, strings.Replace(readFile(t, path), `"*": "deny"`, `"*": "deny", "sudo rm*": "ask"`, 1))
	mustRun(t, runApply, "--no-review")
	if bash := object(jsonObject(t, path), "permission")["bash"].(map[string]any); bash["sudo rm*"] != "ask" {
		t.Errorf("the rule of the user is gone: %v", bash)
	}
	passesEveryVerify(t)
}

func declareForOpenCode(t *testing.T, project string, permission map[string]any) {
	t.Helper()
	editProjectConfig(t, project, func(cfg map[string]any) {
		object(cfg, "components")["settings"] = map[string]any{"enabled": true}
		object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"permission": permission}
	})
}

func TestPermissions_EveryDeclaredDenyCountsInAProjectOfAnOlderVersion(t *testing.T) {
	for _, version := range olderProjects {
		t.Run(version, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := projectFrom(t, version)
			t.Chdir(project)
			path := filepath.Join(project, "opencode.json")
			for _, glob := range []string{"git * origin*", "sudo *", "git * origin*", "sudo *"} {
				declareForOpenCode(t, project, map[string]any{"bash": map[string]any{glob: "deny"}})
				mustRun(t, runApply, "--no-review")
				passesEveryVerify(t)
				if effects := openCodeEffects(t, path); strings.Contains(effects, "sudo rm x: deny") != (glob == "sudo *") {
					t.Errorf("with a deny for %q:\n%s", glob, effects)
				}
			}
			mustRun(t, runRemove, "--force")
			if body, err := os.ReadFile(path); err == nil && strings.Contains(string(body), "permission") {
				t.Errorf("remove left rules of SquadAI:\n%s", body)
			}
		})
	}
}

func TestPermissions_SwitchedOff_ADeclaredDenyKeepsTheOtherAsks(t *testing.T) {
	project := setUpTDD(t)
	editProjectConfig(t, project, func(cfg map[string]any) {
		object(cfg, "components")["permissions"] = map[string]any{"enabled": false}
	})
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"*prod*": "deny"}})
	mustRun(t, runApply, "--no-review")
	effects := openCodeEffects(t, filepath.Join(project, "opencode.json"))
	for _, want := range []string{"bash sudo rm x: ask", "bash sudo rm prod: deny"} {
		if !strings.Contains(effects, want) {
			t.Errorf("want %q in\n%s", want, effects)
		}
	}
}

func TestRemove_WithADeclaredDenyThatWasNeverApplied_LeavesNoRule(t *testing.T) {
	for _, flags := range [][]string{{"--force"}, {"--force", "--agent=opencode"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			project := setUpTDD(t)
			declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"*prod*": "deny", "dd *": "deny"}})
			mustRun(t, runRemove, flags...)
			if body, err := os.ReadFile(filepath.Join(project, "opencode.json")); err == nil && strings.Contains(string(body), "permission") {
				t.Errorf("remove left rules of SquadAI:\n%s", body)
			}
		})
	}
}

func TestPermissions_ADenyOfTheUserStaysWhenTheSetupAddsTheOtherName(t *testing.T) {
	for name, declared := range map[string][2]map[string]any{
		"a rule": {{"bash": map[string]any{"git *": "allow"}}, {"bash": map[string]any{"git *": "allow"}, "shell": map[string]any{"git *": "allow"}}},
		"a word": {{"bash": "allow"}, {"bash": "allow", "shell": "allow"}},
		"the same deny under both": {
			{"bash": map[string]any{"git *": "allow", "*prod*": "deny"}},
			{"bash": map[string]any{"git *": "allow", "*prod*": "deny"}, "shell": map[string]any{"git *": "allow", "*prod*": "deny"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			path := filepath.Join(project, "opencode.json")
			declareForOpenCode(t, project, declared[0])
			mustRun(t, runApply, "--no-review")
			editJSONRules(t, path, "git push*", "deny")
			declareForOpenCode(t, project, declared[1])
			mustRun(t, runApply, "--no-review")
			effects := openCodeEffects(t, path)
			for _, want := range []string{"bash git push -f origin: deny", "shell git push -f origin: deny", "shell sudo rm x: ask"} {
				if !strings.Contains(effects, want) {
					t.Errorf("want %q in\n%s", want, effects)
				}
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_AWordOfTheUserHoldsAgainstTheOtherNameOfItsTool(t *testing.T) {
	for _, names := range [][2]string{{"bash", "shell"}, {"edit", "write"}, {"edit", "patch"}, {"apply_patch", "edit"}, {"write", "edit"}, {"patch", "write"}, {"task", "subagent"}, {"subagent", "task"}} {
		for _, users := range []string{"deny", "ask"} {
			t.Run(names[0]+" "+users+", then "+names[1], func(t *testing.T) {
				project := setUpTDD(t)
				file := filepath.Join(project, "opencode.json")
				declareForOpenCode(t, project, map[string]any{"codesearch": "ask"})
				mustRun(t, runApply, "--no-review")
				order, doc := fileutil.ReadKeyOrder([]byte(readFile(t, file))), jsonObject(t, file)
				object(doc, "permission")[names[0]] = users
				order.Child("permission").Remove(names[0])
				order.Child("permission").Insert(0, names[0])
				text, err := order.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				writeUserFile(t, file, string(text))
				mustRun(t, runApply, "--no-review")
				declareForOpenCode(t, project, map[string]any{"codesearch": "ask", names[1]: map[string]any{"x*": "allow"}})
				var out bytes.Buffer
				err = runApply([]string{"--no-review"}, &out)
				keys := fileutil.ReadKeyOrder([]byte(readFile(t, file))).Child("permission").Keys()
				if slices.Index(keys, names[1]) > slices.Index(keys, names[0]) {
					t.Errorf("the allow of the setup counts over the rule of the user (%v): %v\n%s", err, keys, out.String())
				}
			})
		}
	}
}

func TestPermissions_ADenyInASectionHoldsAgainstTheOtherNameOfItsTool(t *testing.T) {
	for _, names := range [][2]string{{"bash", "shell"}, {"edit", "write"}, {"edit", "patch"}, {"apply_patch", "edit"}, {"subagent", "task"}} {
		t.Run(names[0]+", then "+names[1], func(t *testing.T) {
			project := setUpTDD(t)
			file := filepath.Join(project, "opencode.json")
			first, second := map[string]any{names[0]: map[string]any{"src*": "allow"}}, map[string]any{"docs*": "allow"}
			declareForOpenCode(t, project, first)
			mustRun(t, runApply, "--no-review")
			addRules(t, file, map[string]any{names[0]: map[string]any{"docs/secret*": "deny"}})
			first[names[1]] = second
			declareForOpenCode(t, project, first)
			mustRun(t, runApply, "--no-review")
			order := fileutil.ReadKeyOrder([]byte(readFile(t, file))).Child("permission")
			keys := order.Keys()
			if at := slices.Index(keys, names[1]); at < 0 || at > slices.Index(keys, names[0]) || !slices.Contains(order.Child(names[0]).Keys(), "docs/secret*") {
				t.Errorf("the allow of the setup counts over the deny of the user: %v\n%s", keys, readFile(t, file))
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_AnOldRuleThatLetsMoreThroughIsNamed(t *testing.T) {
	for effect, named := range map[string]bool{"allow": true, "ask": true, "deny": false} {
		t.Run(effect, func(t *testing.T) {
			project := setUpTDD(t)
			declare := func(rules map[string]any) {
				editProjectConfig(t, project, func(cfg map[string]any) {
					object(cfg, "components")["settings"] = map[string]any{"enabled": true}
					object(cfg, "adapters", "opencode")["settings"] = map[string]any{"agent": map[string]any{"build": map[string]any{"permission": rules}}}
				})
			}
			declare(map[string]any{"edit": map[string]any{"*": "allow", "src/**": effect}, "codesearch": "ask"})
			mustRun(t, runApply, "--no-review")
			asRecordedBy0_11(t, project, "opencode.json")
			declare(map[string]any{"edit": "deny"})
			out := runApplyOutput(t)
			if rule := object(jsonObject(t, "opencode.json"), "agent", "build", "permission", "edit")["src/**"]; rule != effect {
				t.Fatalf("precondition: a rule that may be the user's stays, got %v\n%s", rule, out)
			}
			if lines := linesWith(out, "opencode.json", "src/**", "cannot tell whether it is yours"); named != (len(lines) > 0) {
				t.Errorf("named = %v, want %v:\n%s", lines, named, out)
			}
			if strings.Contains(out, "codesearch") {
				t.Errorf("an ask for another tool is in nobody's way:\n%s", out)
			}
			if out := runApplyOutput(t); strings.Contains(out, "src/**") {
				t.Errorf("once is enough:\n%s", out)
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_TheNoteStartsWithTheRulesThatLetThrough(t *testing.T) {
	project := setUpTDD(t)
	declareForOpenCode(t, project, map[string]any{"edit": map[string]any{"zz*": "deny", "src/**": "allow"}})
	mustRun(t, runApply, "--no-review")
	asRecordedBy0_11(t, project, "opencode.json")
	mine := map[string]any{"a\x1b[31m\u202e\nb*": "allow"}
	for _, dir := range []string{"api", "build", "ci", "db", "docs"} {
		mine[dir+"/**"] = "ask"
	}
	addRules(t, "opencode.json", map[string]any{"edit": mine})
	declareForOpenCode(t, project, map[string]any{"edit": map[string]any{"zz*": "deny"}})
	out := runApplyOutput(t)
	notes := linesWith(out, "opencode.json keeps", "cannot tell whether it is yours")
	if len(notes) == 0 || !strings.Contains(notes[0], "permission.edit.src/**") || !strings.Contains(notes[0], "and 2 more") {
		t.Errorf("the allow is not in the note: %q\n%s", notes, out)
	}
	if strings.Contains(out, "\x1b[31m") || strings.Contains(out, "\u202e") || !strings.Contains(out, "permission.edit.a") {
		t.Errorf("a name in the note can change what the terminal shows: %q", notes)
	}
}

func TestPermissions_TheNoteStartsWithTheRulesThatLetThroughAlsoLater(t *testing.T) {
	project := setUpTDD(t)
	rules := map[string]any{"zz*": "deny", "src/**": "allow"}
	for _, dir := range []string{"api", "build", "ci", "db", "docs"} {
		rules[dir+"/**"] = "ask"
	}
	declareForOpenCode(t, project, map[string]any{"edit": rules})
	mustRun(t, runApply, "--no-review")
	asRecordedBy0_11(t, project, "opencode.json")
	mustRun(t, runApply, "--no-review")
	declareForOpenCode(t, project, map[string]any{"edit": map[string]any{"zz*": "deny"}})
	out := runApplyOutput(t)
	if notes := linesWith(out, "opencode.json keeps permission.edit.src/**", "and 1 more", "cannot tell whether it is yours"); len(notes) == 0 {
		t.Errorf("the allow is not the first in the note:\n%s", out)
	}
}

func TestSettings_ANameInTheNoteCannotChangeHowTheLineLooks(t *testing.T) {
	project := setUpTDD(t)
	addRules(t, "opencode.json", map[string]any{"edit": map[string]any{"a\u202e\u2028b*": "deny"}})
	declareForOpenCode(t, project, map[string]any{"edit": map[string]any{"a\u202e\u2028b*": "ask"}})
	var out bytes.Buffer
	_ = runApply([]string{"--no-review"}, &out)
	if notes := linesWith(out.String(), "keeps your own permission.edit.a"); len(notes) == 0 || strings.ContainsAny(out.String(), "\u202e\u2028") {
		t.Errorf("notes = %q\n%q", notes, out.String())
	}
}

func TestPermissions_ADeclaredDenyCountsAfterABroadAllowOfTheUser(t *testing.T) {
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"zip *": "ask"}})
	mustRun(t, runApply, "--no-review")
	editJSONRules(t, path, "sudo *", "allow")
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"zip *": "ask", "*prod*": "deny"}})
	mustRun(t, runApply, "--no-review")
	if effects := openCodeEffects(t, path); !strings.Contains(effects, "bash sudo rm prod: deny") {
		t.Errorf("the declared deny does not count:\n%s", effects)
	}
	passesEveryVerify(t)
}

func TestPermissions_AFirstDeclaredRuleForAnotherToolIsNoConflict(t *testing.T) {
	for name, tt := range map[string]struct {
		mine, declared map[string]any
		conflict       bool
	}{
		"another tool":          {map[string]any{"bash": map[string]any{"make *": "deny"}}, map[string]any{"webfetch": "ask"}, false},
		"every tool of mine":    {map[string]any{"*": "deny"}, map[string]any{"webfetch": "ask"}, true},
		"every tool of theirs":  {map[string]any{"bash": map[string]any{"make *": "deny"}}, map[string]any{"*": "allow"}, true},
		"the other name for it": {map[string]any{"bash": map[string]any{"make *": "deny"}}, map[string]any{"shell": "allow"}, true},
		"write for edit":        {map[string]any{"edit": "deny"}, map[string]any{"write": map[string]any{"docs/*": "allow"}}, true},
		"edit for patch":        {map[string]any{"patch": "deny"}, map[string]any{"edit": map[string]any{"docs/*": "allow"}}, true},
		"subagent for task":     {map[string]any{"task": "deny"}, map[string]any{"subagent": map[string]any{"gen*": "allow"}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			path := filepath.Join(project, "opencode.json")
			addRules(t, path, tt.mine)
			declareForOpenCode(t, project, tt.declared)
			err := runApply([]string{"--no-review"}, &bytes.Buffer{})
			if tt.conflict {
				if err == nil {
					t.Error("apply did not ask about the rules of the user")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			rules := object(jsonObject(t, path), "permission")
			if rules["webfetch"] != "ask" || object(rules, "bash")["make *"] != "deny" {
				t.Errorf("rules = %v", rules)
			}
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_ARuleForOneToolIsNoConsentForAnother(t *testing.T) {
	type rules = map[string]any
	for name, before := range map[string]func(t *testing.T, project, path string){
		"a rule of the user": func(t *testing.T, _, path string) { addRules(t, path, rules{"bash": rules{"ls*": "ask"}}) },
		"a dropped rule after an upgrade": func(t *testing.T, project, _ string) {
			declareForOpenCode(t, project, rules{"bash": rules{"ls*": "ask"}})
			mustRun(t, runApply, "--no-review")
			asRecordedBy0_11(t, project, "opencode.json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			path := filepath.Join(project, "opencode.json")
			mustRun(t, runApply, "--no-review")
			before(t, project, path)
			declareForOpenCode(t, project, rules{"webfetch": "ask"})
			mustRun(t, runApply, "--no-review")
			declareForOpenCode(t, project, rules{"webfetch": "ask", "bash": rules{"*": "deny"}})
			if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
				t.Errorf("apply did not say that an ask stands against the new deny:\n%s", openCodeEffects(t, path))
			}
		})
	}
}

func TestPermissions_AConsentLeavesNoAskOut(t *testing.T) {
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	writeUserFile(t, path, `{"permission": {"bash": {"git *": "deny"}}}`)
	mustRun(t, runApply, "--no-review")
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"git *": "allow"}})
	mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
	if effects := openCodeEffects(t, path); !strings.Contains(effects, "bash git push -f origin: ask") {
		t.Errorf("the asks of SquadAI are missing:\n%s", effects)
	}
	passesEveryVerify(t)
}

func TestPermissions_ALaterAllowDoesNotLiftAnAskOfTheUser(t *testing.T) {
	type rules = map[string]any
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	writeUserFile(t, path, `{"permission": {"bash": {"*": "allow", "ls*": "ask", "cat *": "allow"}}}`)
	declareForOpenCode(t, project, rules{"bash": rules{"*": "allow", "cat *": "allow"}})
	mustRun(t, runApply, "--no-review")
	declareForOpenCode(t, project, rules{"bash": rules{"*": "allow", "cat *": "allow", "ls prod*": "allow"}})
	mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
	if effects := openCodeEffects(t, path); !strings.Contains(effects, "bash ls prod: ask") {
		t.Errorf("the ask of the user is lifted:\n%s", effects)
	}
	passesEveryVerify(t)
}

func TestPermissions_AsksWhenASectionThatGrowsLiftsADenyOfTheUser(t *testing.T) {
	type rules = map[string]any
	for _, effect := range []string{"allow", "ask"} {
		t.Run(effect, func(t *testing.T) {
			project := setUpTDD(t)
			path := filepath.Join(project, "opencode.json")
			declareForOpenCode(t, project, rules{"bash": rules{"git *": "allow"}, "shell": rules{"ls *": "allow"}})
			mustRun(t, runApply, "--no-review")
			editJSONRules(t, path, "zip*", "deny")
			mustRun(t, runApply, "--no-review")
			before := readFile(t, path)
			declareForOpenCode(t, project, rules{"bash": rules{"git *": "allow"}, "shell": rules{"ls *": "allow", "zip *": effect}})
			if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil || readFile(t, path) != before {
				t.Errorf("err = %v, want a stop because the deny of the user would lose:\n%s", err, readFile(t, path))
			}
			mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
			mustRun(t, runApply, "--no-review")
			passesEveryVerify(t)
			if got := object(jsonObject(t, path), "permission"); object(got, "bash")["zip*"] != "deny" || object(got, "shell")["zip *"] != effect {
				t.Errorf("after the consent the rules are %v", got)
			}
		})
	}
}

func TestPermissions_AsksWhenARoleWouldLoseADenyOfTheUser(t *testing.T) {
	type rules = map[string]any
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	declare := func(shell rules) {
		editProjectConfig(t, project, func(cfg map[string]any) {
			object(cfg, "components")["settings"] = rules{"enabled": true}
			object(object(cfg, "adapters"), "opencode")["settings"] = rules{"agent": rules{"build": rules{"permission": rules{"bash": rules{"git *": "allow"}, "shell": shell}}}}
		})
	}
	declare(rules{"ls *": "allow"})
	mustRun(t, runApply, "--no-review")
	writeUserFile(t, path, strings.Replace(readFile(t, path), `"git *": "allow"`, `"git *": "allow", "zip*": "deny"`, 1))
	mustRun(t, runApply, "--no-review")
	before := readFile(t, path)
	declare(rules{"ls *": "allow", "zip *": "allow"})
	if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil || readFile(t, path) != before {
		t.Errorf("err = %v, want a stop because the deny of the user would lose:\n%s", err, readFile(t, path))
	}
	mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
	mustRun(t, runApply, "--no-review")
	passesEveryVerify(t)
}

func TestPermissions_ASectionThatWouldLoseAnAskIsNotPutFirst(t *testing.T) {
	type rules = map[string]any
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	declareForOpenCode(t, project, rules{"bash": rules{"ls*": "allow"}})
	mustRun(t, runApply, "--no-review")
	editJSONRules(t, path, "zip*", "deny")
	declareForOpenCode(t, project, rules{"bash": rules{"ls*": "allow"}, "shell": "ask"})
	if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
		t.Errorf("apply did not ask, although no order keeps both the declared ask and the deny of the user:\n%s", openCodeEffects(t, path))
	}
	mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
	if effects := openCodeEffects(t, path); !strings.Contains(effects, "shell ls: ask") {
		t.Errorf("the declared ask does not count:\n%s", effects)
	}
	passesEveryVerify(t)
}

// addRules adds rules to the OpenCode file at path. Sections and rules sort by name.
func addRules(t *testing.T, path string, rules map[string]any) {
	t.Helper()
	doc := jsonObject(t, path)
	for section, rule := range rules {
		if globs, isMap := rule.(map[string]any); isMap {
			maps.Copy(object(object(doc, "permission"), section), globs)
		} else {
			object(doc, "permission")[section] = rule
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))
}

func TestPermissions_RulesDeclaredOneAfterTheOtherCountAsInANewProject(t *testing.T) {
	type rules = map[string]any
	for name, tt := range map[string]struct {
		mine  rules
		steps []rules
	}{
		"a deny after an allow":  {nil, []rules{{"bash": rules{"ls*": "allow"}}, {"bash": rules{"ls*": "allow", "*prod*": "deny"}}}},
		"both names after shell": {nil, []rules{{"shell": "ask"}, {"bash": rules{"*prod*": "ask", "sudo *": "deny", "*": "allow"}, "shell": "deny"}}},
		"an ask after its deny": {rules{"bash": rules{"zip *": "allow", "* origin": "allow"}}, []rules{
			{"bash": rules{"git push *": "ask"}},
			{"bash": rules{"git push *": "deny", "*prod*": "deny", "git *": "ask"}},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			effects := func(steps ...rules) string {
				project := setUpTDD(t)
				path := filepath.Join(project, "opencode.json")
				for i, declared := range steps {
					declareForOpenCode(t, project, declared)
					mustRun(t, runApply, "--no-review")
					if i == 0 && len(steps) > 1 && tt.mine != nil {
						addRules(t, path, tt.mine)
					}
				}
				passesEveryVerify(t)
				return openCodeEffects(t, path)
			}
			first, later := effects(tt.steps[len(tt.steps)-1]), effects(tt.steps...)
			if tt.mine != nil {
				for _, want := range []string{"bash git push -f origin: deny", "shell git push --force prod: deny"} {
					if !strings.Contains(later, want) {
						t.Errorf("want %q in\n%s", want, later)
					}
				}
			} else if first != later {
				t.Errorf("a new project:\n%s\none that had other rules before:\n%s", first, later)
			}
		})
	}
}

// editJSONRules adds a rule for bash behind the others in the OpenCode file at path.
func editJSONRules(t *testing.T, path, glob, effect string) {
	t.Helper()
	order, doc := fileutil.ReadKeyOrder([]byte(readFile(t, path))), jsonObject(t, path)
	bash := object(object(doc, "permission"), "bash")
	bash[glob] = effect
	at := order.Child("permission").Child("bash")
	at.Insert(len(at.Keys()), glob)
	text, err := order.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(text))
}
