// gate:file reply-budget
package wire

import (
	"bytes"
	"errors"
	"net"
	"strconv"
)

// COUNT is a hint, especially for compact Hashes. The RESP2 decoder allocates
// a bulk string from its declared length before reading the body. Check the
// header before forwarding its newline, even across fragmented network reads.
const MaxField = 128 << 10
const maxReply = 64 << 10

var ErrBudget = errors.New("reply exceeds bounded read or scan limit; narrow the prefix or select a field")

func Bounded(c net.Conn) net.Conn { return &LimitedConn{Conn: c, left: maxReply} }

type LimitedConn struct {
	net.Conn
	left      int
	scan      bool
	list      bool
	projected []byte
	field     bool
	header    []byte
	body      int
	stream    bool
	prefix    []byte
}

func (c *LimitedConn) Write(p []byte) (int, error) {
	c.left = maxReply
	cmd := command(p)
	c.list = cmd == "lrange"
	c.scan = cmd == "hscan" || cmd == "sscan" || cmd == "scan"
	c.projected = nil
	// Only explicit single-field pagination uses HMGET.
	c.field = cmd == "hmget" && bytes.HasPrefix(p, []byte("*3\r\n"))
	if c.field {
		c.left = MaxField + 64
	}
	c.stream = bytes.HasPrefix(p, []byte("*6\r\n$6\r\nXRANGE\r\n"))
	c.prefix = nil
	return c.Conn.Write(p)
}
func (c *LimitedConn) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, c.budgetError()
	}
	if c.scan || c.list {
		project := projectScan
		if c.list {
			project = projectList
		}
		c.scan, c.list = false, false
		b, e := project(c.Conn)
		if e != nil {
			return 0, e
		}
		c.projected = b
	}
	if len(c.projected) > 0 {
		n := copy(p, c.projected)
		c.projected = c.projected[n:]
		c.left -= n
		return n, nil
	}
	n, err := c.Conn.Read(p[:min(len(p), c.left)])
	if c.stream && len(c.prefix) < 64 {
		c.prefix = append(c.prefix, p[:min(n, 64-len(c.prefix))]...)
	}
	if !c.Accept(p[:n]) {
		return 0, c.budgetError()
	}
	c.left -= n
	return n, err
}
func (c *LimitedConn) Accept(data []byte) bool {
	for len(data) > 0 {
		if c.body > 0 {
			skip := min(c.body, len(data))
			c.body -= skip
			data = data[skip:]
			continue
		}
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			c.header = append(c.header, data...)
			return true
		}
		c.header = append(c.header, data[:i]...)
		line := bytes.TrimSuffix(c.header, []byte{'\r'})
		data = data[i+1:]
		if len(line) > 1 && (line[0] == '$' || line[0] == '*') {
			n, err := strconv.Atoi(string(line[1:]))
			if err != nil || n < -1 || n > maxReply && !(c.field && n <= MaxField) || line[0] == '*' && n > 4096 {
				return false
			}
			if line[0] == '$' && n >= 0 {
				c.body = n + 2
			}
		}
		c.header = c.header[:0]
	}
	return true
}

// A failed singleton XRANGE can still establish a safe continuation. Only
// expose the two validated ID components internally, never the reply body.
type StreamLimit struct{ Millis, Seq uint64 }

func (*StreamLimit) Error() string { return ErrBudget.Error() }
func (*StreamLimit) Unwrap() error { return ErrBudget }

func (c *LimitedConn) budgetError() error {
	const header = "*1\r\n*2\r\n$"
	if !bytes.HasPrefix(c.prefix, []byte(header)) {
		return ErrBudget
	}
	size, tail, ok := bytes.Cut(c.prefix[len(header):], []byte("\r\n"))
	if !ok {
		return ErrBudget
	}
	id, rest, ok := bytes.Cut(tail, []byte("\r\n"))
	if !ok || string(size) != strconv.Itoa(len(id)) || !bytes.HasPrefix(rest, []byte("*")) {
		return ErrBudget
	}
	ms, seq, ok := bytes.Cut(id, []byte("-"))
	if !ok {
		return ErrBudget
	}
	a, e := strconv.ParseUint(string(ms), 10, 64)
	b, f := strconv.ParseUint(string(seq), 10, 64)
	if e != nil || f != nil {
		return ErrBudget
	}
	return &StreamLimit{a, b}
}
