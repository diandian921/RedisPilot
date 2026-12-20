package redis

import (
	"bytes"
	"errors"
	"net"
	"strconv"
)

// COUNT is a hint, especially for compact Hashes. The RESP2 decoder allocates
// a bulk string from its declared length before reading the body. Check the
// header before forwarding its newline, even across fragmented network reads.
const maxReply = 64 << 10

var ErrBudget = errors.New("reply exceeds read budget; narrow the query or select a field")

func Bounded(c net.Conn) net.Conn { return &LimitedConn{Conn: c, left: maxReply} }

type LimitedConn struct {
	net.Conn
	left   int
	header []byte
	body   int
}

func (c *LimitedConn) Write(p []byte) (int, error) {
	c.left = maxReply
	return c.Conn.Write(p)
}
func (c *LimitedConn) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrBudget
	}
	n, err := c.Conn.Read(p[:min(len(p), c.left)])
	if !c.Accept(p[:n]) {
		return 0, ErrBudget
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
			if err != nil || n < -1 || n > maxReply || line[0] == '*' && n > 4096 {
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
