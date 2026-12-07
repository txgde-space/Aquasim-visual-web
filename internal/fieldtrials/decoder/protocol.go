// Package decoder defines the bounded, line-delimited worker protocol.
package decoder

import (
	"bytes"
	"encoding/json"
)

const MaxSource = 256 << 10
const MaxResult = 256 << 10

// ResultBuffer accumulates JSON fragments up to the serialized byte limit.
type ResultBuffer struct{ buf bytes.Buffer }

func (b *ResultBuffer) Remaining() int { return MaxResult - b.buf.Len() }
func (b *ResultBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *ResultBuffer) Append(fragment string) bool {
	if len(fragment) > b.Remaining() {
		return false
	}
	b.buf.WriteString(fragment)
	return true
}

type Request struct {
	ID     string
	Source string `json:",omitempty"`
	Frame  []byte
	Check  bool
}

type Reply struct {
	Value json.RawMessage `json:",omitempty"`
	Error string          `json:",omitempty"`
}
