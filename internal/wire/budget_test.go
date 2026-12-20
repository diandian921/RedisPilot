package wire

import (
	"errors"
	"testing"
)

// gate:test stream-limit-header
func TestStreamLimitHeader(t *testing.T) {
	const valid = "*1\r\n*2\r\n$3\r\n7-9\r\n*2\r\n"
	for _, s := range []string{"", "*2\r\n*2\r\n$3\r\n7-9\r\n*2\r\n", "*1\r\n*2\r\n$3", "*1\r\n*2\r\n$4\r\n7-9\r\n*2\r\n", "*1\r\n*2\r\n$3\r\n789\r\n*2\r\n", "*1\r\n*2\r\n$3\r\n7-x\r\n*2\r\n", valid} {
		for n := 0; n <= len(s); n++ {
			c := &LimitedConn{prefix: []byte(s[:n])}
			e := c.budgetError()
			var limit *StreamLimit
			if !errors.Is(e, ErrBudget) || e.Error() != ErrBudget.Error() {
				t.Fatal("unsafe error")
			}
			if errors.As(e, &limit) {
				if s != valid || n < len(valid)-3 || limit.Millis != 7 || limit.Seq != 9 {
					t.Fatal(n)
				}
			} else if s == valid && n == len(valid) {
				t.Fatal("missing continuation")
			}
		}
	}
}
