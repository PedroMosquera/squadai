package marker

import (
	"math/rand"
	"strings"
	"testing"
)

const (
	ruleA  = "<!-- squadai:memory -->"
	endA   = "<!-- /squadai:memory -->"
	ruleB  = "<!-- squadai:brand -->"
	endB   = "<!-- /squadai:brand -->"
	hashA  = "# squadai:memory:start"
	hashAZ = "# squadai:memory:end"
)

func TestInject_StrayMarkersAreTextOfTheUser(t *testing.T) {
	for name, doc := range map[string]string{
		"lone opening":            "before\n" + ruleA + "\nmine\n",
		"lone closing":            "before\n" + endA + "\nmine\n",
		"opening in prose":        "The line " + ruleA + " starts it.\nmine\n",
		"both in prose":           "Between " + ruleA + " and " + endA + " it writes.\nmine\n",
		"opening in a code fence": "```\n" + ruleA + "\n```\nmine\n",
		"indented pair":           "    " + ruleA + "\n    x\n    " + endA + "\n",
		"closing before opening":  endA + "\nmine\n" + ruleA + "\nmore\n",
		"crossed":                 ruleA + "\n1\n" + ruleB + "\n2\n" + endA + "\n3\n" + endB + "\n",
		"no newline at the end":   "mine\n" + ruleA,
		"lone hash opening":       "x = 1\n" + hashA + "\ny = 2\n",
		"opening of one style, closing of the other": ruleA + "\nmine\n" + hashAZ + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			for style, f := range map[string]struct {
				inject  func(doc, id, content string) string
				extract func(doc, id string) string
				has     func(doc, id string) bool
			}{
				"html": {InjectSection, ExtractSection, HasSection},
				"hash": {InjectHashSection, ExtractHashSection, HasHashSection},
			} {
				if f.has(doc, "memory") {
					t.Errorf("%s: a section was found in text of the user", style)
				}
				once := f.inject(doc, "memory", "rules")
				if !strings.HasPrefix(once, doc) {
					t.Fatalf("%s: text of the user changed:\n%s", style, once)
				}
				if twice := f.inject(once, "memory", "rules"); twice != once {
					t.Errorf("%s: the second run changed the file:\n%s", style, twice)
				}
				if !f.has(once, "memory") || f.extract(once, "memory") != "rules" {
					t.Errorf("%s: the block just written is not found in:\n%s", style, once)
				}
				if back := f.inject(once, "memory", ""); back != doc {
					t.Errorf("%s: removing gave %q, want %q", style, back, doc)
				}
				if back, _ := StripAll(once); back != doc {
					t.Errorf("%s: StripAll gave %q, want %q", style, back, doc)
				}
			}
		})
	}
}

func TestInject_OfNestedPairsNoneIsASection(t *testing.T) {
	doc := ruleA + "\nmine\n" + ruleB + "\nold\n" + endB + "\nmine too\n" + endA + "\n"
	if got := SectionIDs(doc); len(got) != 0 {
		t.Fatalf("sections = %v, want none", got)
	}
	for _, id := range []string{"memory", "brand"} {
		once := InjectSection(doc, id, "rules")
		if !strings.HasPrefix(once, doc) || InjectSection(once, id, "rules") != once || InjectSection(once, id, "") != doc {
			t.Errorf("%s: got %q", id, once)
		}
	}
}

func TestInject_PairWithAnotherIDIsTextOfTheUser(t *testing.T) {
	const open, end = "<!-- squadai:mine -->\n", "<!-- /squadai:mine -->\n"
	block := func(content string) string { return ruleA + "\n" + content + "\n" + endA + "\n" }
	doc := open + "mine\n\n" + block("old") + "mine too\n" + end
	if got, want := InjectSection(doc, "memory", "new"), open+"mine\n\n"+block("new")+"mine too\n"+end; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	without := open + "mine\nmine too\n" + end
	if got := InjectSection(doc, "memory", ""); got != without {
		t.Errorf("removed: got %q, want %q", got, without)
	}
	if got, found := StripAll(without); found || got != without {
		t.Errorf("StripAll gave %q, %v for a file without a section of SquadAI's", got, found)
	}
}

func TestInject_BlockOfAnOldVersionWithMarkerLinesIsReplaced(t *testing.T) {
	content := "Rules\n" + ruleB + "\ninner\n" + endB + "\nend"
	old := "mine\n\n" + ruleA + "\n" + content + "\n" + endA + "\n"
	if got, want := InjectSection(old, "memory", content), InjectSection("mine\n", "memory", content); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestInject_TwoBlocksOfOneIDBecomeOne(t *testing.T) {
	block := func(s string) string { return ruleA + "\n" + s + "\n" + endA + "\n" }
	doc := "one\n" + endA + "\ntwo\n\n" + block("old") + "three\n\n" + block("older") + "\n" + block("oldest") + "four\n"
	if HasSection(doc, "memory") {
		t.Error("a file with several blocks of one id counts as settled")
	}
	got := InjectSection(doc, "memory", "new")
	if want := "one\n" + endA + "\ntwo\n\n" + block("new") + "three\nfour\n"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if !HasSection(got, "memory") {
		t.Error("the healed file does not count as settled")
	}
}

func TestInject_ToleratesWhatEditorsDoToMarkerLines(t *testing.T) {
	doc := "\uFEFF" + ruleA + "  \r\nold\r\n" + endA + "\t\r\nmine\r\n"
	if !HasSection(doc, "memory") {
		t.Fatal("the block was not found")
	}
	if got, want := InjectSection(doc, "memory", "new"), "\uFEFF"+ruleA+"\nnew\n"+endA+"\r\nmine\r\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := InjectSection(doc, "memory", ""), "\uFEFFmine\r\n"; got != want {
		t.Errorf("removed: got %q, want %q", got, want)
	}
}

func TestInject_ContentWithMarkerLinesSettles(t *testing.T) {
	content := "Write between\n" + ruleA + "\n " + endB + "\n" + hashA + "\nand stop."
	once := InjectSection("mine\n", "memory", content)
	if got := ExtractSection(once, "memory"); got != content {
		t.Errorf("content came back as %q, want %q", got, content)
	}
	if twice := InjectSection(once, "memory", content); twice != once {
		t.Errorf("the second run changed the file:\n%s", twice)
	}
	if got := InjectSection(once, "memory", ""); got != "mine\n" {
		t.Errorf("removing gave %q", got)
	}
}

func TestInject_RandomUserTextSurvives(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	pieces := []string{
		ruleA, endA, ruleB, endB, hashA, hashAZ, "# squadai:brand:start", "# squadai:brand:end",
		"  " + ruleA, "see " + ruleA + " here", ruleA + endA, "`" + endA + "`",
		"```", "text", "# Title", "", "", "\t", "- item",
	}
	type write struct {
		id      string
		inject  func(doc, id, content string) string
		content string
	}
	writes := []write{{"memory", InjectSection, "one"}, {"brand", InjectSection, "two\n\nlines"}, {"memory", InjectHashSection, "k = 1"}}
	random := func(id func() bool) string {
		var b strings.Builder
		for range rng.Intn(9) {
			b.WriteString(pieces[rng.Intn(len(pieces))])
			b.WriteString([]string{"\n", "\n", "\n", "\r\n"}[rng.Intn(4)])
		}
		if id() {
			return strings.TrimRight(b.String(), "\r\n")
		}
		return b.String()
	}
	tested := 0
	for range 20000 {
		before := random(func() bool { return rng.Intn(3) == 0 })
		after := random(func() bool { return rng.Intn(3) == 0 })
		if strings.TrimSpace(before) == "" || len(sections(before, "")) > 0 || len(sections(after, "")) > 0 {
			continue
		}
		tested++
		order := rng.Perm(len(writes))
		apply := func(doc string) string {
			for _, i := range order {
				doc = writes[i].inject(doc, writes[i].id, writes[i].content)
			}
			return doc
		}
		once := apply(before)
		if !strings.HasPrefix(once, before) {
			t.Fatalf("text of the user changed\nbefore %q\nafter  %q", before, once)
		}
		if twice := apply(once); twice != once {
			t.Fatalf("the second apply changed the file\nuser  %q\nonce  %q\ntwice %q", before, once, twice)
		}
		if back, found := StripAll(once); !found || back != before {
			t.Fatalf("remove did not give the text back\nuser %q\ngot  %q", before, back)
		}

		if !strings.HasSuffix(before, "\n") {
			continue
		}
		around := once + after
		if len(sections(around, "")) < len(writes) { // stray markers around the blocks form a pair
			again := apply(around)
			if !strings.HasPrefix(again, around) || apply(again) != again {
				t.Fatalf("blocks inside a pair of the user's\nfile  %q\nagain %q", around, again)
			}
			continue
		}
		if again := apply(around); again != around {
			t.Fatalf("text added below the blocks changed them\nfile  %q\nagain %q", around, again)
		}
		// Without the blocks, stray markers above and below can form a pair.
		if len(sections(before+after, "")) > 0 {
			continue
		}
		if back, _ := StripAll(around); strings.TrimSpace(back) != "" && back != before+after {
			t.Fatalf("remove lost text around the blocks\nuser %q\ngot  %q", before+after, back)
		}
	}
	if tested < 5000 {
		t.Fatalf("only %d texts were tested", tested)
	}
}
