package app

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"time"
)

const version = "1.2.2"

var errIdentity = errors.New("local service identity or settings mismatch; verify private state, binary version, permissions and credential environment")
var errOffline = errors.New("local service offline; start local or use auto")

type localOptions struct {
	deployment
	manual, background bool
	idle               time.Duration
}
type health struct {
	Mode     string `json:"mode"`
	State    string `json:"state"`
	Version  string `json:"version"`
	PID      int    `json:"pid,omitempty"`
	Sessions int    `json:"sessions"`
	Idle     string `json:"idle,omitempty"`
	Advice   string `json:"advice,omitempty"`
}

func localCommand(ctx context.Context, dir, cmd string, args []string) error {
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var o localOptions
	var target, clients string
	var all bool
	if cmd == "doctor" {
		f.StringVar(&target, "name", "", "probe one Redis alias")
		f.BoolVar(&all, "all", false, "probe all registered Redis targets")
		f.StringVar(&clients, "clients", "", "check HTTP grant expiry offline")
	}
	if cmd == "auto" || cmd == "local" {
		f.DurationVar(&o.idle, "idle", 5*time.Minute, "auto service idle timeout")
		f.BoolVar(&o.manage, "manage", false, "enable connection management")
		f.BoolVar(&o.interactive, "interactive", false, "trust approval forms")
		f.StringVar(&o.writeID, "allow-write", "", "allow write for one ID")
		f.StringVar(&o.deleteID, "allow-delete", "", "allow deletion for one ID")
		if cmd == "auto" {
			f.BoolVar(&o.manual, "manual", false, "connect only to a manually started local service")
			f.BoolVar(&o.noSkill, "no-skill", false, "disable MCP skill")
		} else {
			f.BoolVar(&o.background, "background", false, "use automatic lifecycle")
		}
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if dir == "" || f.NArg() != 0 {
		return errInvalid
	}
	if cmd == "doctor" && f.NFlag() > 0 {
		if f.NFlag() != 1 {
			return errInvalid
		}
		if clients != "" {
			return grantHealth(clients, time.Now())
		}
		if !all && !aliasPattern.MatchString(target) {
			return errInvalid
		}
		return targetHealth(ctx, dir, target)
	}
	if cmd == "doctor" || cmd == "status" {
		report, err := diagnose(dir)
		if cmd == "doctor" && err != nil {
			report.Advice = err.Error()
		}
		if e := emit(report, nil); e != nil {
			return e
		}
		if cmd == "doctor" {
			return err
		}
		return nil
	}
	if o.idle < time.Second || o.idle > 24*time.Hour {
		return errors.New("idle must be between 1s and 24h")
	}
	if cmd == "local" {
		return runLocal(ctx, dir, o)
	}
	c, err := attach(ctx, dir, o)
	if err != nil {
		return err
	}
	defer c.Close()
	// Forward each byte only once. A broken service ends this session.
	go func() { io.Copy(c, os.Stdin); c.Close() }()
	_, err = io.Copy(os.Stdout, c)
	if errors.Is(err, os.ErrClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
