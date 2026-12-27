package permissions

import (
	"regexp"
	"strings"
	"testing"
)

// words returns every text of up to most letters.
func words(letters string, most int) []string {
	all, last := []string{""}, []string{""}
	for range most {
		var next []string
		for _, word := range last {
			for _, letter := range letters {
				next = append(next, word+string(letter))
			}
		}
		all, last = append(all, next...), next
	}
	return all
}

func TestPatterns_CompareAsTheCommandsTheyMatch(t *testing.T) {
	commands, patterns := words("aé ", 6), words("aé ?*", 3)
	matches := make([][]bool, len(patterns))
	for i, pattern := range patterns {
		start, optional := strings.CutSuffix(pattern, " *")
		text := strings.NewReplacer("*", ".*", "?", ".").Replace(start)
		if optional {
			text += "( .*)?"
		}
		is := regexp.MustCompile("^" + text + "$")
		for _, command := range commands {
			matches[i] = append(matches[i], is.MatchString(command))
		}
	}
	for i, a := range patterns {
		for j, b := range patterns {
			both, all := false, true
			for n := range commands {
				both = both || matches[i][n] && matches[j][n]
				all = all && (matches[i][n] || !matches[j][n])
			}
			if got := overlaps(a, b); got != both {
				t.Errorf("overlaps(%q, %q) = %v, want %v", a, b, got, both)
			}
			if Covers(a, b) && !all {
				t.Errorf("Covers(%q, %q), but it misses a command", a, b)
			}
		}
	}
}
