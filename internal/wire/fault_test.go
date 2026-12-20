package wire

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

// gate:test projection-failures
func TestProjectionFailures(t *testing.T) {
	for _, tc := range []struct {
		project func(io.Reader) ([]byte, error)
		head    string
	}{{projectScan, "*2\r\n$1\r\n0\r\n*1\r\n"}, {projectList, "*1\r\n"}} {
		data := tc.head + "$4\r\nabcd\r\n"
		for _, cause := range []error{os.ErrDeadlineExceeded, io.ErrUnexpectedEOF} {
			for off := 0; off < len(data); off++ {
				b, err := tc.project(io.MultiReader(strings.NewReader(data[:off]), iotest.ErrReader(cause)))
				if b != nil || !errors.Is(err, cause) || errors.Is(err, ErrBudget) {
					t.Errorf("cut at %d: expected %v, got %v", off, cause, err)
					break
				}
			}
			b, err := tc.project(io.MultiReader(strings.NewReader(tc.head+"$6000\r\n"+strings.Repeat("x", 3500)), iotest.ErrReader(cause)))
			if b != nil || !errors.Is(err, cause) {
				t.Errorf("discard lost cause: %v", err)
			}
		}
	}
}
