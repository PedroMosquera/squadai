package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/codex"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

var guardedEvents = []string{"PreToolUse", "UserPromptSubmit", "Stop"}

// parseExact parses JSON without rounding numbers, so that 2.50 equals 2.5 but
// 9007199254740993 does not equal 9007199254740992.
func parseExact(t *testing.T, data []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, data)
	}
	return exactNumbers(v)
}

func exactNumbers(v any) any {
	switch v := v.(type) {
	case json.Number:
		r, _ := new(big.Rat).SetString(v.String())
		return "number " + r.RatString()
	case map[string]any:
		for k := range v {
			v[k] = exactNumbers(v[k])
		}
	case []any:
		for i := range v {
			v[i] = exactNumbers(v[i])
		}
	}
	return v
}

// withoutEmptyEvents drops the empty lists that SquadAI's own entries went
// into: an event without hooks means the same as no event.
func withoutEmptyEvents(doc any) any {
	m, _ := doc.(map[string]any)
	events, ok := m["hooks"].(map[string]any)
	if !ok {
		return doc
	}
	for _, ev := range guardedEvents {
		if list, ok := events[ev].([]any); ok && len(list) == 0 {
			delete(events, ev)
		}
	}
	if len(events) == 0 {
		delete(m, "hooks")
	}
	return doc
}

// userLoss says what of the user's document before is not in after exactly as
// it was, or "". SquadAI may only add groups of its own to an event.
func userLoss(before, after any) string {
	was, now := before.(map[string]any), after.(map[string]any)
	for k, v := range was {
		if k != "hooks" && !reflect.DeepEqual(v, now[k]) {
			return fmt.Sprintf("%s: %v -> %v", k, v, now[k])
		}
	}
	for k := range now {
		if _, had := was[k]; !had && k != "hooks" {
			return "new key " + k
		}
	}
	events, isMap := was["hooks"].(map[string]any)
	if !isMap {
		if v, had := was["hooks"]; had && !reflect.DeepEqual(v, now["hooks"]) {
			return fmt.Sprintf("hooks: %v -> %v", v, now["hooks"])
		}
	}
	nowEvents, _ := now["hooks"].(map[string]any)
	for ev, v := range events {
		list, isList := v.([]any)
		nowList, _ := nowEvents[ev].([]any)
		if isList && len(nowList) >= len(list) {
			nowEvents[ev] = append([]any{}, nowList[:len(list)]...)
			for _, group := range nowList[len(list):] {
				if !strings.Contains(fmt.Sprint(group), "squadai ") {
					return fmt.Sprintf("%s: new group %v", ev, group)
				}
			}
			v = append([]any{}, list...)
		}
		if got, had := nowEvents[ev]; !had || !reflect.DeepEqual(v, got) {
			return fmt.Sprintf("%s: %v -> %v", ev, v, got)
		}
	}
	return ""
}

type hooksTarget struct {
	name    string
	path    func(dir string) string
	adapter domain.Adapter
	on, off func() *Installer
}

func hooksTargets() []hooksTarget {
	return []hooksTarget{
		{"claude", func(dir string) string { return filepath.Join(dir, ".claude", "settings.json") }, claude.New(),
			func() *Installer { return New(WithMemoryHooks(WithBudgetHooks(nil, budgetUsage("block")), true)) },
			func() *Installer { return New(nil) }},
		{"codex", CodexHooksPath, codex.New(),
			func() *Installer { return New(nil).WithUsage(budgetUsage("block")).WithMemoryCapture(true) },
			func() *Installer { return New(nil) }},
	}
}

func (h hooksTarget) write(t *testing.T, content string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Dir(h.path(dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.path(dir), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (h hooksTarget) read(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(h.path(dir))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (h hooksTarget) apply(t *testing.T, dir string, inst *Installer) []domain.PlannedAction {
	t.Helper()
	actions, err := inst.Plan(h.adapter, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actions {
		if a.Action != domain.ActionSkip {
			rendered, err := inst.RenderContent(a)
			if err != nil {
				t.Fatal(err)
			}
			if err := inst.Apply(a); err != nil {
				t.Fatal(err)
			}
			if got := h.read(t, dir); !bytes.Equal(got, rendered) {
				t.Fatalf("the review shows\n%s\nbut apply wrote\n%s", rendered, got)
			}
		}
	}
	return actions
}

func TestUserHooks_AnyShapeComesOutUnchanged(t *testing.T) {
	const guard = `{"type":"command","command":"./guard.sh"}`
	shapes := map[string]string{
		"fractional timeout":     `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./guard.sh","timeout":2.5}]}]}}`,
		"text timeout":           `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./guard.sh","timeout":"5"}]}]}}`,
		"text async":             `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"./guard.sh","async":"yes"}]}]}}`,
		"zero values":            `{"hooks":{"PreToolUse":[{"matcher":"","hooks":[{"type":"command","command":"./guard.sh","async":false,"timeout":0}]}]}}`,
		"comment among events":   `{"hooks":{"_comment":"mine","PreToolUse":[{"matcher":"Bash","hooks":[` + guard + `]}]}}`,
		"group without hooks":    `{"permissions":{"deny":["Read(x)"]},"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[]}]}}`,
		"fields on the group":    `{"hooks":{"Stop":[{"description":"why","enabled":false,"hooks":[` + guard + `]}]}}`,
		"flat group":             `{"hooks":{"PreToolUse":[{"matcher":"Bash","command":"old"}]}}`,
		"text among groups":      `{"hooks":{"Stop":["x",{"hooks":["y",null,` + guard + `]}]}}`,
		"same command twice":     `{"hooks":{"Stop":[{"hooks":[` + guard + `,` + guard + `]},{"hooks":[` + guard + `]}]}}`,
		"empty unrelated event":  `{"hooks":{"PostToolUse":[],"SessionStart":[{"hooks":[]}],"PreToolUse":[{"hooks":[` + guard + `]}]}}`,
		"numbers beyond float64": `{"n":12345678901234567890,"id":-9007199254740993,"d":0.12345678901234567891,"hooks":{"Stop":[{"hooks":[{"type":"command","command":"./guard.sh","timeout":9007199254740993}]}]}}`,
	}
	for _, h := range hooksTargets() {
		for name, content := range shapes {
			t.Run(h.name+"/"+name, func(t *testing.T) { checkUserHooks(t, h, content) })
		}
	}
}

func TestUserHooks_RandomShapesComeOutUnchanged(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261225, 7))
	left := 0
	for i := range 250 {
		data, err := json.Marshal(randomSettings(rng))
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hooksTargets() {
			if !t.Run(fmt.Sprintf("%s/%d", h.name, i), func(t *testing.T) {
				if checkUserHooks(t, h, string(data)) {
					left++
				}
			}) {
				return
			}
		}
	}
	if left == 0 || left > 250 {
		t.Errorf("%d of 500 files were left alone, want some and not most", left)
	}
}

// checkUserHooks runs content through apply, a second apply, switching off and
// remove. It reports whether SquadAI left the file alone.
func checkUserHooks(t *testing.T, h hooksTarget, content string) (leftAlone bool) {
	t.Helper()
	before := func() any { return parseExact(t, []byte(content)) }
	dir := h.write(t, content)

	actions := h.apply(t, dir, h.on())
	applied := h.read(t, dir)
	if loss := userLoss(before(), parseExact(t, applied)); loss != "" {
		t.Fatalf("apply changed the user's part: %s\nbefore %s\nafter %s", loss, content, applied)
	}
	if bytes.Equal(applied, []byte(content)) {
		if len(actions) != 1 || actions[0].Mode != domain.ModeKeptForUser || !strings.Contains(actions[0].Description, filepath.Base(h.path(dir))) {
			t.Fatalf("a file left alone needs one action that names it, got %+v for %s", actions, content)
		}
		leftAlone = true
	} else if n := ownedHooks(applied); n != 4 {
		t.Fatalf("%d SquadAI hooks installed, want 4:\n%s", n, applied)
	}

	h.apply(t, dir, h.on())
	if again := h.read(t, dir); !bytes.Equal(again, applied) {
		t.Fatalf("a second apply changed\n%s\nto\n%s", applied, again)
	}

	givenBack := func(how string, data []byte) {
		t.Helper()
		if got, want := withoutEmptyEvents(parseExact(t, data)), withoutEmptyEvents(before()); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s does not give back\n%s\ngot\n%s", how, content, data)
		}
	}
	doc, err := fileutil.DecodeJSONObject(applied)
	if err != nil {
		t.Fatal(err)
	}
	if StripOwned(doc) == leftAlone {
		t.Fatalf("StripOwned = %v on\n%s", !leftAlone, applied)
	}
	stripped, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	givenBack("remove", stripped)
	h.apply(t, dir, h.off())
	givenBack("switching off", h.read(t, dir))
	return leftAlone
}

func ownedHooks(data []byte) int {
	return bytes.Count(data, []byte(`"squadai budget-hook `)) + bytes.Count(data, []byte(`"squadai memory-hook `))
}

func pick[T any](rng *rand.Rand, from ...T) T { return from[rng.IntN(len(from))] }

func randomValue(rng *rand.Rand, depth int) any {
	if depth > 0 && rng.IntN(3) == 0 {
		if rng.IntN(2) == 0 {
			return []any{randomValue(rng, depth-1), randomValue(rng, depth-1)}
		}
		return map[string]any{"k": randomValue(rng, depth-1), "hooks": randomValue(rng, depth-1)}
	}
	return pick[any](rng, nil, true, false, "", "text", "<a> && b", 0, 5, -1, 2.5, 1e-7, json.Number("9007199254740993"),
		json.Number("12345678901234567890"), json.Number("1.10"), []any{}, map[string]any{})
}

func randomEntry(rng *rand.Rand) any {
	if rng.IntN(8) == 0 {
		return randomValue(rng, 1)
	}
	e := map[string]any{"type": pick[any](rng, "command", "prompt", "mcp_tool", "http")}
	if rng.IntN(5) > 0 {
		e["command"] = pick[any](rng, "./guard.sh", "./notify.sh", "echo squadai budget-hook", "squadai verify", "", 7, nil, []any{"a"})
	}
	for _, k := range []string{"timeout", "async", "onFailure", "if", "args", "statusMessage"} {
		if rng.IntN(4) == 0 {
			e[k] = randomValue(rng, 1)
		}
	}
	return e
}

func randomGroup(rng *rand.Rand) any {
	if rng.IntN(10) == 0 {
		return randomValue(rng, 1)
	}
	g := map[string]any{}
	if rng.IntN(3) > 0 {
		g["matcher"] = pick[any](rng, "", "", "Bash", "*", "^Edit$", nil, 3)
	}
	switch rng.IntN(8) {
	case 0:
	case 1:
		g["hooks"] = randomValue(rng, 1)
	default:
		entries := []any{}
		for range rng.IntN(4) {
			entries = append(entries, randomEntry(rng))
		}
		g["hooks"] = entries
	}
	if rng.IntN(4) == 0 {
		g[pick(rng, "description", "enabled", "if")] = randomValue(rng, 1)
	}
	return g
}

func randomSettings(rng *rand.Rand) map[string]any {
	doc := map[string]any{"model": "opus"}
	if rng.IntN(2) == 0 {
		doc["extra"] = randomValue(rng, 2)
	}
	switch rng.IntN(20) {
	case 0:
		return doc
	case 1:
		doc["hooks"] = randomValue(rng, 1)
		return doc
	}
	events := map[string]any{}
	for _, ev := range []string{"PreToolUse", "UserPromptSubmit", "Stop", "PostToolUse", "FutureEvent", "_comment"} {
		switch n := rng.IntN(24); {
		case n == 0, ev == "_comment" && n < 8:
			events[ev] = randomValue(rng, 1)
		case n < 14 && ev != "_comment":
			groups := []any{}
			for range rng.IntN(4) {
				groups = append(groups, randomGroup(rng))
			}
			events[ev] = groups
		}
	}
	doc["hooks"] = events
	return doc
}

func TestUserHooks_UnusableShapeIsLeftAndNamed(t *testing.T) {
	for _, h := range hooksTargets() {
		for name, tc := range map[string]struct{ content, reason string }{
			"hooks is a list":     {`{"hooks":[]}`, `"hooks" is not an object`},
			"hooks is text":       {`{"hooks":"x"}`, `"hooks" is not an object`},
			"event is not a list": {`{"hooks":{"Stop":{"hooks":[]}}}`, `"Stop" under "hooks" is not a list`},
			"document is a list":  {`[]`, "line 1 holds no JSON object"},
			"comments":            {"{\n // mine\n \"hooks\": {}}", "line 2 has a comment"},
		} {
			t.Run(h.name+"/"+name, func(t *testing.T) {
				dir := h.write(t, tc.content)
				actions := h.apply(t, dir, h.on())
				if len(actions) != 1 || actions[0].Mode != domain.ModeKeptForUser {
					t.Fatalf("plan = %+v, want one action that keeps the file", actions)
				}
				if d := actions[0].Description; !strings.Contains(d, filepath.Base(h.path(dir))) || !strings.Contains(d, tc.reason) || strings.Contains(d, "\n") {
					t.Errorf("description %q, want one line with the file and %q", d, tc.reason)
				}
				if got := string(h.read(t, dir)); got != tc.content {
					t.Errorf("file changed to\n%s", got)
				}
				results, err := h.on().Verify(h.adapter, "", dir)
				if err != nil || len(results) != 1 || !results[0].Passed || results[0].Severity != domain.SeverityWarning || !strings.Contains(results[0].Message, tc.reason) {
					t.Errorf("verify = %+v, %v, want one warning with %q", results, err, tc.reason)
				}
				if actions := h.apply(t, dir, h.off()); len(actions) != 0 {
					t.Errorf("with the hooks off, plan = %+v, want nothing", actions)
				}
			})
		}
	}
}

func TestUserHooks_OwnHooksInUnreadableFileAreNamedWhenSwitchedOff(t *testing.T) {
	for _, h := range hooksTargets() {
		dir := h.write(t, `{ // mine
 "hooks":{"Stop":[{"hooks":[{"type":"command","command":"squadai budget-hook --event Stop"}]}]}}`)
		if actions := h.apply(t, dir, h.off()); len(actions) != 1 || actions[0].Mode != domain.ModeKeptForUser {
			t.Errorf("%s: plan = %+v, want one action that names the file", h.name, actions)
		}
	}
}

func TestUserHooks_NullDocumentTakesHooks(t *testing.T) {
	for _, h := range hooksTargets() {
		t.Run(h.name, func(t *testing.T) {
			dir := h.write(t, "null")
			h.apply(t, dir, h.on())
			if got := h.read(t, dir); ownedHooks(got) != 4 {
				t.Errorf("hooks not installed:\n%s", got)
			}
		})
	}
}

// Version 0.11.0 put its entries into the user's group for every tool.
func TestUserHooks_OwnEntryInsideUserGroupStaysAndGoesAlone(t *testing.T) {
	const budget = `{"type":"command","command":"squadai budget-hook --harness codex --event Stop","timeout":10}`
	h := hooksTargets()[1]
	dir := h.write(t, `{"hooks":{"Stop":[{"description":"mine","hooks":[{"type":"command","command":"./a.sh","timeout":2.5},`+budget+`]},{"note":"n","hooks":[`+budget+`]}]}}`)
	inst := New(nil).WithUsage(domain.UsageConfig{DailyTokenBudget: 1, Enforcement: "warn"})
	h.apply(t, dir, inst)
	if n := strings.Count(string(h.read(t, dir)), "--event Stop"); n != 1 {
		t.Errorf("%d budget entries for Stop, want the first one only:\n%s", n, h.read(t, dir))
	}
	h.apply(t, dir, h.off())
	want := parseExact(t, []byte(`{"hooks":{"Stop":[{"description":"mine","hooks":[{"type":"command","command":"./a.sh","timeout":2.5}]},{"note":"n","hooks":[]}]}}`))
	if got := parseExact(t, h.read(t, dir)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestUserHooks_NewEntryAvoidsGroupThatTheUserShaped(t *testing.T) {
	const budget = `{"type":"command","command":"squadai budget-hook --harness codex --event Stop","timeout":10}`
	h := hooksTargets()[1]
	dir := h.write(t, `{"hooks":{"Stop":[{"enabled":false,"hooks":[`+budget+`]}]}}`)
	h.apply(t, dir, h.on())
	stop := parseExact(t, h.read(t, dir)).(map[string]any)["hooks"].(map[string]any)["Stop"].([]any)
	if len(stop) != 2 || len(stop[0].(map[string]any)["hooks"].([]any)) != 1 {
		t.Errorf("the memory hook went into the user's group: %v", stop)
	}
}

func TestUserHooks_OwnEntryUnderBrokenMatcherIsInstalledAgain(t *testing.T) {
	const budget = `{"type":"command","command":"squadai budget-hook --harness codex --event Stop","timeout":10}`
	h := hooksTargets()[1]
	dir := h.write(t, `{"hooks":{"Stop":[{"matcher":3,"hooks":[`+budget+`]}]}}`)
	h.apply(t, dir, h.on())
	stop := parseExact(t, h.read(t, dir)).(map[string]any)["hooks"].(map[string]any)["Stop"].([]any)
	if len(stop) != 1 || stop[0].(map[string]any)["matcher"] != nil {
		t.Errorf("Stop = %v, want one group that runs", stop)
	}
}

func TestUserHooks_KeyOrderOfTheFileStays(t *testing.T) {
	for _, h := range hooksTargets() {
		dir := h.write(t, `{"z":1,"hooks":{"Stop":[],"PreToolUse":[]},"a":2}`)
		h.apply(t, dir, h.on())
		got := string(h.read(t, dir))
		at := 0
		for _, key := range []string{`"z"`, `"hooks"`, `"Stop"`, `"PreToolUse"`, `"a": 2`} {
			i := strings.Index(got[at:], key)
			if i < 0 {
				t.Fatalf("%s: %s is not in its old place:\n%s", h.name, key, got)
			}
			at += i
		}
	}
}

func TestCodexHooks_UserFileWithoutHooksIsNotDeleted(t *testing.T) {
	h := hooksTargets()[1]
	dir := h.write(t, "{}")
	h.apply(t, dir, h.on())
	h.apply(t, dir, h.off())
	if got := strings.TrimSpace(string(h.read(t, dir))); got != "{}" {
		t.Errorf("file = %q, want {}", got)
	}
}
