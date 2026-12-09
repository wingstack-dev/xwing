// Package ndjson writes CLI list output as newline-delimited JSON: one complete,
// independently parseable object per line.
//
// A caller's only defense against output too large for its context is `head`, and
// `head` is line-oriented: a single-line JSON array truncates into invalid JSON
// and yields nothing at all.
package ndjson

import (
	"encoding/json"
	"io"
)

// Write streams records as NDJSON, one per line, in the order given. An empty
// listing is an empty stream rather than `[]`.
func Write[T any](w io.Writer, records []T) error {
	enc := json.NewEncoder(w)
	for _, r := range records {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}
