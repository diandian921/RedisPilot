package app

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/diandian921/RedisPilot/internal/registry"
)

// Only the local CLI may stage an approved target. Activation atomically consumes
// that approval after a successful ping. A revision is unique across re-adds.
type store struct {
	*sql.DB // single writer, including mutation dispatch and revocation
	reader  *sql.DB
}

func (s *store) Close() error {
	return errors.Join(s.reader.Close(), s.DB.Close())
}

const columns = "name,address,db,prefix,tls,username,description,auth,revision,ref,connection_id,access"

func openStore(dir string) (*store, error) {
	path, err := filepath.Abs(dir)
	if err != nil || os.MkdirAll(path, 0700) != nil {
		return nil, errors.New("cannot create state directory")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || !ownerOnly(path, st) {
		return nil, errors.New("use a private state directory (0700)")
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(path, "redispilot.db")}
	// Create with owner-only permissions independently of the shell umask.
	f, err := os.OpenFile(u.Path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(u.Path)
	if err != nil || !info.Mode().IsRegular() || !ownerOnly(u.Path, info) {
		return nil, errors.New("expected a private regular database file (0600)")
	}
	if filepath.VolumeName(u.Path) != "" {
		u.Path = "/" + filepath.ToSlash(u.Path)
	}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS connections (
 name TEXT PRIMARY KEY, address TEXT NOT NULL, db INTEGER NOT NULL, prefix TEXT NOT NULL,
 tls INTEGER NOT NULL, username TEXT NOT NULL, description TEXT NOT NULL,
 auth TEXT NOT NULL, revision TEXT NOT NULL, ref TEXT NOT NULL, approved INTEGER NOT NULL
 ) STRICT`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateAccess(db); err != nil {
		db.Close()
		return nil, err
	}
	// BEGIN IMMEDIATE reserves the writer across the final permission check
	// and Redis I/O. Never queue reads behind that writer or its waiters.
	reader, err := sql.Open("sqlite", u.String()+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		db.Close()
		return nil, err
	}
	reader.SetMaxOpenConns(1)
	return &store{DB: db, reader: reader}, nil
}

type scanner interface{ Scan(...any) error }

func scanRecord(row scanner) (record, error) {
	var r record
	err := row.Scan(&r.Name, &r.Address, &r.DB, &r.Prefix, &r.TLS, &r.Username, &r.Description, &r.Auth, &r.Revision, &r.ref, &r.ID, &r.Access)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errMissing
	}
	if err != nil {
		return r, err
	}
	if r.Auth == privateKeychain {
		r.Auth, r.PrivatePlaintext = registry.Keychain, true
	}
	return r, r.validate()
}

func (s *store) get(ctx context.Context, name string, approved bool) (record, error) {
	return scanRecord(s.reader.QueryRowContext(ctx, "SELECT "+columns+" FROM connections WHERE name=? AND approved=?", name, approved))
}
func (s *store) list(ctx context.Context, approved bool) ([]Connection, error) {
	rows, err := s.reader.QueryContext(ctx, "SELECT "+columns+" FROM connections WHERE approved=? ORDER BY name", approved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Connection{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Connection)
	}
	return out, rows.Err()
}

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errConflict
	}
	return nil
}

// gate:function insert
func (s *store) insert(ctx context.Context, r record, approved bool) error {
	if r.Access != defaultAccess && r.Access != locked || r.ID == "" || approved && r.PrivatePlaintext {
		return errInvalid
	}
	if err := r.validate(); err != nil {
		return err
	}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Diagnose a rejected insert under the same writer lock as the quota check.
	err = changed(tx.ExecContext(ctx, "INSERT OR IGNORE INTO connections ("+columns+",approved) SELECT ?,?,?,?,?,?,?,?,?,?,?,?,? WHERE (SELECT count(*) FROM connections)<32",
		r.Name, r.Address, r.DB, r.Prefix, r.TLS, r.Username, r.Description, r.storedAuth(), r.Revision, r.ref, r.ID, r.Access, approved))
	if errors.Is(err, errConflict) {
		var full bool
		err = tx.QueryRowContext(ctx, "SELECT count(*)>=32 AND NOT EXISTS(SELECT 1 FROM connections WHERE name=?) FROM connections", r.Name).Scan(&full)
		if err == nil {
			if full {
				return errCapacity
			}
			return errConflict
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// gate:function revise
func (s *store) revise(ctx context.Context, r record, prev string, approved bool) error {
	if err := r.validate(); err != nil {
		return err
	}
	return changed(s.ExecContext(ctx, `UPDATE connections SET revision=?,description=?,ref=?,approved=0
 WHERE name=? AND revision=? AND approved=?`, r.Revision, r.Description, r.ref, r.Name, prev, approved))
}

// gate:function drop
func (s *store) drop(ctx context.Context, id Identity) error {
	return changed(s.ExecContext(ctx, "DELETE FROM connections WHERE name=? AND revision=?", id.Name, id.Revision))
}

func newRecord(c Connection, env string) record {
	c.Revision = uuid.NewString()
	c.ID = uuid.NewString()
	if c.Access == "" {
		c.Access = defaultAccess
	}
	r := record{Connection: c, ref: env}
	if c.Auth == registry.Keychain && env == "" {
		r.ref = uuid.NewString()
	}
	return r
}

// Legacy databases contain only read-only connections. Never infer a write grant.
func migrateAccess(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 1 {
		return nil
	}
	if version != 0 {
		return errors.New("unsupported database version")
	}
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err = c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer c.ExecContext(ctx, "ROLLBACK")
	if err = c.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 1 {
		return nil
	}
	if version != 0 {
		return errors.New("unsupported database version")
	}
	_, err = c.ExecContext(ctx, `ALTER TABLE connections ADD COLUMN connection_id TEXT NOT NULL DEFAULT '';
 ALTER TABLE connections ADD COLUMN access TEXT NOT NULL DEFAULT 'default';
 UPDATE connections SET connection_id=lower(hex(randomblob(16)));
 CREATE UNIQUE INDEX connection_ids ON connections(connection_id);
 PRAGMA user_version=1;
 COMMIT;`)
	return err
}

func (s *store) changeAccess(ctx context.Context, r record, access string) (Connection, error) {
	if r.PrivatePlaintext {
		return Connection{}, errDenied
	}
	prev := r.Revision
	var err error
	r.Revision = uuid.NewString()
	r.Access = access
	if err = changed(s.ExecContext(ctx, "UPDATE connections SET revision=?,access=? WHERE name=? AND revision=? AND approved=0 AND auth<>?", r.Revision, r.Access, r.Name, prev, privateKeychain)); err != nil {
		return Connection{}, err
	}
	return r.Connection, nil
}

// Keep the revision and all overlapping read-only aliases stable until
// dispatch returns. Roll back the read-only transaction even on errors.
// gate:function with-current
func (s *store) withCurrent(ctx context.Context, r record, key string, dispatch func() (MutationResult, error)) (MutationResult, error) {
	conn, err := s.Conn(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return MutationResult{}, err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	if err = checkCurrent(ctx, conn, r, key); err != nil {
		return MutationResult{}, err
	}
	return dispatch()
}

// gate:function check-current
func checkCurrent(ctx context.Context, c *sql.Conn, r record, key string) error {
	// An explicit read-only prefix on the same database also covers aliases.
	var current, blocked int
	err := c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM connections WHERE connection_id=? AND revision=? AND approved=0),
 EXISTS(SELECT 1 FROM connections WHERE approved=0 AND address=? AND db=? AND access='read-only' AND instr(?,prefix)=1)`, r.ID, r.Revision, r.Address, r.DB, key).Scan(&current, &blocked)
	if err != nil {
		return err
	}
	if current != 1 {
		return errConflict
	}
	if blocked != 0 {
		return errDenied
	}
	return nil
}
