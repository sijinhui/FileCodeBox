package config

import (
	"encoding/json"
	"strings"
)

// Preserve scheme-specific options, including booleans and numeric values.
func (c *DynamicConfig) UnmarshalJSON(data []byte) error {
	type plain DynamicConfig
	if err := json.Unmarshal(data, (*plain)(c)); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for key, value := range fields {
		if strings.HasPrefix(key, "opendal_") {
			if c.LegacyStorageOptions == nil {
				c.LegacyStorageOptions = make(map[string]json.RawMessage)
			}
			if string(value) == "null" {
				delete(c.LegacyStorageOptions, key)
			} else {
				c.LegacyStorageOptions[key] = append(json.RawMessage(nil), value...)
			}
		}
	}
	return nil
}

func (c DynamicConfig) MarshalJSON() ([]byte, error) {
	type plain DynamicConfig
	data, err := json.Marshal(plain(c))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for key, value := range c.LegacyStorageOptions {
		if strings.HasPrefix(key, "opendal_") {
			fields[key] = value
		}
	}
	return json.Marshal(fields)
}
