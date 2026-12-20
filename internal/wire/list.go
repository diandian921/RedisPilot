// gate:file list-projection
package wire

import (
	"bytes"
	"fmt"
	"io"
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

// One non-pipelined LRANGE, at most 16 items and one lookahead. Retain
// one byte past the item limit to distinguish omissions from exact hits.
func projectList(src io.Reader) ([]byte, error) {
	r := newProjection(src)
	line, e := r.line()
	if e != nil {
		return nil, e
	}
	if line[0] == '-' {
		return bytes.Clone(line), nil
	}
	count, e := arrayLength(line, '*')
	if e != nil {
		return nil, e
	}
	if count > ListWindow {
		return nil, ErrBudget
	}
	values := make([]string, 0, count)
	for i := range count {
		n, e := r.length('$')
		if e != nil {
			if e == ErrBudget && r.budget.N == 0 && i > 0 {
				return nil, &ListLimit{Prefix: values, More: true}
			}
			return nil, e
		}
		b, e := r.bulk(n, min(n, PageBytes+1))
		if e == ErrBudget {
			skip := n > PageBytes
			return nil, &ListLimit{Prefix: values, Skip: skip, More: !skip || i+1 < count || count == ListWindow}
		}
		if e != nil {
			return nil, e
		}
		values = append(values, string(b))
	}
	if r.Buffered() != 0 {
		return nil, ErrProtocol
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "*%d\r\n", count)
	for _, v := range values {
		fmt.Fprintf(&out, "$%d\r\n%s\r\n", len(v), v)
	}
	return out.Bytes(), nil
}
