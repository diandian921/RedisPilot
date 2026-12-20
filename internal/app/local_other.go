//go:build !darwin && !linux

package app

import (
	"context"
	"errors"
	"net"
)

var unsupported = errors.New("use serve or http on this platform")

func runLocal(context.Context, string, localOptions) error           { return unsupported }
func attach(context.Context, string, localOptions) (net.Conn, error) { return nil, unsupported }
func diagnose(string) (health, error) {
	return health{Mode: "local", State: "unsupported", Version: version}, unsupported
}
