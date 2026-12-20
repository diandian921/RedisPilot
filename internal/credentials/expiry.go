// gate:file expiry
package credentials

import (
	"errors"
	"time"
)

func Expiry(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err == nil && t.IsZero() {
		err = errors.New("zero expiry")
	}
	return t, err
}
func Valid(t, now time.Time) bool { return t.IsZero() || now.Before(t) }
