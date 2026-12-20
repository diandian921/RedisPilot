package diagnosis

import "testing"

// gate:test ttl-boundaries
func TestTTLBoundaries(t *testing.T) {
	min, max := int64(0), int64(50)
	c := Checks{MinTTL: &min, MaxTTL: &max, Encoding: "utf8"}
	for ms, want := range map[int64]string{-1: "persistent", 0: "in_range", 50: "in_range", 51: "above_max"} {
		if got := c.Evaluate("string", &ms).TTL; got != want {
			t.Fatal(ms, got)
		}
	}
	min = 1
	var zero int64
	if c.Evaluate("string", &zero).TTL != "below_min" || c.Evaluate("string", nil).TTL != "unknown" || c.CheckValue("汉", 3) != "valid" || c.CheckValue("value", 3) != "changed" {
		t.Fatal("boundary")
	}
}
