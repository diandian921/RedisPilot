// gate:file projection-reader
package wire

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
)

var ErrProtocol = errors.New("invalid Redis response framing")

// Keep synthetic EOF at the byte ceiling distinct from transport failures.
// Only validated lengths, never a partial read, justify skipping a List rank.
type projection struct {
	*bufio.Reader
	budget *io.LimitedReader
}

func newProjection(src io.Reader) projection {
	b := &io.LimitedReader{R: src, N: ScanBytes}
	return projection{bufio.NewReader(b), b}
}

func (r projection) line() ([]byte, error) {
	b, err := r.ReadSlice('\n')
	if err != nil {
		if err == bufio.ErrBufferFull || err == io.EOF && r.budget.N == 0 {
			return nil, ErrBudget
		}
		return nil, err
	}
	if !bytes.HasSuffix(b, []byte("\r\n")) {
		return nil, ErrProtocol
	}
	return b, nil
}

func arrayLength(line []byte, kind byte) (int, error) {
	if len(line) < 4 || line[0] != kind {
		return 0, ErrProtocol
	}
	n, err := strconv.ParseUint(string(line[1:len(line)-2]), 10, 31)
	if err != nil {
		return 0, ErrProtocol
	}
	return int(n), nil
}

func (r projection) length(kind byte) (int, error) {
	line, err := r.line()
	if err != nil {
		return 0, err
	}
	return arrayLength(line, kind)
}

func (r projection) bulk(n, keep int) ([]byte, error) {
	if int64(n)+2 > r.budget.N+int64(r.Buffered()) {
		return nil, ErrBudget
	}
	b := make([]byte, keep)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	if _, err := r.Discard(n - keep); err != nil {
		return nil, err
	}
	var end [2]byte
	if _, err := io.ReadFull(r, end[:]); err != nil {
		return nil, err
	}
	if string(end[:]) != "\r\n" {
		return nil, ErrProtocol
	}
	return b, nil
}
