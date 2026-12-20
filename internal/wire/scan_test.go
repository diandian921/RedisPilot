package wire

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"
)

// gate:test scan-projection
func TestScanProjection(t *testing.T) {
	const start = "*2\r\n$1\r\n0\r\n*1\r\n"
	for _, s := range []string{"", "?\r\n", "*2\r\n$30\r\n", "*2\r\n$1\r\n0\r\n*4097\r\n", start + "$-1\r\n", start + "$4\r\nabc", start + "$2\r\nabxx", start + "$1\r\nA\r\nx", start + "$9999999\r\n", start + "$3000\r\n" + strings.Repeat("x", 2100), strings.Replace(start, "*1", "*36", 1) + strings.Repeat("$2048\r\n"+strings.Repeat("x", 2048)+"\r\n", 36)} {
		if _, e := projectScan(strings.NewReader(s)); e == nil {
			t.Fatal("accepted bad scan")
		}
	}
	for _, n := range []int{0, 512, 2048, 2049, 70000} {
		s := fmt.Sprintf("%s$%d\r\n%s\r\n", start, n, strings.Repeat("v", n))
		got, e := projectScan(iotest.OneByteReader(strings.NewReader(s)))
		if e != nil || bytes.Count(got, []byte("v")) != min(n, 2049) {
			t.Fatal(n, e)
		}
	}
	for _, cmd := range []string{"", "*2\r\n$4\r\nscan", "*2\r\n$5\r\nscan\r\n", "*1\r\n$3\r\nGET\r\n$4\r\nscan\r\n"} {
		if command([]byte(cmd)) == "scan" {
			t.Fatal("wrong command")
		}
	}
}
