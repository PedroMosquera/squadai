package fileutil

import (
	"bytes"
	"encoding/json"
	"math/big"
)

// DecodeJSONObject decodes data into a generic map, nil for null. A number that
// float64 would round stays a json.Number, so that writing the map back does
// not change it.
func DecodeJSONObject(data []byte) (map[string]any, error) {
	// A Decoder ignores what follows the first value, Unmarshal rejects it.
	var whole json.RawMessage
	if err := json.Unmarshal(data, &whole); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(whole))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	for k, v := range doc {
		doc[k] = floatWhereExact(v)
	}
	return doc, nil
}

func floatWhereExact(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for k := range v {
			v[k] = floatWhereExact(v[k])
		}
	case []any:
		for i := range v {
			v[i] = floatWhereExact(v[i])
		}
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return v
		}
		written, err := json.Marshal(f)
		if err != nil {
			return v
		}
		was, ok := new(big.Rat).SetString(v.String())
		is, _ := new(big.Rat).SetString(string(written))
		if ok && is != nil && was.Cmp(is) == 0 {
			return f
		}
	}
	return value
}
