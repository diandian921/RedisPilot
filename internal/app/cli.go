// RedisPilot serves a read-only-by-default Redis MCP over stdio or HTTP.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	bundle "redispilot/internal/setup"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"
	"golang.org/x/term"
)

type quietLogger struct{}

func (quietLogger) Printf(context.Context, string, ...any) {}

func inputSecret() (string, error) {
	var b []byte
	var err error
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "Redis password: ")
		b, err = term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
	} else {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, 4098))
	}
	defer clear(b)
	value := strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
	if err != nil || len(value) == 0 || len(value) > 4096 || strings.ContainsAny(value, "\r\n") {
		return "", errSecret
	}
	return value, nil
}
func emit(out any, err error) error {
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

func run(ctx context.Context, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	global := flag.NewFlagSet("redispilot", flag.ContinueOnError)
	dir := global.String("dir", filepath.Join(home, ".redispilot"), "private state directory")
	global.Usage = func() {
		fmt.Fprintln(os.Stderr, "redispilot [-dir DIR] [serve|auto|local|status|doctor|setup|export|import|http|approve|add|list|test|rotate|update|remove|scan|inspect|read|write|delete|skill] [flags]")
	}
	if err = global.Parse(args); err != nil {
		return err
	}
	args = global.Args()
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "setup":
		return setup(*dir, args)
	case "auto", "local", "status", "doctor":
		return localCommand(ctx, *dir, cmd, args)
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var c Connection
	var d deployment
	var network httpConfig
	var readOnly, strict, redact bool
	var also []KeyInput
	var outDir, source, skillAction string
	var pages int
	var env, key, field, cursor string
	if cmd != "serve" && cmd != "http" && cmd != "export" && cmd != "list" && cmd != "skill" {
		f.StringVar(&c.Name, "name", "", "connection alias")
	}
	if cmd == "serve" || cmd == "http" || cmd == "write" || cmd == "delete" {
		f.StringVar(&d.writeID, "allow-write", "", "permit write for one stable connection ID")
		f.StringVar(&d.deleteID, "allow-delete", "", "permit deletion for one stable connection ID")
	}
	switch cmd {
	case "skill":
		f.StringVar(&skillAction, "action", "install", "install, check, update or rollback")
		f.StringVar(&outDir, "out", "", "explicit local skills root")
	case "write", "delete":
		f.StringVar(&c.Revision, "revision", "", "current revision from list")
		f.StringVar(&key, "key", "", "one literal key")
		if cmd == "write" {
			f.StringVar(&field, "field", "", "Hash field for hset, otherwise set a String. Value is read from stdin")
		}
	case "serve", "http":
		if cmd == "http" {
			network.flags(f)
		}
		f.BoolVar(&d.audit, "audit", false, "log tool outcome and duration to stderr")
		f.BoolVar(&d.noSkill, "no-skill", false, "disable Skill publication when installed locally")
		f.BoolVar(&d.interactive, "interactive", false, "trust client form elicitation for human approval")
		f.BoolVar(&d.manage, "manage", false, "expose local connection management")
	case "add", "approve", "import":
		if cmd == "import" {
			f.StringVar(&source, "file", "", "redacted JSON export")
		}
		f.BoolVar(&readOnly, "read-only", false, "explicitly prohibit temporary mutations")
		f.StringVar(&c.Address, "address", "", "host:port or absolute socket")
		f.Func("db", "fixed Redis DB (decimal)", func(input string) error {
			n, err := strconv.ParseUint(input, 10, 16)
			if err != nil {
				return errInvalid
			}
			c.DB = int(n)
			return nil
		})
		f.BoolVar(&c.TLS, "tls", false, "verify server using TLS")
		f.StringVar(&c.Prefix, "prefix", "", "mandatory literal key prefix")
		f.StringVar(&c.Auth, "auth", "", "none, env, or keychain (add or import)")
		f.StringVar(&env, "env", "", "approved REDISPILOT_SECRET_* variable")
		f.StringVar(&c.Username, "username", "", "Redis ACL username")
		f.StringVar(&c.Description, "description", "", "purpose")
	case "remove", "rotate", "update":
		f.StringVar(&c.Revision, "revision", "", "current revision from list")
		if cmd == "update" {
			f.StringVar(&c.Description, "description", "", "new description")
		}
	case "export", "list", "test":
	case "scan":
		f.StringVar(&c.Prefix, "prefix", "", "literal key prefix")
	case "read", "inspect":
		f.StringVar(&key, "key", "", "exact key")
		if cmd == "read" {
			f.StringVar(&field, "field", "", "optional Hash field")
		}
	default:
		global.Usage()
		return errInvalid
	}
	if cmd == "inspect" {
		f.Func("also", "additional alias=key to compare (repeat up to 15 times)", func(raw string) error {
			name, k, ok := strings.Cut(raw, "=")
			if !ok || len(also) >= 15 {
				return errInvalid
			}
			also = append(also, KeyInput{name, k})
			return nil
		})
	}
	if cmd == "list" || cmd == "scan" || cmd == "read" {
		f.BoolVar(&redact, "redact", false, "omit identifiers and content from output")
	}
	if cmd == "scan" || cmd == "read" {
		f.BoolVar(&strict, "strict", false, "fail if the last emitted page is incomplete")
		f.IntVar(&pages, "pages", 1, "maximum JSONL pages (1 to 512)")
	}
	if err = f.Parse(args); err != nil {
		return err
	}
	f.Visit(func(v *flag.Flag) {
		if v.Name == "field" && field == "" {
			err = errors.New("field must be nonempty when specified")
		}
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 || *dir == "" || (cmd != "serve" && cmd != "http" && cmd != "export" && cmd != "list" && cmd != "skill" && !aliasPattern.MatchString(c.Name)) {
		return errInvalid
	}
	if cmd == "skill" {
		if skillAction == "install" {
			return installSkill(outDir)
		}
		return bundle.Manage(outDir, skillAction, version, swapConfig)
	}
	if cmd == "import" {
		if err := verifyImport(source, c); err != nil {
			return err
		}
		readOnly = true
	}
	if readOnly {
		c.Access = locked
	}
	p, err := openPilot(*dir, systemVault{})
	if err != nil {
		return err
	}
	defer p.close()
	id := Identity{c.Name, c.Revision}
	switch cmd {
	case "http":
		return serveHTTP(ctx, p, d, network)
	case "serve":
		server, err := newServer(p, d)
		if err != nil {
			return err
		}
		return server.Run(ctx, &mcp.StdioTransport{})
	case "write", "delete":
		w := Write{Identity: id, Key: key, Action: cmd, Field: field}
		if cmd == "write" {
			w.Action = "set"
			if field != "" {
				w.Action = "hset"
			}
			b, err := io.ReadAll(io.LimitReader(os.Stdin, chunk+1))
			if err != nil || len(b) > chunk {
				return errInvalid
			}
			w.Value = string(b)
		}
		return emit(p.mutate(ctx, d, w, nil))
	case "export":
		items, err := p.list(ctx, false)
		return emit(exportConnections(items.Connections), err)
	case "list":
		if redact {
			rows, e := p.active(ctx)
			return emit(maskedCatalog(rows), e)
		}
		return emit(p.list(ctx, true))
	case "approve", "add", "import":
		var value string
		if c.Auth == "keychain" {
			if env != "" || cmd == "approve" {
				return errInvalid
			}
			value, err = inputSecret()
			if err != nil {
				return err
			}
		}
		return emit(p.create(ctx, newRecord(c, env), value, cmd == "approve"))
	case "test", "rotate":
		r, err := p.db.get(ctx, c.Name, false)
		if err != nil {
			return err
		}
		if cmd == "test" {
			return emit(r.Connection, p.probe(ctx, r, ""))
		}
		if id.Revision != r.Revision {
			return errConflict
		}
		var value string
		if r.Auth == "keychain" {
			value, err = inputSecret()
			if err != nil {
				return err
			}
		}
		return emit(p.rotate(ctx, id, value))
	case "update":
		return emit(p.update(ctx, Update{id, c.Description}))
	case "remove":
		return emit(p.remove(ctx, id))
	case "inspect":
		return emit(p.compare(ctx, Inspect{KeyInput{c.Name, key}, also}))
	case "read", "scan":
		// Cursors belong to one process. Bound the whole CLI request too.
		if pages < 1 || pages > 512 {
			return errInvalid
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for range pages {
			var out Page
			if cmd == "read" {
				out, err = p.read(ctx, Read{KeyInput{c.Name, key}, field, cursor})
			} else {
				out, err = p.scan(ctx, Scan{c.Name, c.Prefix, cursor})
			}
			if err != nil {
				return err
			}
			cursor = out.Cursor
			out.Cursor = ""
			if err = emit(out.mask(redact), nil); err != nil || cursor == "" {
				return err
			}
		}
		if strict {
			return errors.New("result truncated; raise -pages or narrow the query")
		}
		return nil
	}
	return errInvalid
}
func Main() {
	redis.SetLogger(quietLogger{})
	if err := run(context.Background(), os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "RedisPilot:", err)
		os.Exit(1)
	}
}
