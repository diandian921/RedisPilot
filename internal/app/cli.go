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
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"
	"golang.org/x/term"

	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/registry"
	bundle "github.com/diandian921/RedisPilot/internal/setup"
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
		fmt.Fprintln(os.Stderr, "redispilot [-dir DIR] [serve|auto|local|status|doctor|setup|export|import|http|approve|add|migrate|list|test|rotate|update|remove|scan|inspect|read|write|delete|skill] [flags]")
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
	var options commandOptions
	if err := options.parse(cmd, *dir, args, global.Usage); err != nil {
		return err
	}
	return options.execute(ctx, *dir, cmd)
}

func (o commandOptions) execute(ctx context.Context, dir, cmd string) error {
	if cmd == "skill" {
		if o.skillAction == "install" {
			return installSkill(o.outDir)
		}
		return bundle.Manage(o.outDir, o.skillAction, version, swapConfig)
	}
	if cmd == "import" {
		if err := verifyImport(o.source, o.connection); err != nil {
			return err
		}
		o.readOnly = true
	}
	if o.readOnly {
		o.connection.Access = locked
	}
	p, err := openPilot(dir, systemVault{})
	if err != nil {
		return err
	}
	defer p.close()
	id := Identity{o.connection.Name, o.connection.Revision}
	switch cmd {
	case "http":
		return serveHTTP(ctx, p, o.deployment, o.network)
	case "serve":
		server, err := newServer(p, o.deployment)
		if err != nil {
			return err
		}
		return server.Run(ctx, &mcp.StdioTransport{})
	case "write", "delete":
		return o.mutation(ctx, p, cmd, id)
	case "export":
		items, err := p.list(ctx, false)
		return emit(exportConnections(items.Connections), err)
	case "list":
		return o.listConnections(ctx, p)
	case "approve", "add", "import":
		return o.registerConnection(ctx, p, cmd)
	case "migrate":
		return o.migrate(ctx, p, id)
	case "test", "rotate":
		return o.checkCredential(ctx, p, cmd, id)
	case "update":
		return emit(p.update(ctx, Update{id, o.connection.Description}))
	case "remove":
		return emit(p.remove(ctx, id))
	case "inspect":
		return emit(p.inspectTool(ctx, inspectOptions{Inspect: Inspect{KeyInput{o.connection.Name, o.key}, o.also}, Checks: o.checks}))
	case "read", "scan":
		return o.paginate(ctx, p, cmd)
	}
	return errInvalid
}

func (o commandOptions) paginate(ctx context.Context, p *pilot, cmd string) error {
	var err error
	var cursor string
	// Cursors belong to one process. Bound the whole CLI request too.
	if o.pages < 1 || o.pages > 512 {
		return errInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	skipped := 0
	for range o.pages {
		var out Page
		if cmd == "read" {
			out, err = p.readPage(ctx, readOptions{Read: Read{KeyInput{o.connection.Name, o.key}, o.field, cursor}, FieldPages: o.fieldPages, FieldsOnly: o.fieldsOnly, StreamCount: o.streamCount})
		} else {
			out, err = p.scan(ctx, Scan{o.connection.Name, o.scanPrefix, cursor})
		}
		if err != nil {
			return err
		}
		cursor = out.Cursor
		out.Cursor = ""
		skipped += out.Skipped
		if err = emit(out.Mask(o.redact), nil); err != nil {
			return err
		}
		if cursor == "" {
			break
		}
	}
	if o.strict && skipped > 0 {
		return fmt.Errorf("incomplete result: %d items skipped", skipped)
	}
	if o.strict && cursor != "" {
		return errors.New("result truncated; raise -pages or narrow the query")
	}
	return nil
}
func Main() {
	redis.SetLogger(quietLogger{})
	if err := run(context.Background(), os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "RedisPilot:", err)
		os.Exit(1)
	}
}

func (o commandOptions) mutation(ctx context.Context, p *pilot, cmd string, id Identity) error {
	w := Write{Identity: id, Key: o.key, Action: policy.Action(cmd), Field: o.field}
	if cmd == "write" {
		w.Action = policy.Set
		if o.field != "" {
			w.Action = policy.HSet
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, chunk+1))
		if err != nil || len(b) > chunk {
			return errInvalid
		}
		w.Value = string(b)
	}
	return emit(p.mutate(ctx, o.deployment, w, nil))
}

func (o commandOptions) listConnections(ctx context.Context, p *pilot) error {
	if o.redact {
		rows, e := p.active(ctx)
		return emit(maskedCatalog(rows), e)
	}
	return emit(p.list(ctx, true))
}

func (o commandOptions) registerConnection(ctx context.Context, p *pilot, cmd string) error {
	var value string
	var err error
	r := newRecord(o.connection, o.env)
	if err = r.validate(); err != nil {
		return err
	}
	if o.connection.Auth == registry.Keychain {
		if o.env != "" || cmd == "approve" {
			return errInvalid
		}
		value, err = inputSecret()
		if err != nil {
			return err
		}
	}
	return emit(p.create(ctx, r, value, cmd == "approve"))
}

func (o commandOptions) checkCredential(ctx context.Context, p *pilot, cmd string, id Identity) error {
	r, err := p.db.get(ctx, o.connection.Name, false)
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
	if r.Auth == registry.Keychain {
		value, err = inputSecret()
		if err != nil {
			return err
		}
	}
	return emit(p.rotate(ctx, id, value))
}
