package fileutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

const byteOrderMark = "\uFEFF"

// JSONProblem says why SquadAI cannot rewrite a JSON file without damage.
type JSONProblem struct {
	Line   int // 0 when Reason names the place
	Reason string
	// Broken is false for a file with comments, trailing commas or a key twice,
	// which VS Code and other tools accept: only writing it back loses something.
	Broken bool
}

func (p *JSONProblem) Error() string {
	if p.Line == 0 {
		return p.Reason
	}
	return fmt.Sprintf("line %d %s", p.Line, p.Reason)
}

// CheckObject returns a *JSONProblem when doc has something else than an object
// under key.
func CheckObject(doc map[string]any, key string) error {
	if _, ok := doc[key].(map[string]any); ok || doc[key] == nil {
		return nil
	}
	return &JSONProblem{Reason: fmt.Sprintf("%q is not an object", key)}
}

// ReadJSONFile reads a JSON file into a generic map, nil when there is no file.
// Its content decides the rest as in DecodeJSONObject.
func ReadJSONFile(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return DecodeJSONObject(data)
}

// DecodeJSONObject decodes data into a generic map. A byte order mark is
// ignored, and blank data is an empty object. Every error is a *JSONProblem.
// When that is not Broken, the map holds what the data says all the same, to
// look at but never to write back.
func DecodeJSONObject(data []byte) (map[string]any, error) {
	data = bytes.TrimPrefix(data, []byte(byteOrderMark))
	plain, kept := blankNonJSON(data)
	content := bytes.TrimSpace(plain)
	if len(content) == 0 {
		return map[string]any{}, kept.orNil()
	}
	doc, err := decodeExact(plain)
	if err == nil {
		if doc == nil {
			doc = map[string]any{}
		}
		if kept == nil {
			kept = lossy(plain)
		}
		return doc, kept.orNil()
	}
	problem := &JSONProblem{Reason: "holds no JSON object", Broken: true}
	at := bytes.Index(plain, content[:1])
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		at = min(int(syntax.Offset), len(bytes.TrimRight(plain, " \t\r\n"))) - 1
		problem.Reason = fmt.Sprintf("is not valid JSON (%v)", err)
	}
	problem.Line = lineOf(plain, at)
	return nil, problem
}

// lossy finds what rewriting the valid JSON data would change: a key that an
// object has twice, characters that are no Unicode text, and an escaped "{env:"
// or "{file:", which OpenCode replaces when it is there without the escape.
func lossy(data []byte) *JSONProblem {
	const unknown = "\uFFFD" // what the decoder makes of such a character
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()               // a number can be too large for the decoder
	var objects []map[string]bool // nil for a list
	isKey := false
	for {
		from := dec.InputOffset()
		token, err := dec.Token()
		if err != nil {
			return nil
		}
		text, _ := token.(string)
		raw := string(data[from:dec.InputOffset()])
		if strings.Count(text, unknown) > strings.Count(raw, unknown)+strings.Count(strings.ToLower(raw), `\ufffd`) {
			return &JSONProblem{Line: lineOf(data, int(dec.InputOffset())), Reason: "has a character that is not in UTF-8, which rewriting the file would lose"}
		}
		for _, reference := range []string{"{env:", "{file:"} {
			if strings.Count(text, reference) > strings.Count(raw, reference) {
				return &JSONProblem{Line: lineOf(data, int(dec.InputOffset())), Reason: "has an escaped " + reference + ", which rewriting the file would make a reference"}
			}
		}
		last := len(objects) - 1
		switch key, isText := token.(string); {
		case isKey && isText:
			if objects[last][key] {
				at := int(dec.InputOffset())
				return &JSONProblem{Line: lineOf(data, at), Reason: fmt.Sprintf("has the key %q twice, of which rewriting the file would keep one", key)}
			}
			objects[last][key] = true
			isKey = false
			continue
		case token == json.Delim('{'):
			objects = append(objects, map[string]bool{})
		case token == json.Delim('['):
			objects = append(objects, nil)
		case token == json.Delim('}'), token == json.Delim(']'):
			objects = objects[:last]
		}
		isKey = len(objects) > 0 && objects[len(objects)-1] != nil
	}
}

func (p *JSONProblem) orNil() error {
	if p == nil {
		return nil
	}
	return p
}

func lineOf(data []byte, at int) int { return 1 + bytes.Count(data[:at], []byte("\n")) }

// blankNonJSON replaces comments and trailing commas by spaces, so that what
// follows keeps its place, and says where the first one is.
func blankNonJSON(data []byte) ([]byte, *JSONProblem) {
	plain := bytes.Clone(data)
	first, reason := len(data), ""
	blank := func(from, to int, why string) {
		if from < first {
			first, reason = from, why
		}
		for i := from; i < to; i++ {
			if plain[i] != '\n' {
				plain[i] = ' '
			}
		}
	}
	comma, before := -1, byte(0) // before is the last character that is no comma
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case c == '"':
			comma, before = -1, c
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
		case c == '/' && i+1 < len(data) && (data[i+1] == '/' || data[i+1] == '*'):
			end := len(data)
			if data[i+1] == '*' {
				n := bytes.Index(data[i+2:], []byte("*/"))
				if n < 0 {
					i = end // it has no end, and is left for the parser to refuse
					continue
				}
				end = i + 2 + n + 2
			} else if n := bytes.IndexAny(data[i:], "\r\n"); n >= 0 {
				end = i + n
			}
			blank(i, end, "has a comment, which rewriting the file would delete")
			i = end - 1
		case c == ',':
			if comma = i; before == '{' || before == '[' {
				comma = -1
			}
		case (c == '}' || c == ']') && comma >= 0:
			blank(comma, comma+1, "has a comma before a closing bracket, which plain JSON does not allow")
			comma = -1
		case c != ' ' && c != '\t' && c != '\r' && c != '\n':
			comma, before = -1, c
		}
	}
	if reason == "" {
		return plain, nil
	}
	return plain, &JSONProblem{Line: lineOf(data, first), Reason: reason}
}
