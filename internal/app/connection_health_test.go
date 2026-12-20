package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/wire"
)

type redisFailure string

func (e redisFailure) Error() string { return string(e) }
func (redisFailure) RedisError()     {}

// gate:test connection-health
func TestConnectionHealth(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{nil, "ok"}, {os.ErrDeadlineExceeded, "timeout"}, {context.Canceled, "canceled"},
		{&net.DNSError{Name: "private", Err: "bad"}, "dns"},
		{&net.OpError{Op: "dial", Err: errors.New("private")}, "connect"},
		{io.EOF, "disconnected"}, {io.ErrUnexpectedEOF, "disconnected"},
		{redisFailure("ERR private"), "server"}, {redisFailure("NOPERM private"), "denied"},
		{redisFailure("WRONGPASS private"), "authentication"},
		{errors.New("private"), "error"}, {wire.ErrProtocol, "protocol"}, {wire.ErrBudget, "budget"},
	} {
		state, code := healthStatus(classify(tc.err))
		if code != tc.code || strings.Contains(state, "private") {
			t.Fatal(code, state, tc.code)
		}
	}
	state, code := healthStatus(fmt.Errorf("private: %w", errSecret))
	if code != "credential" || strings.Contains(state, "private") {
		t.Fatal("credential details escaped")
	}
	for _, cmd := range []string{"SCAN", "SSCAN", "HSCAN", "LRANGE", "GETRANGE"} {
		t.Run(cmd, func(t *testing.T) {
			raw, server := net.Pipe()
			defer raw.Close()
			defer server.Close()
			c := wire.Bounded(raw)
			req := fmt.Sprintf("*1\r\n$%d\r\n%s\r\n", len(cmd), cmd)
			go func() { _, _ = io.CopyN(io.Discard, server, int64(len(req))) }()
			check(t, c.SetWriteDeadline(time.Now().Add(2*time.Second)))
			_, err := io.WriteString(c, req)
			check(t, err)
			check(t, c.SetReadDeadline(time.Now().Add(-time.Second)))
			_, err = c.Read(make([]byte, 64))
			if classify(err) != errTimeout {
				t.Fatal(cmd, err)
			}
		})
	}
}

// gate:test legacy-grants
func TestLegacyGrants(t *testing.T) {
	const hex = "123456789abcdef0123456789abcdef0"
	const uuid = "12345678-9abc-def0-1234-56789abcdef0"
	for _, id := range []string{strings.ToUpper(hex), hex[:31], "z" + hex[1:], "{" + uuid + "}", "urn:uuid:" + uuid} {
		if _, ok := policy.Parse(id + ":read"); ok {
			t.Fatal("invalid grant accepted")
		}
	}
	grants, ok := policy.Parse(hex + ":inspect," + uuid + ":scan")
	if !ok || !grants.Allows(hex, policy.Inspect) || grants.Allows(hex, policy.Read) || !grants.Allows(uuid, policy.Scan) {
		t.Fatal("distinct IDs aliased")
	}
}
