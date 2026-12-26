package fileutil

import (
	"fmt"
	"os"
)

// ReadJSONFile reads a JSON file into a generic map.
// Returns nil, nil if the file does not exist or is empty.
func ReadJSONFile(path string) (map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	if len(data) == 0 {
		return nil, nil
	}

	result, err := DecodeJSONObject(data)
	if err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}

	return result, nil
}
