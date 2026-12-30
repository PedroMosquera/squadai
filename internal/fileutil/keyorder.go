package fileutil

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// KeyOrder is the order in which a JSON object lists its keys, at every level
// of nested objects. Objects inside arrays are not tracked.
type KeyOrder struct {
	keys     []string
	children map[string]*KeyOrder
	mark     string // the byte order mark of the file, on its top level only
}

// ReadKeyOrder returns the key order of the JSON object in data, or an empty
// order when data does not hold one.
func ReadKeyOrder(data []byte) *KeyOrder {
	rest, marked := bytes.CutPrefix(data, []byte(byteOrderMark))
	rest, _ = blankNonJSON(rest)
	dec := json.NewDecoder(bytes.NewReader(rest))
	dec.UseNumber() // a number can be too large for the decoder
	o, err := readKeyOrder(dec)
	if err != nil {
		o = &KeyOrder{}
	}
	if marked {
		o.mark = byteOrderMark
	}
	return o
}

// readKeyOrder consumes the next value of dec.
func readKeyOrder(dec *json.Decoder) (*KeyOrder, error) {
	o := &KeyOrder{}
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') && start != json.Delim('[') {
		return o, err
	}
	for dec.More() {
		var name string
		if start == json.Delim('{') {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			name, _ = key.(string)
		}
		child, err := readKeyOrder(dec)
		if err != nil {
			return nil, err
		}
		if start == json.Delim('[') {
			continue
		}
		if _, repeated := o.children[name]; !repeated {
			o.keys = append(o.keys, name)
		}
		*o.Child(name) = *child
	}
	_, err = dec.Token()
	return o, err
}

// ReadFileKeyOrder is ReadKeyOrder for what ReadTarget returns. A missing file has
// an empty order. A file that must not be written back is a *JSONProblem, which
// comes with the order to look at.
func ReadFileKeyOrder(projectDir, path string) (*KeyOrder, error) {
	data, err := ReadTarget(projectDir, path)
	if err != nil {
		return nil, fmt.Errorf("read key order: %w", err)
	}
	order := ReadKeyOrder(data)
	if _, err := DecodeJSONFile(path, data); err != nil {
		return order, fmt.Errorf("read key order: %w", err)
	}
	return order, nil
}

// Keys returns the keys in order.
func (o *KeyOrder) Keys() []string {
	return slices.Clone(o.keys)
}

// Child returns the order of the object under key. Changes to it show up in o.
func (o *KeyOrder) Child(key string) *KeyOrder {
	if o.children == nil {
		o.children = make(map[string]*KeyOrder)
	}
	if o.children[key] == nil {
		o.children[key] = &KeyOrder{}
	}
	return o.children[key]
}

// Clone returns a copy of o that shares nothing with it.
func (o *KeyOrder) Clone() *KeyOrder {
	out := &KeyOrder{keys: slices.Clone(o.keys), mark: o.mark}
	for key, child := range o.children {
		*out.Child(key) = *child.Clone()
	}
	return out
}

// Insert places keys ahead of the one at index i, or last when i is the number of keys.
func (o *KeyOrder) Insert(i int, keys ...string) {
	o.keys = slices.Insert(o.keys, i, keys...)
}

// Remove takes keys out. The order of the object under one of them stays known.
func (o *KeyOrder) Remove(keys ...string) {
	o.keys = slices.DeleteFunc(o.keys, func(key string) bool { return slices.Contains(keys, key) })
}

// Marshal renders doc as indented JSON with a final newline. Keys come out in
// order; the ones o does not list follow, sorted.
func (o *KeyOrder) Marshal(doc map[string]any) ([]byte, error) {
	var compact, out bytes.Buffer
	out.WriteString(o.mark)
	if err := o.write(&compact, doc); err != nil {
		return nil, fmt.Errorf("marshal JSON: %w", err)
	}
	if err := json.Indent(&out, compact.Bytes(), "", "  "); err != nil {
		return nil, fmt.Errorf("marshal JSON: %w", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func (o *KeyOrder) write(buf *bytes.Buffer, value any) error {
	obj, ok := value.(map[string]any)
	if !ok || obj == nil {
		return writeCompact(buf, value)
	}
	keys := make([]string, 0, len(obj))
	listed := make(map[string]bool, len(o.keys))
	for _, k := range o.keys {
		if _, present := obj[k]; present {
			keys = append(keys, k)
			listed[k] = true
		}
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if !listed[k] {
			keys = append(keys, k)
		}
	}
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeCompact(buf, k); err != nil {
			return err
		}
		buf.WriteByte(':')
		if err := o.Child(k).write(buf, obj[k]); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

// writeCompact leaves <, > and & as they are: json.Marshal would escape them
// in text that the user typed.
func writeCompact(buf *bytes.Buffer, value any) error {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

// MarshalForFile renders doc for the JSON file at path, keeping the key order
// the file has now.
func MarshalForFile(projectDir, path string, doc map[string]any) ([]byte, error) {
	order, err := ReadFileKeyOrder(projectDir, path)
	if err != nil {
		return nil, err
	}
	return order.Marshal(doc)
}
