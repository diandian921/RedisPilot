// gate:file scan-projection
package wire

import (
	"bufio"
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
	r := bufio.NewReader(io.LimitReader(src, ScanBytes))
	line, err := r.ReadSlice('\n')
	if err != nil || !bytes.HasSuffix(line, []byte("\r\n")) {
		return nil, ErrBudget
	}
	if line[0] == '-' {
		return bytes.Clone(line), nil
	} // includes ACL and NOVALUES errors
	if string(line) != "*2\r\n" {
		return nil, ErrBudget
	}
	length := func(kind byte) int {
		b, e := r.ReadSlice('\n')
		if e != nil || len(b) < 4 || b[0] != kind || b[len(b)-2] != '\r' {
			return -1
		}
		n, e := strconv.ParseUint(string(b[1:len(b)-2]), 10, 32)
		if e != nil || n > ScanBytes {
			return -1
		}
		return int(n)
	}
	var out bytes.Buffer
	out.WriteString("*2\r\n")
	bulk := func(maxSize int, exact bool) bool {
		n := length('$')
		if n < 0 || exact && n > maxSize {
			return false
		}
		keep := min(n, maxSize)
		fmt.Fprintf(&out, "$%d\r\n", keep)
		if out.Len()+keep+2 > maxReply {
			return false
		}
		if _, e := io.CopyN(&out, r, int64(keep)); e != nil {
			return false
		}
		if _, e := io.CopyN(io.Discard, r, int64(n-keep)); e != nil {
			return false
		}
		var end [2]byte
		if _, e := io.ReadFull(r, end[:]); e != nil || string(end[:]) != "\r\n" {
			return false
		}
		out.Write(end[:])
		return true
	}
	if !bulk(20, true) {
		return nil, ErrBudget
	}
	count := length('*')
	if count < 0 || count > 4096 {
		return nil, ErrBudget
	}
	fmt.Fprintf(&out, "*%d\r\n", count)
	for range count {
		if !bulk(PageBytes+1, false) {
			return nil, ErrBudget
		}
	}
	if r.Buffered() != 0 {
		return nil, ErrBudget
	}
	return out.Bytes(), nil
}
