package permissions

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/domain"
)

type writtenRule struct{ action, pattern, effect string }

// writtenRules lists the permission rules of an opencode.json in file order.
func writtenRules(t *testing.T, data []byte) []writtenRule {
	t.Helper()
	var doc struct{ Permission json.RawMessage }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, data)
	}
	var effect string
	if doc.Permission != nil && json.Unmarshal(doc.Permission, &effect) == nil {
		return []writtenRule{{"*", "*", effect}}
	}
	var rules []writtenRule
	for _, section := range orderedMembers(t, doc.Permission) {
		if json.Unmarshal(section.value, &effect) == nil {
			rules = append(rules, writtenRule{section.key, "*", effect})
			continue
		}
		for _, rule := range orderedMembers(t, section.value) {
			if err := json.Unmarshal(rule.value, &effect); err != nil {
				t.Fatal(err)
			}
			rules = append(rules, writtenRule{section.key, rule.key, effect})
		}
	}
	return rules
}

// rulesOf adds to writtenRules what "tools" switches on and off, as one version of
// OpenCode reads it: 1 replaces a switch by the rules for that very name.
func rulesOf(t *testing.T, data []byte, version int) []writtenRule {
	t.Helper()
	rules := writtenRules(t, data)
	var doc struct{ Tools, Permission json.RawMessage }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var out []writtenRule
	for _, tool := range orderedMembers(t, doc.Tools) {
		same := func(r writtenRule) bool { return r.action == tool.key }
		if version == 1 && slices.ContainsFunc(orderedMembers(t, doc.Permission), func(m member) bool { return m.key == tool.key }) {
			for _, r := range rules {
				if same(r) {
					out = append(out, r)
				}
			}
			rules = slices.DeleteFunc(rules, same)
			continue
		}
		out = append(out, writtenRule{tool.key, "*", map[string]string{"true": "allow", "false": "deny"}[string(tool.value)]})
	}
	return append(out, rules...)
}

type member struct {
	key   string
	value json.RawMessage
}

func orderedMembers(t *testing.T, data []byte) []member {
	t.Helper()
	if len(data) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var out []member
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			t.Fatal(err)
		}
		out = append(out, member{key.(string), value})
	}
	return out
}

// openCodeEffect resolves a request as OpenCode does: the last match wins.
// Version 2 reads bash as its new name shell, "\" as "/", and "x *" as also matching "x".
func openCodeEffect(rules []writtenRule, version int, action, resource string) string {
	name := func(a string) string {
		if version == 2 && a == "bash" {
			return "shell"
		}
		return a
	}
	effect := "allow"
	for _, r := range rules {
		if openCodeMatch(version, name(r.action), name(action)) && openCodeMatch(version, r.pattern, resource) {
			effect = r.effect
		}
	}
	return effect
}

func openCodeMatch(version int, pattern, s string) bool {
	if version == 2 {
		pattern = strings.ReplaceAll(pattern, `\`, "/")
		if bare, ok := strings.CutSuffix(pattern, " *"); ok && globMatch(bare, s) {
			return true
		}
	}
	return globMatch(pattern, s)
}

var compiledGlobs = map[string]*regexp.Regexp{}

func globMatch(pattern, s string) bool {
	re := compiledGlobs[pattern]
	if re == nil {
		expr := strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(regexp.QuoteMeta(pattern))
		re = regexp.MustCompile(`(?s)^` + expr + `$`)
		compiledGlobs[pattern] = re
	}
	return re.MatchString(s)
}

// renderOpenCode is applyOpenCode in dir without the write, which waits for the disk.
func renderOpenCode(t *testing.T, dir, seed string) []byte {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	inst := New()
	actions, err := inst.Plan(opencode.New(), "", dir)
	if err != nil || len(actions) != 1 {
		t.Fatalf("plan: %v, %v", actions, err)
	}
	data, err := inst.RenderContent(actions[0])
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func applyOpenCode(t *testing.T, seed string) []byte {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	inst := New()
	actions, err := inst.Plan(opencode.New(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actions {
		rendered, err := inst.RenderContent(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := inst.Apply(a); err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(rendered, written) {
			t.Errorf("the review must show what apply writes\nshown:\n%s\nwritten:\n%s", rendered, written)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestApply_OpenCodeRules_LastMatchStillDecides(t *testing.T) {
	tests := []struct {
		name, permission, action, resource, want string
	}{
		{"C_2 user deny written last keeps winning", `{"bash":{"npm *":"allow","n*":"deny"}}`, "bash", "npm test", "deny"},
		{"C_2 user allow written last keeps winning", `{"bash":{"z*":"deny","a*":"allow","*b":"ask"}}`, "bash", "ab", "ask"},
		{"C_2 sections keep their order", `{"webfetch":"allow","*":"deny"}`, "webfetch", "x", "deny"},
		{"C_3 blanket allow first", `{"bash":{"*":"allow"}}`, "bash", "sudo rm x", "ask"},
		{"C_3 blanket allow last", `{"bash":{"git *":"ask","*":"allow"}}`, "bash", "sudo rm x", "ask"},
		{"C_3 broader allow between other rules", `{"bash":{"*":"ask","rm *":"deny","git push *":"allow"}}`, "bash", "git push --force origin", "ask"},
		{"C_3 top-level allow", `{"*":"allow"}`, "read", ".env.local", "deny"},
		{"C_1 blanket deny with an allow list", `{"bash":{"*":"deny","git status*":"allow"}}`, "bash", "sudo rm x", "deny"},
		{"C_1 broader deny", `{"bash":{"rm*":"deny"}}`, "bash", "rm -rf /x", "deny"},
		{"C_1 narrower deny", `{"bash":{"rm -rf /home*":"deny"}}`, "bash", "rm -rf /home/x", "deny"},
		{"C_1 narrower deny leaves the rest on ask", `{"bash":{"rm -rf /home*":"deny"}}`, "bash", "rm -rf /etc", "ask"},
		{"C_1 top-level deny", `{"*":"deny"}`, "bash", "sudo rm x", "deny"},
		{"C_1 top-level deny before a bash section", `{"*":"deny","bash":{"git status*":"allow"}}`, "bash", "sudo rm x", "deny"},
		{"user exception to a SquadAI rule", `{"read":{"*":"allow",".env.example":"allow"}}`, "read", ".env.example", "allow"},
		{"user exception with a single-character wildcard", `{"bash":{"*":"ask","rm -rf /?":"allow"}}`, "bash", "rm -rf /x", "allow"},
		{"C_1 shell section", `{"shell":{"*":"allow","rm*":"deny"}}`, "bash", "rm -rf /x", "deny"},
		{"C_1 shell deny as a word", `{"shell":"deny"}`, "bash", "sudo rm x", "deny"},
		{"C_1 shell deny with an allow list", `{"shell":{"*":"deny","git status":"allow"}}`, "bash", "sudo rm x", "deny"},
		{"C_3 shell allow", `{"shell":{"*":"allow"}}`, "bash", "sudo rm x", "ask"},
		{"user exception in shell", `{"shell":{"*":"ask","git push --force o":"allow"}}`, "bash", "git push --force o", "allow"},
		{"the later of bash and shell takes the rules", `{"bash":{"*":"ask"},"shell":{"*":"allow"}}`, "bash", "sudo rm x", "ask"},
		{"C_1 partial deny under *", `{"*":{"*":"ask","rm -rf /home*":"deny"}}`, "bash", "rm -rf /home/x", "deny"},
		{"C_1 partial deny with a single-character wildcard", `{"*":{"*":"ask","rm -r? /home*":"deny"}}`, "bash", "rm -rf /home/x", "deny"},
		{"C_3 partial deny under * leaves other rules in", `{"*":{"*":"allow","rm -rf /home*":"deny"}}`, "bash", "sudo rm x", "ask"},
		{"C_3 partial deny under * keeps SquadAI's deny", `{"*":{".env.prod":"deny"}}`, "read", ".env.local", "deny"},
		{"same pattern in another section", `{"bash":{"sudo rm*":"allow"},"shell":{"git *":"ask"}}`, "bash", "sudo rm x", "allow"},
		{"C_1 word deny", `{"bash":"deny"}`, "bash", "sudo rm x", "deny"},
		{"C_1 word ask keeps deciding", `{"bash":"ask"}`, "bash", "npm test", "ask"},
		{"C_3 word allow", `{"bash":"allow"}`, "bash", "sudo rm x", "ask"},
		{"C_3 word allow after a top-level deny", `{"*":"deny","bash":"allow"}`, "bash", "sudo rm x", "ask"},
		{"C_2 word allow after a top-level deny", `{"*":"deny","bash":"allow"}`, "bash", "npm test", "allow"},
		{"C_1 one word for everything", `"deny"`, "bash", "sudo rm x", "deny"},
		{"C_2 one word for everything", `"ask"`, "edit", "x", "ask"},
		{"C_3 one word for everything", `"allow"`, "read", ".env.local", "deny"},
		{"SquadAI rule next to that exception", `{"read":{"*":"allow",".env.example":"allow"}}`, "read", ".env.local", "deny"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := applyOpenCode(t, `{"permission":`+tt.permission+`}`)
			if got := openCodeEffect(writtenRules(t, data), 2, tt.action, tt.resource); got != tt.want {
				t.Errorf("%s %q resolves to %q, want %q\n%s", tt.action, tt.resource, got, tt.want, data)
			}
		})
	}
}

func TestApply_OpenCodeRules_InBothVersions(t *testing.T) {
	const sudo, home = "sudo rm x", "rm -rf /home/x"
	for _, tt := range []struct{ name, permission, resource, want1, want2 string }{
		{"C_3 bash and shell", `{"bash":{"*":"allow"},"shell":{"*":"allow"}}`, sudo, "ask", "ask"},
		{"C_3 shell and bash", `{"shell":{"*":"allow"},"bash":{"*":"allow"}}`, sudo, "ask", "ask"},
		{"C_3 bash and shell as words", `{"bash":"allow","shell":"allow"}`, sudo, "ask", "ask"},
		{"C_3 only shell", `{"shell":{"*":"allow"}}`, sudo, "ask", "ask"},
		{"C_3 only shell after *", `{"*":"allow","shell":{"git *":"allow"}}`, sudo, "ask", "ask"},
		{"C_1 only shell, denied", `{"shell":{"*":"deny"}}`, sudo, "ask", "deny"},
		{"C_1 shell allows what * denies", `{"*":"deny","shell":"allow","bash":{"git *":"ask"}}`, sudo, "deny", "ask"},
		{"C_1 section glob version 1 reads", `{"bas*":"deny"}`, sudo, "deny", "allow"},
		{"C_1 later section glob version 1 reads", `{"bash":"deny","bas*":"allow"}`, sudo, "allow", "deny"},
		{"C_1 later section glob version 2 reads", `{"bash":"deny","sh*":"allow"}`, sudo, "deny", "allow"},
		{"C_1 empty pattern", `{"bash":{"rm -rf /home*":"deny","":"ask"}}`, home, "deny", "deny"},
		{"C_1 backslash deny", `{"*":{"*":"ask","rm -rf \\home*":"deny"}}`, home, "ask", "deny"},
		{"C_1 backslash allow", `{"bash":{"*":"allow","rm -rf /home*":"deny","rm -rf \\*":"allow"}}`, home, "deny", "allow"},
		{"C_3 allowed again after a partial deny", `{"*":{"rm -rf /home*":"deny"},"bash":{"*":"allow"}}`, home, "ask", "ask"},
		{"C_3 rule only in bash", `{"bash":{"*":"allow","sudo rm*":"ask"},"shell":{"*":"allow"}}`, sudo, "ask", "ask"},
		{"C_3 rule only in shell", `{"bash":{"*":"allow"},"shell":{"*":"allow","sudo rm*":"ask"}}`, sudo, "ask", "ask"},
		{"user exception only in shell", `{"bash":{"*":"allow"},"shell":{"*":"ask","sudo rm*":"allow"}}`, sudo, "allow", "allow"},
		{"C_3 partial ask under *", `{"*":{"rm -rf /home*":"ask"}}`, "rm -rf /x", "ask", "ask"},
		{"C_3 empty section before a partial deny", `{"bash":{},"*":{"rm -rf /home*":"deny"}}`, "rm -rf /x", "ask", "ask"},
		{"C_3 deny in a later section", `{"bash":{"*":"allow"},"*":{"rm -rf /home*":"deny"}}`, "rm -rf /x", "ask", "ask"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := applyOpenCode(t, `{"permission":`+tt.permission+`}`)
			for version, want := range map[int]string{1: tt.want1, 2: tt.want2} {
				if got := openCodeEffect(writtenRules(t, data), version, "bash", tt.resource); got != want {
					t.Errorf("version %d: %q resolves to %q, want %q\n%s", version, tt.resource, got, want, data)
				}
			}
		})
	}
}

func TestApply_OpenCodeRules_C_3_ShellAddedLaterWithTheMarkerDeleted(t *testing.T) {
	first := string(applyOpenCode(t, `{"permission":{"bash":{"*":"allow"}}}`))
	edited := strings.NewReplacer(`"read": {`, `"shell": {"*": "allow"}, "read": {`, `"`+metaKey+`": "managed"`, `"theme": "x"`).Replace(first)
	data := applyOpenCode(t, edited)
	for _, version := range []int{1, 2} {
		if got := openCodeEffect(writtenRules(t, data), version, "bash", "sudo rm x"); got != "ask" {
			t.Errorf("version %d: sudo rm resolves to %q, want ask\n%s", version, got, data)
		}
	}
}

func TestApply_OpenCodeRules_NothingToAddLeavesTheValueAsWritten(t *testing.T) {
	for _, permission := range []string{`"deny"`, `{"*":"deny"}`, `{"*":"deny","bash":"deny"}`, `{"bash":{"git *":"allow"},"read":{},"*":"deny"}`} {
		data := applyOpenCode(t, `{"permission":`+permission+`}`)
		var got struct{ Permission json.RawMessage }
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, got.Permission); err != nil {
			t.Fatal(err)
		}
		if compact.String() != permission {
			t.Errorf("permission = %s, want %s", compact.String(), permission)
		}
	}
}

func TestApply_OpenCodeRules_AC_2_NewSectionsAreSorted(t *testing.T) {
	var got []string
	for _, r := range writtenRules(t, applyOpenCode(t, `{}`)) {
		got = append(got, r.action+" "+r.pattern)
	}
	if len(got) != len(confirmCommands)+2*len(denyPaths) || !slices.IsSorted(got) {
		t.Errorf("a new file must list the rules as earlier releases did, got %q", got)
	}
}

func TestApply_OpenCodeRules_C_1_C_2_NeverWeaker(t *testing.T) {
	strength := map[string]int{"allow": 0, "ask": 1, "deny": 2}
	effects := []string{"allow", "ask", "deny"}
	patterns := map[string][]string{
		"bash": {"", "*", "rm*", "rm *", "rm -rf /home*", `rm -rf \\home*`, `rm -rf \\*`, "sudo *", "git *", "git push *", "git push --force*", "g*h", "npm *", "n*", "d?*", "*/home*"},
		"read": {"*", "./*", ".env*", ".env.example", "**/secrets/**", "*.go", "**/.ssh/*", "*key"},
	}
	for _, s := range []string{"shell", "bas*", "sh*"} {
		patterns[s] = patterns["bash"]
	}
	patterns["*"] = append(slices.Clone(patterns["bash"]), patterns["read"][1:]...)
	requests := map[string][]string{
		"bash": {"rm -rf /home/x", "rm -rf /", "rm -rf ~/x", "rm x", "sudo rm x", "sudo ls", "git push", "git push --force o", "git push -f o", "git rebase main", "git status", "npm test", "nvm", "dd if=/dev/zero"},
		"read": {".env", ".env.example", "main.go", "secrets/b", "a/secrets/b", ".ssh/id_rsa", "a/.ssh/id_rsa", "a/.ssh/config", "a/.aws/credentials", "a/key"},
	}
	dir := t.TempDir()
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < 4000; n++ {
		var sections []string
		for _, s := range []string{"*", "bash", "shell", "read", "edit", "bas*", "sh*"} {
			if rng.Intn(3) == 0 || len(s) > 1 && strings.HasSuffix(s, "*") && rng.Intn(3) > 0 {
				continue
			}
			value := `"` + effects[rng.Intn(3)] + `"`
			if pats, ok := patterns[s]; ok && rng.Intn(4) > 0 {
				var rules []string
				for _, i := range rng.Perm(len(pats))[:rng.Intn(5)] {
					rules = append(rules, `"`+pats[i]+`":"`+effects[rng.Intn(3)]+`"`)
				}
				value = "{" + strings.Join(rules, ",") + "}"
			}
			sections = append(sections, `"`+s+`":`+value)
		}
		rng.Shuffle(len(sections), func(i, j int) { sections[i], sections[j] = sections[j], sections[i] })
		seed := `{"permission":{` + strings.Join(sections, ",") + `}}`
		if n%2 == 1 {
			var tools []string
			for _, i := range rng.Perm(6)[:rng.Intn(4)] {
				tools = append(tools, `"`+[]string{"*", "bash", "shell", "read", "bas*", "edit"}[i]+`":`+[]string{"true", "false"}[rng.Intn(2)])
			}
			seed = `{"tools":{` + strings.Join(tools, ",") + `},` + seed[1:]
		}

		data := renderOpenCode(t, dir, seed)
		if again := renderOpenCode(t, dir, string(data)); !bytes.Equal(again, data) {
			t.Fatalf("AC-2: a second apply changes the file\nseed: %s\nfirst: %s\nsecond: %s", seed, data, again)
		}
		before, after := make(map[int][]writtenRule), make(map[int][]writtenRule)
		for _, version := range []int{1, 2} {
			before[version], after[version] = rulesOf(t, []byte(seed), version), rulesOf(t, data, version)
		}
		for action, resources := range requests {
			for _, r := range resources {
				for _, version := range []int{1, 2} {
					was, is := openCodeEffect(before[version], version, action, r), openCodeEffect(after[version], version, action, r)
					if strength[is] < strength[was] {
						t.Fatalf("C-1: %s %q went from %s to %s in version %d\nseed: %s\nwritten: %s", action, r, was, is, version, seed, data)
					}
					// The first rules for a tool take the place of a switch that has it on.
					stricter := version == 1 && slices.Contains(before[1], writtenRule{action, "*", "allow"}) && strength[is] > strength[was]
					if was != is && !matchesOverlay(action, r) && !stricter {
						t.Fatalf("C-2: %s %q went from %s to %s in version %d without a SquadAI rule\nseed: %s\nwritten: %s", action, r, was, is, version, seed, data)
					}
				}
			}
		}
	}
}

func TestApply_OpenCodeRules_C_1_ASwitchAddedAfterTheRulesNeverMakesThemWeaker(t *testing.T) {
	strength := map[string]int{"allow": 0, "ask": 1, "deny": 2}
	requests := map[string][]string{"bash": {"rm -rf /", "sudo rm x", "git push -f o", "git push", "ls"}, "read": {".env", ".env.example", "main.go"}}
	rng := rand.New(rand.NewSource(1))
	lifted, settled := 0, 0
	for n := 0; n < 300; n++ {
		var sections []string
		for _, s := range []string{`"*":"allow"`, `"bash":{"git *":"allow","rm*":"deny"}`, `"shell":{"sudo *":"allow"}`, `"bash":{"*":"allow"}`, `"bash":"deny"`, `"bash":{}`, `"read":{}`, `"read":{".env.example":"allow"}`, `"read":"ask"`, `"edit":"deny"`} {
			name, _, _ := strings.Cut(s, ":")
			if rng.Intn(3) == 0 && !strings.Contains(strings.Join(sections, ","), name+":") {
				sections = append(sections, s)
			}
		}
		rng.Shuffle(len(sections), func(i, j int) { sections[i], sections[j] = sections[j], sections[i] })
		var tools []string
		for _, i := range rng.Perm(6)[:1+rng.Intn(2)] {
			tools = append(tools, `"`+[]string{"*", "bash", "shell", "read", "bas*", "edit"}[i]+`":`+[]string{"true", "false", "false"}[rng.Intn(3)])
		}
		seed := `"permission":{` + strings.Join(sections, ",") + `}}`
		switched := `{"tools":{` + strings.Join(tools, ",") + `},`

		apply := func(dir, text string) string {
			path := filepath.Join(dir, "opencode.json")
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			inst := New()
			actions, err := inst.Plan(opencode.New(), "", dir)
			if err != nil {
				t.Fatal(err)
			}
			actions[0].ProjectDir = dir
			if err := inst.Apply(actions[0]); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			results, err := New().Verify(opencode.New(), "", dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range results {
				if !r.Passed {
					t.Fatalf("verify after apply: %+v\nbefore: %s\nwritten: %s", r, text, data)
				}
			}
			return string(data)
		}
		apply(t.TempDir(), switched+seed)
		dir := t.TempDir()
		stale := strings.Replace(apply(dir, "{"+seed), "{", switched, 1)
		got := apply(dir, stale)
		for _, version := range []int{1, 2} {
			users, old, is := rulesOf(t, []byte(switched+seed), version), rulesOf(t, []byte(stale), version), rulesOf(t, []byte(got), version)
			alone := [2][]writtenRule{rulesOf(t, []byte(switched+seed), 1), rulesOf(t, []byte(switched+seed), 2)}
			for action, resources := range requests {
				onlySwitches := !slices.ContainsFunc(sections, func(s string) bool {
					name, _, _ := strings.Cut(s, ":")
					return slices.Contains([]string{`"*"`, `"` + action + `"`}, name) || action == "bash" && name == `"shell"`
				})
				for _, r := range resources {
					want, was := strength[openCodeEffect(users, version, action, r)], strength[openCodeEffect(old, version, action, r)]
					now := strength[openCodeEffect(is, version, action, r)]
					if was < want {
						if lifted++; now >= want {
							settled++
						}
					}
					if now < was || now < want && onlySwitches && openCodeEffect(alone[0], 1, action, r) == "deny" && openCodeEffect(alone[1], 2, action, r) == "deny" {
						t.Fatalf("version %d answers %s %q with %d, before with %d, the user's file alone with %d\nthe user's: %s\nbefore: %s\nwritten: %s", version, action, r, now, was, want, switched+seed, stale, got)
					}
				}
			}
		}
		if again := apply(dir, got); again != got {
			t.Fatalf("another apply changes the file\nfirst: %s\nsecond: %s", got, again)
		}
	}
	if settled == 0 {
		t.Fatalf("the rules lift a switch %d times until the next apply, which settles %d of them", lifted, settled)
	}
}

func TestApply_OpenCodeRules_ASwitchKeepsThemOutOnlyWhereItDecides(t *testing.T) {
	const env, code = ".env", "main.go"
	for name, tc := range map[string]struct {
		file           string
		version        int
		resource, want string
	}{
		"a rule for all tools overrules it":   {`{"tools":{"read":false},"permission":{"*":"allow"}}`, 2, env, "deny"},
		"a switch for all tools overrules it": {`{"tools":{"read":false,"*":true}}`, 2, env, "deny"},
		"an earlier switch does not":          {`{"tools":{"*":true,"read":false}}`, 1, code, "deny"},
		"a rule for some files does not":      {`{"tools":{"read":false},"permission":{"rea*":{"src/*":"allow"}}}`, 1, code, "deny"},
		"a rule for another tool does not":    {`{"tools":{"read":false},"permission":{"edit":"allow"}}`, 1, code, "deny"},
	} {
		t.Run(name, func(t *testing.T) {
			got := applyOpenCode(t, tc.file)
			if effect := openCodeEffect(rulesOf(t, got, tc.version), tc.version, "read", tc.resource); effect != tc.want {
				t.Errorf("version %d answers read %s with %s, want %s\n%s", tc.version, tc.resource, effect, tc.want, got)
			}
		})
	}
}

func matchesOverlay(action, resource string) bool {
	sections, _ := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	patterns, _ := sections[action].(map[string]any)
	for p := range patterns {
		if globMatch(p, resource) {
			return true
		}
	}
	return false
}

func TestApplyThenStrip_OpenCodeWordKeepsItsMeaning(t *testing.T) {
	for seed, want := range map[string]map[string]any{
		`{"permission":{"bash":"ask","edit":"deny"}}`: {"permission": map[string]any{"bash": map[string]any{"*": "ask"}, "edit": "deny"}},
		`{"permission":"allow"}`:                      {"permission": map[string]any{"*": "allow"}},
		`{"permission":"deny"}`:                       {"permission": "deny"},
		`{}`:                                          {},
	} {
		if got := applyThenInspect(t, opencode.New(), "opencode.json", seed); !reflect.DeepEqual(got, want) {
			t.Errorf("%s after apply then remove: got %v, want %v", seed, got, want)
		}
	}
}

func TestStrip_AC_1_KeepsUserKeyOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(path, []byte(`{"z":1,"permission":{},"a":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Strip("", path, domain.AgentOpenCode); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"z\": 1,\n  \"a\": 2\n}\n"; string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestApplyThenRemove_OpenCodeWordRewrittenByTheUserKeepsTheirRules(t *testing.T) {
	const rewritten = `{"permission":{"bash":{"*":"allow","sudo rm*":"ask"},"read":{".env*":"deny"}}}`
	got := applyThenEditThenInspect(t, opencode.New(), "opencode.json", `{"permission":"deny"}`, rewritten)
	var want map[string]any
	if err := json.Unmarshal([]byte(rewritten), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after remove: got %v, want %v", got, want)
	}
}
