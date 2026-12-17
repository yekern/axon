// Package codec owns cache value gob serialization and common type
// registration. It must not import the public cache facade.
package codec

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"time"
)

func init() {
	gob.Register(time.Time{})
	gob.Register(map[string]string{})
	gob.Register(map[string]any{})
	gob.Register([]map[string]string{})
	gob.Register(map[string][]string{})
}

// Encode gob-encodes a cache value. Primitives, slices of primitives, time.Time,
// and common map types round-trip without setup.
func Encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(&v); err != nil {
		return nil, fmt.Errorf("cache: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// Decode gob-decodes a cache payload.
func Decode(b []byte) (any, error) {
	var v any
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&v); err != nil {
		return nil, fmt.Errorf("cache: decode: %w", err)
	}
	return v, nil
}
