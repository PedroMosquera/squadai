package permissions

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

func compared(v openCodeVersion, before, after []rule) (first *looser, proven bool) {
	left := maxWork
	found, proven := loosened(v, &left, change{before: before, after: after})
	if len(found) > 0 {
		first = &found[0]
	}
	return first, proven
}

var matched = map[[2]string]bool{}

// matchesInOpenCode is the function with which both versions compare a pattern. Its expression sees
// UTF-16, so the halves of a character are letters of their own here.
func matchesInOpenCode(pattern, text string) bool {
	key := [2]string{pattern, text}
	if known, there := matched[key]; there {
		return known
	}
	halves := func(text string) string {
		var out []rune
		for _, unit := range utf16.Encode([]rune(strings.ReplaceAll(text, `\`, "/"))) {
			letter := rune(unit)
			if utf16.IsSurrogate(letter) {
				letter += 0xF0000
			}
			out = append(out, letter)
		}
		return string(out)
	}
	expression := strings.ReplaceAll(strings.ReplaceAll(regexp.QuoteMeta(halves(pattern)), `\*`, ".*"), `\?`, ".")
	if start, ends := strings.CutSuffix(expression, " .*"); ends {
		expression = start + "( .*)?"
	}
	matched[key] = regexp.MustCompile("(?s)^" + expression + "$").MatchString(halves(text))
	return matched[key]
}

// answerTo is what OpenCode does with one request: the last rule that matches decides, and without one it asks.
func answerTo(v openCodeVersion, rules []rule, tool, request string) string {
	answer := "ask"
	for _, r := range rules {
		if compareGlobs(v.section(r.section), tool, false) && matchesInOpenCode(r.glob, request) {
			answer = r.effect
		}
	}
	return answer
}

func TestLoosened_C_1_AgreesWithTryingEveryRequest(t *testing.T) {
	t.Parallel()
	requests := words("a \\/𠀀", 4)[1:]
	sections, globs := []string{"bash", "read", "shell", "edit", "*", "b*"}, slices.DeleteFunc(words("a *?\\𠀀", 3), func(g string) bool { return g == "" })
	globs = append(globs, "a **", "* **", "𠀀 ***", "a ** *")
	effects := []string{"allow", "ask", "deny"}
	r := rand.New(rand.NewSource(1))
	random := func(n int) (rules []rule) {
		for range n {
			rules = append(rules, rule{sections[r.Intn(len(sections))], globs[r.Intn(len(globs))], effects[r.Intn(len(effects))]})
		}
		return rules
	}
	seen := map[bool]int{}
	for range 750 {
		v := openCodeVersion(1 + r.Intn(2))
		before, after := random(4), random(4)
		if r.Intn(2) == 0 {
			after = append(slices.Clone(before), random(1)...)
		}
		changes := []change{{before: before, after: after}}
		if r.Intn(2) == 0 {
			changes = append(changes, change{before: random(3), after: random(3)})
		}
		looserIn := func(tool, request string) bool {
			return !slices.ContainsFunc(changes, func(c change) bool {
				was, is := managed.RuleStrength(answerTo(v, c.before, tool, request)), managed.RuleStrength(answerTo(v, c.after, tool, request))
				return is >= was
			})
		}
		left := maxWork
		got, proven := loosened(v, &left, changes...)
		if !proven {
			t.Fatalf("version %d\n%+v\nnot sure of %v", v, changes, got)
		}
		for _, tool := range []string{v.section("bash"), "read"} {
			for _, request := range requests {
				was, is := answerTo(v, before, tool, request), answerTo(v, after, tool, request)
				if looserIn(tool, request) && !slices.ContainsFunc(got, func(l looser) bool { return l.tool == tool && l.was == was && l.is == is }) {
					t.Fatalf("version %d\n%+v\ngot %+v, but nothing for %s %q: %q, then %q", v, changes, got, tool, request, was, is)
				}
			}
		}
		for i, l := range got {
			was, is := answerTo(v, before, l.tool, l.request), answerTo(v, after, l.tool, l.request)
			if was != l.was || is != l.is || !looserIn(l.tool, l.request) {
				t.Fatalf("version %d\n%+v\n%+v is no example: %q, then %q", v, changes, l, was, is)
			}
			if slices.ContainsFunc(got[:i], func(other looser) bool { return other.tool == l.tool && other.was == l.was && other.is == l.is }) {
				t.Fatalf("version %d\n%+v\n%+v is there twice", v, changes, got)
			}
		}
		seen[got != nil]++
	}
	if seen[true] < 100 || seen[false] < 100 {
		t.Errorf("the random rules are of one kind: %v", seen)
	}
}

func TestCovers_C_1_MatchesAsOpenCodeDoes(t *testing.T) {
	for _, glob := range words("a *?\\𠀀", 4) {
		for _, text := range words("a /𠀀", 4) {
			if got, want := Covers(slashes(glob), text), matchesInOpenCode(glob, text); got != want {
				t.Fatalf("%q covers %q: %v, want %v", glob, text, got, want)
			}
		}
	}
}

func TestLoosened_C_1_FindsARequestThatNoPairOfPatternsShows(t *testing.T) {
	before := []rule{{"*", "*", "allow"}, {"bash", "git *", "deny"}, {"bash", "git push*", "deny"}}
	after := []rule{{"*", "*", "allow"}, {"bash", "git *", "deny"}, {"bash", "* --force*", "allow"}, {"bash", "git push*", "deny"}}
	got, proven := compared(1, before, after)
	if got == nil || !proven || got.tool != "bash" || got.request != "git --force" || got.was != "deny" || got.is != "allow" {
		t.Errorf("got %+v, %v", got, proven)
	}
	if got, proven := compared(1, after, before); got != nil || !proven {
		t.Errorf("stricter is not looser: %+v, %v", got, proven)
	}
}

func TestLoosened_C_1_ReadsBashAsShellInVersion2(t *testing.T) {
	before := []rule{{"bash", "*", "allow"}, {"bash", "rm *", "deny"}}
	after := append(slices.Clone(before), rule{"shell", "rm *", "ask"})
	if got, _ := compared(1, before, after); got != nil && got.tool == "bash" {
		t.Errorf("version 1 has no shell: %+v", got)
	}
	if got, _ := compared(2, before, after); got == nil || got.tool != "shell" || got.request != "rm" || got.is != "ask" {
		t.Errorf("version 2 asks where it refused, got %+v", got)
	}
}

func TestLoosened_C_1_ReadsLongPatterns(t *testing.T) {
	for n := 55; n < 75; n++ {
		long := strings.Repeat("ab", n)[:n]
		before := []rule{{"bash", long + "*c", "deny"}}
		got, proven := compared(1, before, append(slices.Clone(before), rule{"bash", long + "?c", "allow"}))
		if got == nil || !proven || got.request != long+"ac" {
			t.Errorf("%d letters: got %+v, %v", n, got, proven)
		}
	}
}

func TestLoosened_C_1_IsSureAboutListsOfWords(t *testing.T) {
	words := []string{"rm", "sudo", "curl", "wget", "ssh", "scp", "dd", "mkfs", "chmod", "chown", "kill", "git push", "docker", "kubectl", "terraform", "aws", "psql", "git rebase", "force"}
	rng := rand.New(rand.NewSource(1))
	list := func(n int) (rules []rule) {
		if rng.Intn(2) == 0 {
			rules = append(rules, rule{"bash", "*", []string{"allow", "ask", "deny"}[rng.Intn(3)]})
		}
		for range rng.Intn(n) {
			rules = append(rules, rule{"bash", "*" + words[rng.Intn(len(words))] + "*", []string{"deny", "deny", "deny", "ask", "allow"}[rng.Intn(5)]})
		}
		return rules
	}
	ours := []rule{{"bash", "git push --force*", "ask"}, {"bash", "rm -rf /*", "ask"}, {"bash", "sudo rm*", "ask"}}
	for range 300 {
		global, project := list(20), list(12)
		if found, proven := compared(1, slices.Concat(global, project), slices.Concat(global, ours, project)); found == nil && !proven {
			t.Errorf("cannot tell for %v and then %v", global, project)
		}
	}
}

func TestEach_C_1_ManyLettersTakeLittleMemory(t *testing.T) {
	var rules []rule
	for i := range 30000 {
		rules = append(rules, rule{glob: string(rune(0x4e00+i)) + "*", effect: "deny"})
	}
	w, left := newGlobWalk(rules), maxWork
	var start, end runtime.MemStats
	runtime.ReadMemStats(&start)
	if w.each(&left, func(string, func(string) bool) bool { return true }) {
		t.Error("went through all texts, with more letters than the budget is for")
	}
	runtime.ReadMemStats(&end)
	if used := (end.TotalAlloc - start.TotalAlloc) >> 20; used > 100 {
		t.Errorf("took %d MB", used)
	}
}

func TestLoosened_C_1_ALongListCostsLittle(t *testing.T) {
	before := []rule{{"bash", "*", "ask"}}
	for i := range 3000 {
		before = append(before, rule{"bash", fmt.Sprintf("tool%d run*", i), []string{"allow", "ask", "deny"}[i%3]})
	}
	for _, r := range []rule{{"bash", "git rebase*", "ask"}, {"bash", "too*long*", "deny"}, {"bash", "tool*8 run*", "deny"}} {
		left, after := maxWork, append(slices.Clone(before), r)
		if got, proven := loosened(1, &left, change{before: before, after: after}); got != nil || !proven {
			t.Errorf("%s: got %+v, proven %v", r.glob, got, proven)
		}
		after = append(after, rule{"bash", "tool8 run*", "ask"})
		if got, proven := loosened(1, &left, change{before: before, after: after}); len(got) != 1 || got[0].request != "tool8 run" || !proven {
			t.Errorf("%s: got %+v, proven %v, want only the command that is denied no more", r.glob, got, proven)
		}
	}
}

func TestLoosened_C_1_SaysWhenItCannotTryAll(t *testing.T) {
	before := []rule{{"bash", "*", "ask"}}
	for i := range 14 {
		before = append(before, rule{"bash", "*" + strings.Repeat(string(rune('a'+i)), 3) + "*z", "deny"})
	}
	after := append(slices.Clone(before), rule{"bash", "*aaa*bbb*ccc*ddd*eee*fff*z", "ask"}, rule{"bash", "*aaa*z", "deny"})
	if got, proven := compared(1, before, after); got != nil || proven {
		t.Errorf("got %+v, proven %v", got, proven)
	}
	files := []rule{{"read", "x*", "allow"}, {"read", "*", "ask"}}
	if got, proven := compared(1, append(before, files[1]), append(after, files...)); got != nil || proven {
		t.Errorf("sure of the commands because of the files: got %+v, proven %v", got, proven)
	}
	var letters []rune
	for i := range 20000 {
		letters = append(letters, rune(0x4e00+i))
	}
	long := []rule{{"bash", string(letters) + "*", "deny"}}
	if got, proven := compared(1, long, append(slices.Clone(long), rule{"bash", "b*", "allow"}, rule{"bash", "b*", "ask"})); got != nil || proven {
		t.Errorf("%d different letters: got %+v, proven %v", len(letters), got, proven)
	}
	if got, proven := compared(maxWork, append(slices.Clone(long), files[1]), append(slices.Clone(long), rule{"bash", "b*", "ask"}, files[0], files[1])); got != nil || proven {
		t.Errorf("sure of too many letters because of the files: got %+v, proven %v", got, proven)
	}
}

func TestEach_C_1_CountsWhatAStateCosts(t *testing.T) {
	var rules []rule
	for i := range 3000 {
		rules = append(rules, rule{"bash", string(rune(0x4e00+i)) + " *", "deny"})
	}
	left, states := maxWork, 0
	w := newGlobWalk(rules)
	if w.each(&left, func(string, func(string) bool) bool { states++; return true }) || states*len(w.texts)*max(len(w.start), len(w.globs)) > maxWork {
		t.Errorf("went through %d states of %d letters, %d words and %d patterns each", states, len(w.texts), len(w.start), len(w.globs))
	}
}

func TestLoosened_C_1_ProvesTheDefaultRules(t *testing.T) {
	data, err := json.Marshal(openCodeRules())
	if err != nil {
		t.Fatal(err)
	}
	rules := inOrder(openCodeRules(), fileutil.ReadKeyOrder(data))
	if len(rules) < 10 {
		t.Fatalf("precondition: only %d rules", len(rules))
	}
	for v := openCodeVersion(1); v <= 2; v++ {
		if got, proven := compared(v, rules, append(slices.Clone(rules), rule{"bash", "git push*", "ask"}, rule{"read", "*", "deny"}, rule{"read", "*", "ask"}, rule{"read", "*", "deny"})); got != nil || !proven {
			t.Errorf("version %d: %+v, proven %v", v, got, proven)
		}
		if got, proven := compared(v, rules, append(slices.Clone(rules), rule{"*", "*", "allow"})); got == nil || !proven {
			t.Errorf("version %d: allow for everything is looser: %+v, proven %v", v, got, proven)
		}
	}
}
