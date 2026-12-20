package wire

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// gate:test list-projection
func TestListProjection(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want error
	}{
		{"", io.EOF}, {"*18\r\n", ErrBudget}, {"*x\r\n", ErrProtocol}, {"*1\r\n:1\r\n", ErrProtocol},
		{"*1\r\n", io.EOF}, {"*1\r\n$2\r\na", io.ErrUnexpectedEOF}, {"*1\r\n$2200\r\n" + strings.Repeat("b", 2100), io.EOF},
		{"*1\r\n$0\r\n!!", ErrProtocol}, {"*0\r\njunk", ErrProtocol}, {"*1\n", ErrProtocol},
	} {
		if _, e := projectList(strings.NewReader(tc.raw)); e != tc.want {
			t.Fatalf("expected %v, got %v", tc.want, e)
		}
	}
	for _, raw := range []string{"*0\r\n", "-NOPERM read refused\r\n", "*2\r\n$0\r\n\r\n$3\r\n\x00\r\n\r\n"} {
		got, e := projectList(iotest.OneByteReader(strings.NewReader(raw)))
		if e != nil || string(got) != raw {
			t.Fatal("unexpected projection", e)
		}
	}
	frame := func(n int) string { return fmt.Sprintf("*2\r\n$%d\r\n%s\r\n", n, strings.Repeat("x", n)) }
	raw := frame(70000) + "$2\r\nok\r\n"
	got, e := projectList(iotest.OneByteReader(strings.NewReader(raw)))
	if e != nil || bytes.Count(got, []byte("x")) != PageBytes+1 || !bytes.HasSuffix(got, []byte("$2\r\nok\r\n")) {
		t.Fatal("lost follower", e)
	}
	for _, tc := range []struct {
		head string
		skip bool
		more bool
	}{
		{"*2\r\n$1\r\na\r\n$2000000\r\n", true, false},
		{frame(ScanBytes-24) + "$32\r\n", false, true},
		{frame(ScanBytes-16) + "$4\r\n", false, true},
	} {
		_, e = projectList(strings.NewReader(tc.head))
		var limit *ListLimit
		if !errors.As(e, &limit) || !errors.Is(e, ErrBudget) || e.Error() != ErrBudget.Error() || limit.Skip != tc.skip || limit.More != tc.more || len(limit.Prefix) != 1 {
			t.Fatal("unsafe next rank", e)
		}
	}
}
