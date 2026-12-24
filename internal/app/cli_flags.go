package app

import (
	"errors"
	"flag"
	"strconv"
	"strings"

	"github.com/diandian921/RedisPilot/internal/diagnosis"
	"github.com/diandian921/RedisPilot/internal/registry"
)

type commandOptions struct {
	connection                           Connection
	deployment                           deployment
	network                              httpConfig
	fieldPages, apply                    bool
	readOnly, strict, redact, fieldsOnly bool
	streamCount                          int
	also                                 []KeyInput
	outDir, source, skillAction          string
	pages                                int
	scanPrefix                           string
	env, key, field                      string

	checks diagnosis.Checks
}

func (o *commandOptions) parse(cmd, dir string, args []string, usage func()) error {
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	if err := o.bind(f, cmd, usage); err != nil {
		return err
	}
	var err error
	if err = f.Parse(args); err != nil {
		return err
	}
	f.Visit(func(v *flag.Flag) {
		if v.Name == "stream-count" && (o.streamCount < 1 || o.streamCount > pageItems) {
			err = errors.New("stream-count must be 1 to 16")
		}
		if v.Name == "field" && o.field == "" {
			err = errors.New("field must be nonempty when specified")
		}
	})
	if err != nil {
		return err
	}
	if f.NArg() != 0 || dir == "" || (cmd != "serve" && cmd != "http" && cmd != "export" && cmd != "list" && cmd != "skill" && !aliasPattern.MatchString(o.connection.Name)) {
		return errInvalid
	}
	return o.checks.Validate()
}
func (o *commandOptions) bind(f *flag.FlagSet, cmd string, usage func()) error {
	if cmd != "serve" && cmd != "http" && cmd != "export" && cmd != "list" && cmd != "skill" {
		f.StringVar(&o.connection.Name, "name", "", "connection alias")
	}
	if cmd == "serve" || cmd == "http" || cmd == "write" || cmd == "delete" {
		f.StringVar(&o.deployment.writeID, "allow-write", "", "permit write for one stable connection ID")
		f.StringVar(&o.deployment.deleteID, "allow-delete", "", "permit deletion for one stable connection ID")
	}
	if cmd == "add" || cmd == "migrate" {
		f.BoolVar(&o.connection.PrivatePlaintext, "allow-private-plaintext", false, "send password and data without TLS to one fixed private IPv4:port (read-only keychain only)")
	}
	switch cmd {
	case "migrate":
		f.StringVar(&o.connection.Revision, "revision", "", "current socket revision from list")
		f.StringVar(&o.connection.Address, "address", "", "new private IPv4:port")
		f.StringVar(&o.connection.Username, "username", "", "Redis ACL username")
		f.BoolVar(&o.apply, "apply", false, "replace socket after credential check, issue a new connection ID (default: preview)")
	case "skill":
		f.StringVar(&o.skillAction, "action", "install", "install, check, update or rollback")
		f.StringVar(&o.outDir, "out", "", "explicit local skills root")
	case "write", "delete":
		f.StringVar(&o.connection.Revision, "revision", "", "current revision from list")
		f.StringVar(&o.key, "key", "", "one literal key")
		if cmd == "write" {
			f.StringVar(&o.field, "field", "", "Hash field for hset, otherwise set a String. Value is read from stdin")
		}
	case "serve", "http":
		if cmd == "http" {
			o.network.flags(f)
		}
		f.BoolVar(&o.deployment.audit, "audit", false, "log tool outcome and duration to stderr")
		f.BoolVar(&o.deployment.noSkill, "no-skill", false, "disable Skill publication when installed locally")
		f.BoolVar(&o.deployment.interactive, "interactive", false, "trust client form elicitation for human approval")
		f.BoolVar(&o.deployment.manage, "manage", false, "expose local connection management")
	case "add", "approve", "import":
		if cmd == "import" {
			f.StringVar(&o.source, "file", "", "redacted JSON export (import forces read-only access)")
		}
		f.BoolVar(&o.readOnly, "read-only", false, "explicitly prohibit temporary mutations")
		f.StringVar(&o.connection.Address, "address", "", "host:port or absolute socket")
		f.Func("db", "fixed Redis DB (decimal)", func(input string) error {
			n, err := strconv.ParseUint(input, 10, 16)
			if err != nil {
				return errInvalid
			}
			o.connection.DB = int(n)
			return nil
		})
		f.BoolVar(&o.connection.TLS, "tls", false, "verify server using TLS")
		f.StringVar(&o.connection.Prefix, "prefix", "", "mandatory literal key prefix")
		f.Func("auth", "none, env, or keychain (add or import)", func(v string) error { o.connection.Auth = registry.AuthMethod(v); return nil })
		f.StringVar(&o.env, "env", "", "approved REDISPILOT_SECRET_* variable")
		f.StringVar(&o.connection.Username, "username", "", "Redis ACL username")
		f.StringVar(&o.connection.Description, "description", "", "purpose")
	case "remove", "rotate", "update":
		f.StringVar(&o.connection.Revision, "revision", "", "current revision from list")
		if cmd == "update" {
			f.StringVar(&o.connection.Description, "description", "", "new description")
		}
	case "export", "list", "test":
	case "scan":
		f.StringVar(&o.scanPrefix, "prefix", "", "literal key prefix (standalone Redis only, requires mode verification)")
	case "read", "inspect":
		f.StringVar(&o.key, "key", "", "exact key")
		if cmd == "read" {
			f.StringVar(&o.field, "field", "", "optional Hash field")
			f.BoolVar(&o.fieldPages, "field-pages", false, "page one selected Hash field up to 128 KiB (requires HMGET)")
			f.BoolVar(&o.fieldsOnly, "fields-only", false, "return Hash field names only")
			f.IntVar(&o.streamCount, "stream-count", 0, "return Stream records in batches of 1 to 16")
		}
	default:
		usage()
		return errInvalid
	}
	if cmd == "inspect" {
		o.bindChecks(f)
		f.Func("also", "additional alias=key to compare (repeat up to 15 times)", func(raw string) error {
			name, k, ok := strings.Cut(raw, "=")
			if !ok || len(o.also) >= 15 {
				return errInvalid
			}
			o.also = append(o.also, KeyInput{name, k})
			return nil
		})
	}
	if cmd == "list" || cmd == "scan" || cmd == "read" {
		f.BoolVar(&o.redact, "redact", false, "omit identifiers and content from output")
	}
	if cmd == "scan" || cmd == "read" {
		f.BoolVar(&o.strict, "strict", false, "fail if any items were skipped or more pages remain")
		f.IntVar(&o.pages, "pages", 1, "maximum JSONL pages (1 to 512)")
	}
	return nil
}

func (o *commandOptions) bindChecks(f *flag.FlagSet) {
	f.StringVar(&o.checks.ExpectedType, "expect-type", "", "expected Redis type")
	f.StringVar(&o.checks.Encoding, "encoding", "", "check String encoding (json or utf8), requires read permission")
	bound := func(dst **int64) func(string) error {
		return func(raw string) error {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err == nil {
				*dst = &n
			}
			return err
		}
	}
	f.Func("min-ttl-ms", "minimum remaining TTL in ms", bound(&o.checks.MinTTL))
	f.Func("max-ttl-ms", "maximum remaining TTL in ms", bound(&o.checks.MaxTTL))
}
