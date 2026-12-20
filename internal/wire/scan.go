// gate:file scan-projection
package wire

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
)

// Only the first RESP2 argument selects a decoder. Never search keys or values.
func command(p []byte) string {
	_, tail, ok := bytes.Cut(p, []byte("\r\n"))
	if !ok || len(p) == 0 || p[0] != '*' {
		return ""
	}
	size, tail, _ := bytes.Cut(tail, []byte("\r\n"))
	name, _, ok := bytes.Cut(tail, []byte("\r\n"))
	if !ok || len(name) > 6 || string(size) != "$"+strconv.Itoa(len(name)) {
		return ""
	}
	return string(bytes.ToLower(name))
}

const ScanBytes = 1 << 20
const PageBytes = 2048

// SCAN-family commands have no per-item size control. Consume exactly one
// bounded RESP2 reply. Keep a one-byte lookahead for oversized items so the
// caller can skip them, never present a shortened value as a complete one.
func projectScan(src io.Reader) ([]byte, error) {
	r := newProjection(src)
	line, err := r.line()
	if err != nil {
		return nil, err
	}
	if line[0] == '-' {
		return bytes.Clone(line), nil
	}
	if string(line) != "*2\r\n" {
		return nil, ErrProtocol
	}
	var out bytes.Buffer
	out.WriteString("*2\r\n")
	bulk := func(limit int, exact bool) error {
		n, e := r.length('$')
		if e != nil {
			return e
		}
		if exact && n > limit {
			return ErrBudget
		}
		keep := min(n, limit)
		fmt.Fprintf(&out, "$%d\r\n", keep)
		if out.Len()+keep+2 > maxReply {
			return ErrBudget
		}
		b, e := r.bulk(n, keep)
		if e != nil {
			return e
		}
		out.Write(b)
		out.WriteString("\r\n")
		return nil
	}
	if err := bulk(20, true); err != nil {
		return nil, err
	}
	count, err := r.length('*')
	if err != nil {
		return nil, err
	}
	if count > 4096 {
		return nil, ErrBudget
	}
	fmt.Fprintf(&out, "*%d\r\n", count)
	for range count {
		if err := bulk(PageBytes+1, false); err != nil {
			return nil, err
		}
	}
	if r.Buffered() != 0 {
		return nil, ErrProtocol
	}
	return out.Bytes(), nil
}
