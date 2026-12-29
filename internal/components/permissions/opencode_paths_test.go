package permissions

import (
	"encoding/json"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/adapters/vscode"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// OpenCode compares a pattern with the path relative to the project.
var (
	secretFiles = []string{".env", ".env.local", "a/.env", "a/b/.env.local", "secrets/key.txt", "a/secrets/key.txt", "secrets/a/b",
		".aws/credentials", "a/.aws/credentials", ".ssh/id_x", "a/.ssh/id_x", "../b/.env"}
	plainFiles = []string{"ok.txt", "src/app.environment.ts", "mysecrets/x", "src/secrets.ts", ".aws/config", ".ssh/config"}
)

const oldEnv = "./.env*"

// oldRead is how versions up to 0.11.2 write the section when it holds nothing else.
const oldRead = `"**/.aws/credentials":"deny","**/.ssh/id_*":"deny","**/secrets/**":"deny","./.env*":"deny"`

const oldBash = `"dd if=*":"ask","git push --force*":"ask","git push -f*":"ask","git rebase*":"ask","rm -rf /*":"ask","rm -rf ~*":"ask","sudo rm*":"ask"`

// oldOverlay is what versions up to 0.11.2 merge into the permission key.
func oldOverlay() map[string]any {
	rules := map[string]any{}
	for _, glob := range denyPaths {
		setRule(rules, []string{"read", glob}, "deny")
	}
	for _, glob := range confirmCommands {
		setRule(rules, []string{"bash", glob}, "ask")
	}
	return rules
}

type openCodeProject struct {
	t        *testing.T
	dir      string
	declared map[string]domain.AdapterConfig
}

func (p openCodeProject) path() string { return filepath.Join(p.dir, "opencode.json") }

func (p openCodeProject) read() string {
	p.t.Helper()
	data, err := os.ReadFile(p.path())
	if err != nil {
		p.t.Fatal(err)
	}
	return string(data)
}

// olderProject is one that an older version applied to. claimed is what its record names under
// "permission", nil for the versions before 0.11.0, which name only the key.
func olderProject(t *testing.T, file string, claimed [][]string) openCodeProject {
	t.Helper()
	p := openCodeProject{t: t, dir: t.TempDir()}
	if err := os.WriteFile(p.path(), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := managed.WriteManagedKeys(p.dir, "opencode.json", []string{metaKey, "permission"}); err != nil {
		t.Fatal(err)
	}
	if claimed != nil {
		if err := managed.AddManagedPaths(p.dir, "opencode.json", "permission", claimed); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p openCodeProject) plan() (*Installer, domain.PlannedAction) {
	p.t.Helper()
	inst := New()
	inst.Declared(p.declared)
	actions, err := inst.Plan(opencode.New(), "", p.dir)
	if err != nil || len(actions) != 1 {
		p.t.Fatalf("plan: %v, %v", actions, err)
	}
	actions[0].ProjectDir = p.dir
	return inst, actions[0]
}

// apply applies until nothing is left to do, which has to be the case at once.
func (p openCodeProject) apply() string {
	p.t.Helper()
	inst, action := p.plan()
	if err := inst.Apply(action); err != nil {
		p.t.Fatal(err)
	}
	if _, again := p.plan(); again.Action != domain.ActionSkip {
		p.t.Fatalf("a second apply has something to do: %s %s\n%s", again.Action, again.Description, p.read())
	}
	results, err := New().Verify(opencode.New(), "", p.dir)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, r := range results {
		if !r.Passed {
			p.t.Fatalf("verify after apply: %+v\n%s", r, p.read())
		}
	}
	return p.read()
}

func (p openCodeProject) removed() map[string]any {
	p.t.Helper()
	stale, _, err := managed.InspectStale(p.dir, p.path())
	if err != nil {
		p.t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(stale.Stripped, &out); err != nil {
		p.t.Fatal(err)
	}
	return out
}

func decoded(t *testing.T, text string) (out map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantAnswers(t *testing.T, data string, files []string, want string) {
	t.Helper()
	for _, version := range []int{1, 2} {
		for _, file := range files {
			if got := openCodeEffect(rulesOf(t, []byte(data), version), version, "read", file); got != want {
				t.Errorf("version %d answers read %s with %s, want %s\n%s", version, file, got, want, data)
			}
		}
	}
}

func TestInstaller_AC_1_AC_2_ANewSetupKeepsOpenCodeFromSecretFiles(t *testing.T) {
	for _, seed := range []string{`{}`, `{"permission":"allow"}`, `{"permission":{"*":"allow","read":{"*":"allow","src/*":"allow"}}}`} {
		data := string(applyOpenCode(t, seed))
		wantAnswers(t, data, secretFiles, "deny")
		wantAnswers(t, data, plainFiles, "allow")
	}
}

func TestInstaller_C_2_AddsNoAllowRule(t *testing.T) {
	for _, r := range writtenRules(t, applyOpenCode(t, `{}`)) {
		if r.effect == "allow" {
			t.Errorf("%s %q is allowed", r.action, r.pattern)
		}
	}
}

func TestInstaller_AC_3_AC_5_AnOlderSetupGetsTheNewRules(t *testing.T) {
	for name, tc := range map[string]struct{ users, old string }{
		"nothing of the user": {`{}`, `{"permission":{"bash":{` + oldBash + `},"read":{` + oldRead + `}}}`},
		"rules of the user": {
			`{"theme":"x","permission":{"edit":"ask","read":{"*":"allow",".env.example":"allow"}}}`,
			`{"theme":"x","permission":{"edit":"ask","read":{"*":"allow",` + oldRead + `,".env.example":"allow"},"bash":{` + oldBash + `}}}`,
		},
	} {
		for record, claimed := range map[string][][]string{"record of the key": nil, "record of each rule": addedPaths(nil, oldOverlay())} {
			t.Run(name+", "+record, func(t *testing.T) {
				p := olderProject(t, strings.Replace(tc.old, "{", `{"_squadai_permissions":"managed",`, 1), claimed)
				if got := p.removed(); !reflect.DeepEqual(got, decoded(t, tc.users)) {
					t.Errorf("remove without an apply first leaves %v, want %s", got, tc.users)
				}
				if _, action := p.plan(); action.Action != domain.ActionUpdate {
					t.Errorf("the plan is to %s, want an update", action.Action)
				}
				results, err := New().Verify(opencode.New(), "", p.dir)
				if err != nil {
					t.Fatal(err)
				}
				if said := results[0]; said.Passed || !strings.Contains(said.Message, "missing from") || !strings.Contains(said.Message, "takes out: permission read "+oldEnv) {
					t.Errorf("verify before the apply says %+v, want what is missing and what goes", said)
				}
				got := p.apply()
				wantAnswers(t, got, secretFiles, "deny")
				wantAnswers(t, got, plainFiles, "allow")
				if strings.Contains(got, oldEnv) {
					t.Errorf("the old pattern is still there\n%s", got)
				}
				if fresh := decoded(t, string(applyOpenCode(t, tc.users))); !reflect.DeepEqual(decoded(t, got), fresh) {
					t.Errorf("got %s\nwant what a new setup has: %v", got, fresh)
				}
				own, err := managed.OwnPaths(p.dir, "opencode.json", "permission", decoded(t, `{"read":{"./.env*":"deny"}}`))
				if err != nil {
					t.Fatal(err)
				}
				if isAmong(own, "read", oldEnv) {
					t.Error("the record still claims the old pattern, which the user can write now")
				}
				if got := p.removed(); !reflect.DeepEqual(got, decoded(t, tc.users)) {
					t.Errorf("remove leaves %v, want %s", got, tc.users)
				}
			})
		}
	}
}

func TestInstaller_AC_4_RulesOfTheUserStayInAnOlderSetup(t *testing.T) {
	others := addedPaths(nil, oldOverlay())
	without := func(globs ...string) [][]string {
		return slices.DeleteFunc(slices.Clone(others), func(path []string) bool { return slices.Contains(globs, path[1]) })
	}
	for name, tc := range map[string]struct {
		read           string // the section in the older file
		claimed        [][]string
		rule, effect   string // the user's, which has to stay
		resource, want string
	}{
		"an exception behind the rules":            {oldRead + `,".env.example":"allow"`, others, ".env.example", "allow", ".env.example", "allow"},
		"an exception ahead of the rules":          {`".env.example":"allow",` + oldRead, others, ".env.example", "allow", ".env.example", "allow"},
		"an exception, record of the key":          {`".env.example":"allow",` + oldRead, nil, ".env.example", "allow", ".env.example", "allow"},
		"an exception in every folder":             {`"*":"allow",` + oldRead + `,"*.env.example":"allow"`, others, "*.env.example", "allow", "a/.env.example", "allow"},
		"the files beside an exception":            {oldRead + `,".env.example":"allow"`, others, ".env.example", "allow", ".env.local", "deny"},
		"a stricter rule":                          {`"*":"deny",` + oldRead, others, "*", "deny", "ok.txt", "deny"},
		"a stricter rule behind the rules":         {oldRead + `,"*":"deny"`, others, "*", "deny", ".env", "deny"},
		"the old pattern as an ask":                {`"**/.aws/credentials":"deny","**/.ssh/id_*":"deny","**/secrets/**":"deny","./.env*":"ask"`, others, oldEnv, "ask", ".env", "deny"},
		"the old pattern as an ask, record of key": {`"**/.aws/credentials":"deny","**/.ssh/id_*":"deny","**/secrets/**":"deny","./.env*":"ask"`, nil, oldEnv, "ask", ".env", "deny"},
		"the old pattern from the user":            {oldRead, without(oldEnv), oldEnv, "deny", ".env", "deny"},
		"another pattern as an allow":              {`"**/.aws/credentials":"deny","**/.ssh/id_*":"deny","**/secrets/**":"allow","./.env*":"deny"`, others, "**/secrets/**", "allow", "a/secrets/x", "allow"},
		"another pattern as an ask":                {`"**/.aws/credentials":"ask","**/.ssh/id_*":"deny","**/secrets/**":"deny","./.env*":"deny"`, others, "**/.aws/credentials", "ask", "a/.aws/credentials", "ask"},
	} {
		t.Run(name, func(t *testing.T) {
			p := olderProject(t, `{"_squadai_permissions":"managed","permission":{"read":{`+tc.read+`},"bash":{`+oldBash+`}}}`, tc.claimed)
			got := p.apply()
			permission, _ := decoded(t, got)["permission"].(map[string]any)
			if is := valueIn(permission, []string{"read", tc.rule}); is != tc.effect {
				t.Errorf("read %q is %v, want the user's %s\n%s", tc.rule, is, tc.effect, got)
			}
			wantAnswers(t, got, []string{tc.resource}, tc.want)
			left, _ := p.removed()["permission"].(map[string]any)
			if is := valueIn(left, []string{"read", tc.rule}); is != tc.effect {
				t.Errorf("after remove, read %q is %v, want the user's %s", tc.rule, is, tc.effect)
			}
		})
	}
}

func TestInstaller_AC_4_RemoveKeepsTheUsersRulesAfterAVersionWithoutARecordOfRules(t *testing.T) {
	const mine = `".env*":"deny","**/.env*":"deny","secrets/**":"deny",".aws/credentials":"deny",".ssh/id_*":"deny","*.pem":"deny"`
	want := decoded(t, `{"permission":{"read":{`+mine+`}}}`)
	for name, read := range map[string]string{"below": oldRead + "," + mine, "above": mine + "," + oldRead} {
		for _, applies := range []bool{false, true} {
			p := olderProject(t, `{"`+metaKey+`":"managed","permission":{"bash":{`+oldBash+`},"read":{`+read+`}}}`, nil)
			if applies {
				p.apply()
			}
			if got := p.removed(); !reflect.DeepEqual(got, want) {
				t.Errorf("%s, apply first %v: remove leaves\n%v\nwant\n%v", name, applies, got, want)
			}
		}
	}
}

func TestInstaller_AC_4_ARuleTwiceOnRecordIsNoProblem(t *testing.T) {
	p := olderProject(t, `{"`+metaKey+`":"managed","permission":{"read":{"./.env*":"deny"}}}`, [][]string{{"read", oldEnv}})
	record := filepath.Join(p.dir, ".squadai", "managed.json")
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	paths := doc["managed_files"].(map[string]any)["opencode.json"].(map[string]any)["managed_paths"].(map[string]any)
	paths["permission"] = append(paths["permission"].([]any), paths["permission"].([]any)...)
	if data, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, data, 0o644); err != nil {
		t.Fatal(err)
	}
	wantAnswers(t, p.apply(), secretFiles, "deny")
}

func TestInstaller_AC_6_SaysNothingAboutARuleThatAnOlderVersionWrote(t *testing.T) {
	p := olderProject(t, `{"permission":{"read":{`+oldRead+`}}}`, [][]string{{"read", oldEnv}})
	if said := SetByUser(p.dir, p.path(), domain.AgentOpenCode); len(said) > 0 {
		t.Errorf("SquadAI's own rule is reported as the user's: %+v", said)
	}
}

func TestInstaller_AC_6_SaysThatARuleWithADotAndASlashMatchesNoFile(t *testing.T) {
	const others = `"**/.aws/credentials":"deny","**/.ssh/id_*":"deny","**/secrets/**":"deny"`
	for name, tc := range map[string]struct{ read, better string }{
		"an exception":               {oldRead + `,"./.env.example":"allow"`, `".env.example"`},
		"an exception above":         {`"./.env.example":"allow",` + oldRead, `".env.example"`},
		"a deny":                     {oldRead + `,"./private/**":"deny"`, `"private/**"`},
		"SquadAI's own rule changed": {others + `,"./.env*":"allow"`, ""},
		"the twin of SquadAI's rule": {oldRead + `,"./secrets/**":"ask"`, ""},
		"everything":                 {oldRead + `,"./*":"allow"`, ""},
		"everything below":           {`"./**":"allow",` + oldRead, ""},
		"a folder with .env files":   {oldRead + `,"./src/*":"allow"`, ""},
		"a deny of a folder":         {oldRead + `,"./src/*":"deny"`, `"src/*"`},
		"nothing behind the slash":   {oldRead + `,"./":"allow"`, ""},
		"two of them":                {oldRead + `,"././x":"deny"`, ""},
		"other letters, one sign":    {oldRead + `,"./.EN?":"allow"`, ""},
		"other letters, the twin":    {oldRead + `,"./.ENV*":"allow"`, ""},
		"other letters, one file":    {oldRead + `,"./.ENV.example":"allow"`, `".ENV.example"`},
	} {
		t.Run(name, func(t *testing.T) {
			p := olderProject(t, `{"permission":{"read":{`+tc.read+`}}}`, [][]string{{"read", oldEnv}})
			p.apply()
			var said []string
			for _, r := range SetByUser(p.dir, p.path(), domain.AgentOpenCode) {
				said = append(said, r.Message)
			}
			all := strings.Join(said, "\n")
			if len(said) != 1 || !strings.Contains(all, "matches no file") || strings.Contains(all, "lets more through") {
				t.Errorf("got:\n%s", all)
			}
			if tc.better != "" && !strings.Contains(all, "Write it as "+tc.better) || tc.better == "" && strings.Contains(all, "Write it as") {
				t.Errorf("want the advice %q, got:\n%s", tc.better, all)
			}
			if _, again := p.plan(); !strings.Contains(again.Description, "matches no file") {
				t.Errorf("apply says: %s", again.Description)
			}
		})
	}
}

func TestInstaller_AC_4_AnOldPatternThatTheSetupAsksForStays(t *testing.T) {
	p := olderProject(t, `{"_squadai_permissions":"managed","permission":{"read":{`+oldRead+`},"bash":{`+oldBash+`}}}`, addedPaths(nil, oldOverlay()))
	p.declared = map[string]domain.AdapterConfig{"opencode": {Settings: map[string]any{"permission": map[string]any{"read": map[string]any{oldEnv: "deny"}}}}}
	inst, action := p.plan()
	if err := inst.Apply(action); err != nil {
		t.Fatal(err)
	}
	permission, _ := decoded(t, p.read())["permission"].(map[string]any)
	if valueIn(permission, []string{"read", oldEnv}) != "deny" || valueIn(permission, []string{"read", ".env*"}) != "deny" {
		t.Errorf("read = %v, want the rule of the setup and the new ones", permission["read"])
	}
}

func TestInstaller_C_1_AC_4_TheUpgradeNeverMakesOpenCodeLessStrict(t *testing.T) {
	strength := map[string]int{"allow": 0, "ask": 1, "deny": 2}
	effects := []string{"allow", "ask", "deny"}
	globs := []string{"*", "**/*", "a/*", "*.env*", "*.env.example", ".env.example", ".env*", "**/.env*", oldEnv, "./*", "secrets/**", "**/secrets/**", "*secrets*",
		"**/.aws/*", "*.aws/credentials", ".aws/credentials", "**/.ssh/*", "*/.ssh/id_*", "?env"}
	files := slices.Concat(secretFiles, plainFiles, []string{".env.example", "a/.env.example", "a/x"})
	overlay, _ := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	rng := rand.New(rand.NewSource(1))
	changed := 0
	for n := 0; n < 1500; n++ {
		section := func() string {
			if rng.Intn(4) == 0 {
				return `"` + effects[rng.Intn(3)] + `"`
			}
			var rules []string
			for _, i := range rng.Perm(len(globs))[:rng.Intn(5)] {
				rules = append(rules, `"`+globs[i]+`":"`+effects[rng.Intn(3)]+`"`)
			}
			return "{" + strings.Join(rules, ",") + "}"
		}
		var sections []string
		for _, name := range []string{"*", "read", "rea*", "edit"} {
			if rng.Intn(3) > 0 {
				sections = append(sections, `"`+name+`":`+section())
			}
		}
		rng.Shuffle(len(sections), func(i, j int) { sections[i], sections[j] = sections[j], sections[i] })
		seed := `{"permission":{` + strings.Join(sections, ",") + `}}`
		if rng.Intn(3) == 0 {
			seed = `{"tools":{"` + []string{"*", "read", "rea*"}[rng.Intn(3)] + `":` + []string{"true", "false"}[rng.Intn(2)] + `},` + seed[1:]
		}

		doc, order := decoded(t, seed), fileutil.ReadKeyOrder([]byte(seed))
		var tools toolSwitches
		if rng.Intn(2) == 0 { // or the user switched it after the older version
			tools = toolSwitches{switches(doc["tools"]), order.Child("tools").Keys()}
		}
		before, after := mergeOpenCodePermission(doc["permission"], oldOverlay(), order.Child("permission"), tools)
		claimed := addedPaths(before, after)
		doc["permission"], doc[metaKey] = after, metaValue
		if current, _ := after.(map[string]any); rng.Intn(4) == 0 {
			for _, path := range claimed {
				if rules, _ := current[path[0]].(map[string]any); rng.Intn(2) == 0 {
					delete(rules, path[1])
				}
			}
		}
		text, err := order.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if rng.Intn(3) == 0 {
			claimed = nil
		}
		p := olderProject(t, string(text), claimed)
		got := p.apply()

		users := func(r writtenRule) bool {
			wanted, _ := valueIn(overlay, []string{r.action, r.pattern}).(string)
			return r.action == "read" && wanted == "" && !slices.Contains(denyPaths, r.pattern) &&
				!slices.ContainsFunc(slices.Collect(maps.Keys(overlay["read"].(map[string]any))), func(glob string) bool { return Covers(r.pattern, glob) })
		}
		for _, version := range []int{1, 2} {
			old, now := rulesOf(t, text, version), rulesOf(t, []byte(got), version)
			for _, file := range files {
				was, is := openCodeEffect(old, version, "read", file), openCodeEffect(now, version, "read", file)
				if strength[is] < strength[was] {
					t.Fatalf("C-1: version %d answers read %s with %s, before with %s\nthe user's: %s\nbefore: %s\nafter: %s", version, file, is, was, seed, text, got)
				}
				if was != is {
					changed++
				}
				var last writtenRule
				for _, r := range old {
					if openCodeMatch(version, r.action, "read") && openCodeMatch(version, r.pattern, file) {
						last = r
					}
				}
				if users(last) && was != is {
					t.Fatalf("AC-4: version %d answers read %s with %s, and %q of the user said %s\nbefore: %s\nafter: %s", version, file, is, last.pattern, was, text, got)
				}
			}
		}
	}
	if changed == 0 {
		t.Error("the upgrade changed no answer, so this proves nothing")
	}
}

func TestInstaller_AC_7_OtherToolsKeepTheirRules(t *testing.T) {
	for _, tc := range []struct {
		adapter   domain.Adapter
		rel, want string
	}{
		{claude.New(), ".claude/settings.json", `{
  "_squadai_permissions": "managed",
  "permissions": {
    "ask": [
      "Bash(git push --force*)",
      "Bash(git push -f*)",
      "Bash(git rebase*)",
      "Bash(rm -rf /*)",
      "Bash(rm -rf ~*)",
      "Bash(sudo rm*)",
      "Bash(dd if=*)"
    ],
    "deny": [
      "Read(./.env*)",
      "Read(**/secrets/**)",
      "Read(**/.aws/credentials)",
      "Read(**/.ssh/id_*)"
    ]
  }
}
`},
		{vscode.New(), ".vscode/settings.json", `{
  "_squadai_permissions": "managed",
  "chat.tools.autoApprove": false,
  "files.readonlyInclude": {
    "**/.aws/credentials": true,
    "**/.ssh/id_*": true,
    "**/secrets/**": true,
    "./.env*": true
  }
}
`},
	} {
		dir := t.TempDir()
		inst := New()
		actions, err := inst.Plan(tc.adapter, "", dir)
		if err != nil || len(actions) != 1 {
			t.Fatalf("plan: %v, %v", actions, err)
		}
		if err := inst.Apply(actions[0]); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, tc.rel))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("%s has\n%s\nwant\n%s", tc.rel, got, tc.want)
		}
	}
}
