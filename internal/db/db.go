package db

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

// velo_fold(x) is foldKey in SQL, for matching names ignoring case with
// Unicode included; COLLATE NOCASE folds ASCII only.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("velo_fold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return foldKey(v), nil
		case []byte:
			return foldKey(string(v)), nil
		}
		return nil, nil
	})
}

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrUnauthorized = errors.New("unauthorized")
	ErrValidation   = errors.New("validation error")
	ErrForbidden    = errors.New("forbidden")
)

type Store struct {
	db  conn    // where queries go: the database, or one transaction (inTx)
	raw *sql.DB // the database itself, for what only it can do
	// long is a second connection to the same file for imports, whose one
	// transaction can take minutes: on raw it would hold up every request.
	// WAL lets raw read meanwhile (Known gap 34). nil: imports use raw.
	long *sql.DB
	// imports counts the imports running on long. While any runs, a write
	// on raw fails at once as IsBusy (importBusyMS): waiting would hold raw,
	// the only main connection, and every read queued behind it. Shared by Store copies.
	imports *importGate
	// path and file are the database file as opened, for Ping: an open
	// connection keeps reading a file removed or replaced under it.
	path string
	file os.FileInfo
	// via names the API token behind the current writes ("" for browser
	// sessions); recorded on comments and activities. Set with Via.
	via string
	// quiet: writes notify nobody (importing a project copies history).
	quiet bool
	// notify, if set, gets the notifications a write created, after commit.
	notify func([]Notification)
}

// SetNotifyHook sets the function that gets new notifications once their
// write is committed (the server sends each to its user's streams). Call it
// before serving.
func (s *Store) SetNotifyHook(fn func([]Notification)) {
	s.notify = fn
}

// Via returns a Store whose comments and activities record the given API
// token name, so people can tell which changes an agent made.
func (s *Store) Via(tokenName string) *Store {
	c := *s
	c.via = tokenName
	return &c
}

// quietly returns a Store whose writes notify nobody.
func (s *Store) quietly() *Store {
	c := *s
	c.quiet = true
	return &c
}

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	dsn := fileURI(dbPath) +
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)" +
		// BEGIN IMMEDIATE: a transaction takes the write lock first, so with
		// two connections (see Store.long) it waits busy_timeout for the
		// other's; a deferred one that read first would fail at once.
		"&_txlock=immediate"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	s := &Store{db: dbConn{sqlDB}, raw: sqlDB}
	if err := s.migrate(); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}
	// migrate writes nothing to an up-to-date database, and SQLite opens one
	// it cannot write (files owned by another user, say) read-only without an
	// error, so check with a write that changes nothing.
	var v int
	err = sqlDB.QueryRow(`PRAGMA user_version`).Scan(&v)
	if err == nil {
		_, err = sqlDB.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v))
	}
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open sqlite: %s is not writable: %w", dbPath, err)
	}
	// The second connection for imports, with the same pragmas.
	long, err := sql.Open("sqlite", dsn)
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	long.SetMaxOpenConns(1)
	long.SetMaxIdleConns(1)
	s.long = long
	s.imports = &importGate{}
	s.path = dbPath
	// From a handle, so on Windows the file's identity is read now, not at
	// the first Ping.
	if f, err := os.Open(dbPath); err == nil {
		s.file, _ = f.Stat()
		_ = f.Close()
	}
	return s, nil
}

// fileURI turns a path into an SQLite file: URI. '%', '?' and '#' are URI
// syntax there, so a path holding them is escaped; otherwise SQLite would
// cut it short and drop the parameters that follow.
func fileURI(path string) string {
	return "file:" + strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path))
}

// Backup copies the database at dbPath to out (see BackupTo). It opens the
// file read-only and never runs migrate, so a CLI newer than the running
// server leaves the server's schema alone (SPEC.md, Invariant 3).
func Backup(dbPath, out string) error {
	dsn := fileURI(dbPath) + "?mode=ro&_pragma=busy_timeout(5000)"
	// Read the source first, so an error about the output (a missing
	// directory, say) is never taken for one about the source.
	err := probe(dsn)
	if err == nil {
		return backupFrom(dsn, out)
	}
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return fmt.Errorf("cannot read %s: %w", dbPath, err)
	}
	cantInit := se.Code() == sqliteReadonlyDirectory || se.Code() == sqliteReadonlyCantInit
	if !cantInit && se.Code()&0xff != 14 { // SQLITE_CANTOPEN: the same, with a velo.db-wal there
		return fmt.Errorf("cannot read %s: %w", dbPath, err)
	}
	// A read-only connection to a WAL database needs velo.db-shm, and this
	// user cannot create it (Known gap 17). Read the file alone instead,
	// holding a read lock on velo.lock so no velo serve can start meanwhile
	// (it must lock that file first). A velo.db-wal holding changes means the
	// file is not complete, so that is refused; and any change to the three
	// files during the copy deletes it, in case the lock could not be had.
	dir := filepath.Dir(dbPath)
	if !cantInit {
		if _, statErr := os.Stat(dbPath + "-wal"); statErr != nil {
			return fmt.Errorf("cannot read %s (check this user may read it): %w", dbPath, err) // not for want of velo.db-shm
		}
	}
	unlock, err := shareDataDirLock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	before := fileStates(dbPath)
	if before[1].size > 0 {
		return fmt.Errorf("cannot read %s: this user cannot write %s to make velo.db-shm, and velo.db-wal holds changes not yet in velo.db (is velo serve running?); run velo backup as the user that runs the server", dbPath, dir)
	}
	if err := backupFrom(fileURI(dbPath)+"?mode=ro&immutable=1", out); err != nil {
		return err
	}
	afterImmutableCopy(dbPath)
	if fileStates(dbPath) != before {
		_ = os.Remove(out)
		return fmt.Errorf("%s changed during the backup (a velo serve started), so the copy was deleted; run velo backup again with the server stopped, or as the user that runs the server", dbPath)
	}
	return nil
}

// shareDataDirLock takes a read lock on <dir>/velo.lock, which LockDataDir
// needs exclusively, so velo serve cannot start until unlock. A running
// server holds it, so that is an error naming it. Without a velo.lock (made
// by older versions or none yet) or one this user cannot read, it locks
// nothing: Backup's before/after check still applies.
func shareDataDirLock(dir string) (unlock func(), err error) {
	path := filepath.Join(dir, "velo.lock")
	nothing := func() {}
	if _, err := os.Stat(path); err != nil {
		return nothing, nil
	}
	sqlDB, err := sql.Open("sqlite", fileURI(path)+"?mode=ro&_pragma=busy_timeout(0)")
	if err != nil {
		return nothing, nil
	}
	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err == nil {
		if _, err = conn.ExecContext(ctx, `BEGIN`); err == nil {
			var n int
			if err = conn.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil {
				_, _ = conn.ExecContext(ctx, `ROLLBACK`)
			}
		}
	}
	if err != nil {
		if conn != nil {
			_ = conn.Close()
		}
		_ = sqlDB.Close()
		var se *sqlite.Error
		if errors.As(err, &se) && se.Code()&0xff == 5 { // SQLITE_BUSY: velo serve holds it
			return nil, fmt.Errorf("velo serve is running on %s, and this user cannot write that directory to read the database alongside it; run velo backup as the user that runs the server, or stop the server", dir)
		}
		return nothing, nil
	}
	return func() {
		_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		_ = conn.Close()
		_ = sqlDB.Close()
	}, nil
}

// probe opens dsn and reads the schema, without touching any other file.
func probe(dsn string) error {
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open sqlite: %w", err)
	}
	defer sqlDB.Close()
	var v int
	return sqlDB.QueryRow(`PRAGMA schema_version`).Scan(&v)
}

type dbFileState struct {
	exists      bool
	size, mtime int64
}

// fileStates describes the database and its -wal and -shm files.
func fileStates(dbPath string) [3]dbFileState {
	var out [3]dbFileState
	for i, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if fi, err := os.Stat(p); err == nil {
			out[i] = dbFileState{true, fi.Size(), fi.ModTime().UnixNano()}
		}
	}
	return out
}

// afterImmutableCopy lets a test change the file during a backup.
var afterImmutableCopy = func(string) {}

// A read-only connection could not make the -shm file a WAL database needs:
// SQLITE_READONLY_DIRECTORY (the directory is not writable) or
// SQLITE_READONLY_CANTINIT.
const (
	sqliteReadonlyCantInit  = 8 | 5<<8
	sqliteReadonlyDirectory = 8 | 6<<8
)

func backupFrom(dsn, out string) error {
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open sqlite: %w", err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	return (&Store{db: dbConn{sqlDB}, raw: sqlDB}).BackupTo(out)
}

// BackupTo writes a consistent, compacted copy of the database to path
// (which must not exist). Safe while the server is running.
func (s *Store) BackupTo(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%w: %s already exists", ErrConflict, path)
	}
	// As a URI, so a name such as "file:b.db" is the file's literal name.
	_, err := s.db.Exec(`VACUUM INTO ?`, fileURI(path))
	return err
}

func (s *Store) Close() error {
	if s.long != nil {
		_ = s.long.Close()
	}
	return s.raw.Close()
}

// importBusyMS is how long a write on raw waits for a running import: not
// at all, since even a short wait holds raw, and every read behind it.
const importBusyMS = 0

// importGate counts running imports; see Store.imports.
type importGate struct {
	mu sync.Mutex
	n  int
}

// beginImport runs before an import starts on long, and the func it returns
// after it ends: the first sets raw's busy_timeout to importBusyMS, the
// last back to 5000.
func (s *Store) beginImport() (end func()) {
	g := s.imports
	if g == nil || s.long == nil {
		return func() {}
	}
	g.mu.Lock()
	if g.n++; g.n == 1 {
		_, _ = s.raw.Exec(fmt.Sprintf(`PRAGMA busy_timeout = %d`, importBusyMS))
	}
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		if g.n--; g.n == 0 {
			_, _ = s.raw.Exec(`PRAGMA busy_timeout = 5000`)
		}
		g.mu.Unlock()
	}
}

// importing reports whether an import runs now.
func (s *Store) importing() bool {
	g := s.imports
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.n > 0
}

// longDB is the connection for long transactions (imports).
func (s *Store) longDB() *sql.DB {
	if s.long != nil {
		return s.long
	}
	return s.raw
}

// IsBusy reports an error from a write that waited busy_timeout for another
// connection's transaction, such as a long import: worth retrying shortly.
func IsBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == 5 // SQLITE_BUSY
}

func (s *Store) DB() *sql.DB {
	return s.raw
}

func newID() string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// nowUTC is the time stored for a write, truncated to the second.
// UpdateComment stores the untruncated time instead, so an edit within the
// second a comment was written still shows as an edit.
func nowUTC() time.Time {
	return time.Now().UTC().Truncate(time.Second)
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
	id            TEXT PRIMARY KEY,
	email         TEXT NOT NULL UNIQUE COLLATE NOCASE,
	name          TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	role          TEXT NOT NULL CHECK (role IN ('admin', 'member')),
	disabled_at   DATETIME,
	created_at    DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);

CREATE TABLE IF NOT EXISTS api_tokens (
	id           TEXT PRIMARY KEY,
	user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name         TEXT NOT NULL,
	token_prefix TEXT NOT NULL,
	token_hash   TEXT NOT NULL UNIQUE,
	access       TEXT NOT NULL DEFAULT 'write',
	project_ids  TEXT NOT NULL DEFAULT '',
	last_used_at DATETIME,
	created_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);

CREATE TABLE IF NOT EXISTS invites (
	id         TEXT PRIMARY KEY,
	code       TEXT NOT NULL UNIQUE,
	role       TEXT NOT NULL CHECK (role IN ('admin', 'member')),
	created_by TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	used_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
	expires_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
	id          TEXT PRIMARY KEY,
	key         TEXT NOT NULL UNIQUE COLLATE NOCASE,
	name        TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	issue_seq   INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS workflow_states (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	category   TEXT NOT NULL CHECK (category IN ('backlog', 'unstarted', 'started', 'completed', 'canceled')),
	color      TEXT NOT NULL DEFAULT '#64748b',
	position   REAL NOT NULL DEFAULT 1000
);
CREATE INDEX IF NOT EXISTS idx_workflow_states_project ON workflow_states(project_id, position);

CREATE TABLE IF NOT EXISTS cycles (
	id          TEXT PRIMARY KEY,
	project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	name        TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	start_date  TEXT NOT NULL DEFAULT '',
	end_date    TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'upcoming' CHECK (status IN ('upcoming', 'active', 'completed')),
	created_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cycles_project ON cycles(project_id);

CREATE TABLE IF NOT EXISTS labels (
	id         TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	color      TEXT NOT NULL DEFAULT '#6366f1',
	UNIQUE(project_id, name COLLATE NOCASE)
);

CREATE TABLE IF NOT EXISTS issues (
	id          TEXT PRIMARY KEY,
	project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	number      INTEGER NOT NULL,
	identifier  TEXT NOT NULL UNIQUE COLLATE NOCASE,
	parent_id   TEXT REFERENCES issues(id) ON DELETE SET NULL,
	title       TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	state_id    TEXT NOT NULL REFERENCES workflow_states(id),
	priority    INTEGER NOT NULL DEFAULT 0 CHECK (priority BETWEEN 0 AND 4),
	assignee_id TEXT REFERENCES users(id) ON DELETE SET NULL,
	creator_id  TEXT NOT NULL REFERENCES users(id),
	cycle_id    TEXT REFERENCES cycles(id) ON DELETE SET NULL,
	due_date    TEXT, -- YYYY-MM-DD
	start_date  TEXT, -- YYYY-MM-DD, no later than due_date
	position    REAL NOT NULL DEFAULT 1000,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL,
	UNIQUE(project_id, number)
);
CREATE INDEX IF NOT EXISTS idx_issues_project_state ON issues(project_id, state_id, position);
CREATE INDEX IF NOT EXISTS idx_issues_parent ON issues(parent_id);
CREATE INDEX IF NOT EXISTS idx_issues_cycle ON issues(cycle_id);
CREATE INDEX IF NOT EXISTS idx_issues_assignee ON issues(assignee_id);
CREATE INDEX IF NOT EXISTS idx_issues_creator ON issues(creator_id);

CREATE TABLE IF NOT EXISTS issue_labels (
	issue_id TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	label_id TEXT NOT NULL REFERENCES labels(id) ON DELETE CASCADE,
	PRIMARY KEY (issue_id, label_id)
);
CREATE INDEX IF NOT EXISTS idx_issue_labels_label ON issue_labels(label_id);

CREATE TABLE IF NOT EXISTS issue_links (
	id         TEXT PRIMARY KEY,
	source_id  TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	target_id  TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL CHECK (kind IN ('blocks', 'relates', 'duplicates')),
	created_at DATETIME NOT NULL,
	UNIQUE (source_id, target_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_issue_links_target ON issue_links(target_id);

CREATE TABLE IF NOT EXISTS comments (
	id         TEXT PRIMARY KEY,
	issue_id   TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	author_id  TEXT NOT NULL REFERENCES users(id),
	body       TEXT NOT NULL,
	via        TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_comments_issue ON comments(issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_comments_author ON comments(author_id);

CREATE TABLE IF NOT EXISTS activities (
	id         TEXT PRIMARY KEY,
	issue_id   TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	actor_id   TEXT NOT NULL REFERENCES users(id),
	action     TEXT NOT NULL,
	field      TEXT NOT NULL DEFAULT '',
	old_value  TEXT NOT NULL DEFAULT '',
	new_value  TEXT NOT NULL DEFAULT '',
	via        TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_activities_issue ON activities(issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_activities_actor ON activities(actor_id);

CREATE TABLE IF NOT EXISTS saved_filters (
	id         TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	query      TEXT NOT NULL,
	position   REAL NOT NULL,
	created_at DATETIME NOT NULL,
	UNIQUE (user_id, name COLLATE NOCASE)
);

CREATE TABLE IF NOT EXISTS attachments (
	id           TEXT PRIMARY KEY,
	issue_id     TEXT REFERENCES issues(id) ON DELETE SET NULL,
	uploader_id  TEXT NOT NULL REFERENCES users(id),
	filename     TEXT NOT NULL,
	content_type TEXT NOT NULL,
	size         INTEGER NOT NULL,
	storage_name TEXT NOT NULL UNIQUE,
	created_at   DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_attachments_issue ON attachments(issue_id);

-- What velo import made from which source item (#16), so a rerun skips it.
-- Comments use the external ID "comment:<id>". Rows go with their issue or comment.
CREATE TABLE IF NOT EXISTS import_refs (
	project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	source      TEXT NOT NULL,
	external_id TEXT NOT NULL,
	issue_id    TEXT REFERENCES issues(id) ON DELETE CASCADE,
	comment_id  TEXT REFERENCES comments(id) ON DELETE CASCADE,
	created_at  DATETIME NOT NULL,
	PRIMARY KEY (project_id, source, external_id),
	CHECK ((issue_id IS NULL) <> (comment_id IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_import_refs_issue ON import_refs(issue_id);
CREATE INDEX IF NOT EXISTS idx_import_refs_comment ON import_refs(comment_id);

-- Who hears about an issue's comments, state changes and assignments (#7).
CREATE TABLE IF NOT EXISTS issue_watchers (
	issue_id   TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (issue_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_issue_watchers_user ON issue_watchers(user_id);

-- A user's inbox; kind is comment, state or assigned. Read ones older than
-- 90 days are deleted when the server starts.
CREATE TABLE IF NOT EXISTS notifications (
	id         TEXT PRIMARY KEY,
	user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	issue_id   TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	actor_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	read_at    DATETIME
);
CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_notifications_issue ON notifications(issue_id);
CREATE INDEX IF NOT EXISTS idx_notifications_actor ON notifications(actor_id);

-- Outgoing webhooks (#8): issue and comment events POSTed to url, signed with
-- secret. No project: every project. last_* describe the latest attempt.
CREATE TABLE IF NOT EXISTS webhooks (
	id               TEXT PRIMARY KEY,
	url              TEXT NOT NULL,
	secret           TEXT NOT NULL,
	project_id       TEXT REFERENCES projects(id) ON DELETE CASCADE,
	enabled          INTEGER NOT NULL DEFAULT 1,
	last_status      INTEGER NOT NULL DEFAULT 0,
	last_error       TEXT NOT NULL DEFAULT '',
	last_delivery_at DATETIME,
	created_at       DATETIME NOT NULL
);
`

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return err
	}
	// Columns added after v0.1; older databases get them here.
	for _, c := range []struct{ table, column, def string }{
		{"users", "disabled_at", "DATETIME"},                      // v0.2
		{"api_tokens", "access", "TEXT NOT NULL DEFAULT 'write'"}, // v0.3
		{"api_tokens", "project_ids", "TEXT NOT NULL DEFAULT ''"}, // v0.3
		{"comments", "via", "TEXT NOT NULL DEFAULT ''"},           // v0.3
		{"activities", "via", "TEXT NOT NULL DEFAULT ''"},         // v0.3
		{"issues", "due_date", "TEXT"},                            // #5
		{"issues", "start_date", "TEXT"},                          // Timeline
	} {
		if err := s.addColumn(c.table, c.column, c.def); err != nil {
			return err
		}
	}
	return s.migrateSearch()
}

// The search index folds Vietnamese accents: the tokenizer strips every
// diacritic (remove_diacritics 2, so ậ and ố fold too), and issues_fts_src
// turns đ/Đ, a separate letter rather than an accented d, into d. Queries go
// through foldD as well. The index is derived data, rebuilt from issues.
//
// Every copy of the đ expression below (view and triggers) and foldD must
// stay identical: with external content, a 'delete' must pass exactly the
// values that were indexed, or the index silently goes wrong.
const searchSQL = `
CREATE VIEW issues_fts_src AS
SELECT rowid AS rid, identifier,
       replace(replace(title, 'đ', 'd'), 'Đ', 'D') AS title,
       replace(replace(description, 'đ', 'd'), 'Đ', 'D') AS description
FROM issues;

CREATE VIRTUAL TABLE issues_fts USING fts5(
	identifier,
	title,
	description,
	content='issues_fts_src',
	content_rowid='rid',
	tokenize='unicode61 remove_diacritics 2'
);

CREATE TRIGGER issues_ai AFTER INSERT ON issues BEGIN
	INSERT INTO issues_fts(rowid, identifier, title, description)
	VALUES (new.rowid, new.identifier,
	        replace(replace(new.title, 'đ', 'd'), 'Đ', 'D'),
	        replace(replace(new.description, 'đ', 'd'), 'Đ', 'D'));
END;

CREATE TRIGGER issues_ad AFTER DELETE ON issues BEGIN
	INSERT INTO issues_fts(issues_fts, rowid, identifier, title, description)
	VALUES ('delete', old.rowid, old.identifier,
	        replace(replace(old.title, 'đ', 'd'), 'Đ', 'D'),
	        replace(replace(old.description, 'đ', 'd'), 'Đ', 'D'));
END;

CREATE TRIGGER issues_au AFTER UPDATE OF identifier, title, description ON issues BEGIN
	INSERT INTO issues_fts(issues_fts, rowid, identifier, title, description)
	VALUES ('delete', old.rowid, old.identifier,
	        replace(replace(old.title, 'đ', 'd'), 'Đ', 'D'),
	        replace(replace(old.description, 'đ', 'd'), 'Đ', 'D'));
	INSERT INTO issues_fts(rowid, identifier, title, description)
	VALUES (new.rowid, new.identifier,
	        replace(replace(new.title, 'đ', 'd'), 'Đ', 'D'),
	        replace(replace(new.description, 'đ', 'd'), 'Đ', 'D'));
END;

INSERT INTO issues_fts(issues_fts) VALUES ('rebuild');
`

// migrateSearch (re)creates the search index when it is missing or was made
// by a release before accent folding. Runs once; later opens skip it.
//
// The check runs under the write lock (BEGIN IMMEDIATE): velo backup may open
// the file while the server runs, and only one of them should rebuild.
func (s *Store) migrateSearch() error {
	ctx := context.Background()
	conn, err := s.raw.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed { // also on panic: never hand the pool an open transaction
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	var def string
	err = conn.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'issues_fts'`).Scan(&def)
	switch {
	case err == nil && strings.Contains(def, "remove_diacritics 2"):
		_, err = conn.ExecContext(ctx, `COMMIT`)
		committed = err == nil
		return err
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if _, err = conn.ExecContext(ctx, `
		DROP TRIGGER IF EXISTS issues_ai;
		DROP TRIGGER IF EXISTS issues_ad;
		DROP TRIGGER IF EXISTS issues_au;
		DROP TABLE IF EXISTS issues_fts;
		DROP VIEW IF EXISTS issues_fts_src;`+searchSQL); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `COMMIT`)
	committed = err == nil
	return err
}

// foldD turns đ/Đ into d/D, as the search index does.
func foldD(s string) string { return dFolder.Replace(s) }

var dFolder = strings.NewReplacer("đ", "d", "Đ", "D")

// addColumn adds a column unless it already exists.
func (s *Store) addColumn(table, column, def string) error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, def))
	return err
}
