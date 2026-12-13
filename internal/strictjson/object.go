// Package strictjson validates the shape of untrusted input objects.
package strictjson

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Object requires every named field exactly once, with case-sensitive keys.
// It consumes fields (map of allowed keys to output pointers). Callers must
// check decoded values and validate any nested objects separately.
func Object(data []byte, fields map[string]any) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if first, err := d.Token(); err != nil || first != json.Delim('{') {
		return false
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return false
		}
		delete(fields, name)
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF
}
