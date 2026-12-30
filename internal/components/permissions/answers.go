package permissions

import (
	"cmp"
	"encoding/binary"
	"maps"
	"math/bits"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// maxWork bounds what one comparison costs, to less than a tenth of a second.
const maxWork = 5_000_000

// looser is a request that OpenCode answers less strictly than before.
type looser struct{ tool, request, was, is string }

// change is two lists of rules in the order in which OpenCode reads them, its own first.
type change struct {
	before, after []rule
}

// loosened returns requests that get a less strict answer in every one of changes, with the answers
// in the first: the shortest for each tool that SquadAI has rules for and each two answers. It takes
// its work from left. proven is false when that is not enough to be sure that there are no others.
func loosened(v openCodeVersion, left *int, changes ...change) (found []looser, proven bool) {
	proven = true
	for _, name := range ruledTools() {
		tool := v.section(name)
		var own []change
		var lists [][]rule
		for _, c := range changes {
			c.before, c.after = v.globsFor(tool, c.before), v.globsFor(tool, c.after)
			own, lists = append(own, c), append(lists, c.before, c.after)
		}
		w := newGlobWalk(lists...)
		w.onlyWeaker(0, 1)
		proven = w.each(left, func(request string, matches func(string) bool) bool {
			for _, c := range own {
				was, is := managed.RuleStrength(lastMatch(c.before, matches)), managed.RuleStrength(lastMatch(c.after, matches))
				if is >= was {
					return true
				}
			}
			next := looser{tool, request, lastMatch(own[0].before, matches), lastMatch(own[0].after, matches)}
			if !slices.ContainsFunc(found, func(f looser) bool { return f.tool == tool && f.was == next.was && f.is == next.is }) {
				found = append(found, next)
			}
			return true
		}) && proven
	}
	return found, proven
}

// ruledTools returns the names of the tools that SquadAI has rules for in OpenCode.
func ruledTools() []string {
	return slices.Sorted(maps.Keys(overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)))
}

var stars = regexp.MustCompile(`\*{2,}`)

// rulesFor returns the rules for tool. It matches the name of a section once for all its rules,
// because both can be long.
func (v openCodeVersion) rulesFor(tool string, rules []rule) (own []rule) {
	section, matches := "", false
	for _, r := range rules {
		if r.section != section {
			section, matches = r.section, Covers(v.section(r.section), tool)
		}
		if matches {
			own = append(own, r)
		}
	}
	return own
}

// globsFor returns the rules for tool, with each pattern in one way of writing it.
func (v openCodeVersion) globsFor(tool string, rules []rule) (own []rule) {
	for _, r := range v.rulesFor(tool, rules) {
		glob := stars.ReplaceAllString(slashes(r.glob), "*")
		if strings.HasSuffix(glob, " *") && strings.HasSuffix(r.glob, "**") {
			glob += "*" // " **" cannot match nothing, as " *" can
		}
		own = append(own, rule{glob: glob, effect: r.effect})
	}
	return own
}

// lastMatch returns the answer of rules. OpenCode asks when none matches.
func lastMatch(rules []rule, matches func(glob string) bool) string {
	for _, r := range slices.Backward(rules) {
		if slices.ContainsFunc(readings(r.glob), matches) {
			return r.effect
		}
	}
	return "ask"
}

// globWalk goes through all texts letter by letter, and keeps for each how far it has got in
// every glob of some lists of rules. Texts that have got equally far in all of them are one state.
type globWalk struct {
	lists         [][]rule
	letters       []rune   // of all globs one after the other in UTF-16, each with an end
	star          []uint64 // where a "*" is
	any           []uint64 // where a "?" is
	at            map[rune][]uint64
	globs         []walkedGlob
	same          [][]int // for each rule of each list, the last one after it with only the same answer between
	weaker        []int   // the globs by their place in the list after of onlyWeaker, or nil
	before, after int
	end           map[string]int
	start         []uint64
	texts         []rune
}

type walkedGlob struct {
	from, end int
	last      []int // the last rule with it in each list, or -1
}

const globEnd = -1

func newGlobWalk(lists ...[]rule) *globWalk {
	w := &globWalk{lists: lists, at: map[rune][]uint64{}, end: map[string]int{}}
	number := map[string]int{}
	for i, rules := range lists {
		same := make([]int, len(rules))
		for j := range slices.Backward(rules) {
			if same[j] = j; j+1 < len(rules) && rules[j+1].effect == rules[j].effect {
				same[j] = same[j+1]
			}
		}
		w.same = append(w.same, same)
		for j, r := range rules {
			for _, glob := range readings(r.glob) {
				if _, there := number[glob]; !there {
					number[glob] = len(w.globs)
					from := len(w.letters)
					for _, unit := range utf16.Encode([]rune(glob)) {
						w.letters = append(w.letters, rune(unit))
					}
					w.letters = append(w.letters, globEnd)
					w.end[glob] = len(w.letters) - 1
					w.globs = append(w.globs, walkedGlob{from: from, end: w.end[glob], last: slices.Repeat([]int{-1}, len(lists))})
				}
				w.globs[number[glob]].last[i] = j
			}
		}
	}
	return w
}

// onlyWeaker makes each leave out texts that the list after surely answers as strictly as before.
func (w *globWalk) onlyWeaker(before, after int) {
	for i := range w.globs {
		w.weaker = append(w.weaker, i)
	}
	slices.SortStableFunc(w.weaker, func(a, b int) int {
		return cmp.Compare(w.globs[a].last[after], w.globs[b].last[after])
	})
	w.before, w.after = before, after
}

// canWeaken reports whether a text that matches no other globs than those that are left can get a
// less strict answer. Its last match in each list matches in the other list too, if it is there,
// and cannot come behind the last one of that.
func (w *globWalk) canWeaken(left func(walkedGlob) bool) bool {
	question := managed.RuleStrength("ask") // the answer when nothing matches
	last := []int{-2, -2, -2}               // the last place in the list before, by how strict it is at least
	weakens := func(place, was, is int) bool {
		for strength := 0; strength <= was; strength++ {
			last[strength] = max(last[strength], place)
		}
		return slices.ContainsFunc(last[is+1:], func(stricter int) bool { return stricter >= place })
	}
	strictest, nothing := managed.RuleStrength("deny"), false
	for _, i := range w.weaker {
		g := w.globs[i]
		if !left(g) {
			continue
		}
		was, is := -1, strictest
		if place := g.last[w.before]; place >= 0 {
			was = managed.RuleStrength(w.lists[w.before][place].effect)
		}
		if place := g.last[w.after]; place >= 0 {
			if !nothing && weakens(-1, question, question) {
				return true
			}
			nothing, is = true, managed.RuleStrength(w.lists[w.after][place].effect)
		}
		if weakens(g.last[w.before], was, is) {
			return true
		}
	}
	return !nothing && weakens(-1, question, question)
}

// prepare makes the tables for the steps, and returns false when they cost more than is left.
func (w *globWalk) prepare(left *int) bool {
	size := (len(w.letters) + 63) / 64
	different := map[rune]bool{}
	for _, letter := range w.letters {
		different[letter] = true
	}
	if *left -= size * len(different); *left < 0 {
		*left = 0
		return false
	}
	w.star, w.any, w.start = make([]uint64, size), make([]uint64, size), make([]uint64, size)
	for i, letter := range w.letters {
		switch letter {
		case '*':
			w.star[i/64] |= 1 << (i % 64)
		case '?':
			w.any[i/64] |= 1 << (i % 64)
		case globEnd:
		default:
			if w.at[letter] == nil {
				w.at[letter] = make([]uint64, size)
				w.texts = append(w.texts, letter)
			}
			w.at[letter][i/64] |= 1 << (i % 64)
		}
	}
	slices.Sort(w.texts)
	other := 'x'
	for w.at[other] != nil {
		other++
	}
	w.texts = append(w.texts, other)
	for _, glob := range w.globs {
		w.start[glob.from/64] |= 1 << (glob.from % 64)
	}
	w.passStars(w.start)
	w.forget(w.start)
	return true
}

// forget takes the globs out of state that cannot change an answer any more, because in every list
// a later one matches whatever follows, or one before it with the same answer. Without that, the
// states double with each "*word*".
func (w *globWalk) forget(state []uint64) {
	var decided []int // the last rule in each list that matches whatever follows
	for _, glob := range w.globs {
		if i := glob.end - 1; i >= glob.from && state[i/64]&w.star[i/64]&(1<<(i%64)) != 0 {
			if decided == nil {
				decided = slices.Repeat([]int{-1}, len(glob.last))
			}
			for list, last := range glob.last {
				decided[list] = max(decided[list], last)
			}
		}
	}
	if decided == nil {
		return
	}
	for _, glob := range w.globs {
		needed := false
		for list, last := range glob.last {
			by := decided[list]
			needed = needed || last >= 0 && (last == by || by < 0 || last > w.same[list][by])
		}
		for i := glob.from; !needed && i <= glob.end; i++ {
			state[i/64] &^= 1 << (i % 64)
		}
	}
}

// passStars adds the places behind each "*" that state has reached, because it can match nothing.
func (w *globWalk) passStars(state []uint64) {
	for word := range state {
		for reached := state[word] & w.star[word]; reached != 0; {
			next := word*64 + bits.TrailingZeros64(reached) + 1
			reached &= reached - 1
			if state[next/64]&(1<<(next%64)) == 0 {
				state[next/64] |= 1 << (next % 64)
				if next/64 == word {
					reached |= state[word] & w.star[word] & (1 << (next % 64))
				}
			}
		}
	}
}

func (w *globWalk) step(state []uint64, letter rune) []uint64 {
	next := make([]uint64, len(state))
	carry, at := uint64(0), w.at[letter]
	for word, reached := range state {
		moves := reached & w.any[word]
		if at != nil {
			moves |= reached & at[word]
		}
		next[word] = moves<<1 | carry | reached&w.star[word]
		carry = moves >> 63
	}
	w.passStars(next)
	for word := range next {
		if next[word]&^state[word]&w.star[word] != 0 {
			w.forget(next)
			break
		}
	}
	return next
}

// reached reports whether state has a place in g, so that g matches or still can.
func reached(state []uint64, g walkedGlob) bool {
	first, last := g.from/64, g.end/64
	for word := first; word <= last; word++ {
		places := state[word]
		if word == first {
			places &= ^uint64(0) << (g.from % 64)
		}
		if word == last {
			places &= ^uint64(0) >> (63 - g.end%64)
		}
		if places != 0 {
			return true
		}
	}
	return false
}

// each calls visit once for every state, with the shortest text for it that is not empty, until
// that returns false. It takes what each state costs from left, and returns false when that is
// used up.
func (w *globWalk) each(left *int, visit func(text string, matches func(glob string) bool) bool) bool {
	if w.weaker != nil && !w.canWeaken(func(walkedGlob) bool { return true }) {
		return true
	}
	if !w.prepare(left) {
		return false
	}
	type node struct {
		state  []uint64
		parent int
		letter rune
	}
	key := func(state []uint64) string {
		b := make([]byte, 0, 8*len(state))
		for _, word := range state {
			b = binary.LittleEndian.AppendUint64(b, word)
		}
		return string(b)
	}
	nodes, seen := []node{{state: w.start, parent: -1}}, map[string]bool{}
	for i := 0; i < len(nodes); i++ {
		if *left -= (len(w.texts) + 1) * (len(nodes[i].state) + len(w.globs) + 16); *left < 0 {
			*left = 0
			return false
		}
		var letters []uint16
		for n := i; nodes[n].parent >= 0; n = nodes[n].parent {
			letters = append(letters, uint16(nodes[n].letter))
		}
		slices.Reverse(letters)
		state := nodes[i].state
		if i > 0 && !visit(string(utf16.Decode(letters)), func(glob string) bool {
			end := w.end[glob]
			return state[end/64]&(1<<(end%64)) != 0
		}) {
			return true
		}
		for _, letter := range w.texts {
			next := w.step(state, letter)
			if k := key(next); !seen[k] {
				seen[k] = true
				if w.weaker == nil || w.canWeaken(func(g walkedGlob) bool { return reached(next, g) }) {
					nodes = append(nodes, node{next, i, letter})
				}
			}
		}
	}
	return true
}
