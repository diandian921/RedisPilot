// gate:file list-projection
package wire

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
)

// A list has absolute ranks. If a complete bulk header proves an item
// cannot fit, the caller can continue without re-reading earlier ranks.
// Do not include data in the error text or reuse a partially drained socket.
type ListLimit struct {
	Prefix []string
	Skip   bool
	More   bool
}

func (*ListLimit) Error() string { return ErrBudget.Error() }
func (*ListLimit) Unwrap() error { return ErrBudget }

// The last requested rank is lookahead. Filling the request never
// proves the list ended, including when that last item was over budget.
const ListWindow = 17

func arrayLength(line []byte, kind byte) (int, error) {
	if len(line) < 4 || line[0] != kind || !bytes.HasSuffix(line, []byte("\r\n")) {
		return 0, ErrBudget
	}
	n, e := strconv.ParseUint(string(line[1:len(line)-2]), 10, 31)
	if e != nil {
		return 0, ErrBudget
	}
	return int(n), nil
}

// One non-pipelined LRANGE, at most 16 items and one lookahead. Retain
// one byte past the item limit to distinguish omissions from exact hits.
func projectList(src io.Reader) ([]byte, error) {
	budget := &io.LimitedReader{R: src, N: ScanBytes}
	r := bufio.NewReader(budget)
	line, e := r.ReadSlice('\n')
	if e != nil {
		return nil, ErrBudget
	}
	if line[0] == '-' && bytes.HasSuffix(line, []byte("\r\n")) {
		return bytes.Clone(line), nil
	}
	count, e := arrayLength(line, '*')
	if e != nil || count > ListWindow {
		return nil, ErrBudget
	}
	values := make([]string, 0, count)
	for i := range count {
		line, e = r.ReadSlice('\n')
		if e != nil {
			if budget.N == 0 && i > 0 {
				return nil, &ListLimit{Prefix: values, More: true}
			}
			return nil, ErrBudget
		}
		n, e := arrayLength(line, '$')
		if e != nil {
			return nil, e
		}
		if int64(n)+2 > budget.N+int64(r.Buffered()) {
			skip := n > PageBytes
			return nil, &ListLimit{Prefix: values, Skip: skip, More: !skip || i+1 < count || count == ListWindow}
		}
		b := make([]byte, min(n, PageBytes+1))
		if _, e = io.ReadFull(r, b); e != nil {
			return nil, ErrBudget
		}
		if _, e = r.Discard(n - len(b)); e != nil {
			return nil, ErrBudget
		}
		var end [2]byte
		if _, e = io.ReadFull(r, end[:]); e != nil || string(end[:]) != "\r\n" {
			return nil, ErrBudget
		}
		values = append(values, string(b))
	}
	if r.Buffered() != 0 {
		return nil, ErrBudget
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "*%d\r\n", count)
	for _, v := range values {
		fmt.Fprintf(&out, "$%d\r\n%s\r\n", len(v), v)
	}
	return out.Bytes(), nil
}
