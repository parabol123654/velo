package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"modernc.org/sqlite"
)

// dataDirLock is the lock LockDataDir holds: one SQLite connection to
// <data>/velo.lock in exclusive locking mode.
type dataDirLock struct {
	db   *sql.DB
	conn *sql.Conn
}

func (l *dataDirLock) Close() error {
	err := l.conn.Close()
	if cerr := l.db.Close(); err == nil {
		err = cerr
	}
	return err
}

// LockDataDir claims dir for one velo serve, so two servers never share a
// database: their live updates and login throttling would be split between
// them. The lock is SQLite's own file lock on <dir>/velo.lock (no CGO, and
// the same on every OS); the operating system lets it go when the process
// ends, even on a crash. Close releases it.
func LockDataDir(dir string) (interface{ Close() error }, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	// In exclusive locking mode SQLite keeps the lock its first write
	// transaction takes until the connection closes; busy_timeout(0) makes a
	// lock held elsewhere an error at once instead of a wait.
	path := filepath.Join(dir, "velo.lock")
	sqlDB, err := sql.Open("sqlite", fileURI(path)+
		"?_pragma=locking_mode(EXCLUSIVE)&_pragma=busy_timeout(0)")
	if err != nil {
		return nil, err
	}
	// The transaction writes, so a velo.lock this user may only read (SQLite
	// opens it read-only without an error) fails here instead of locking
	// nothing.
	conn, err := sqlDB.Conn(context.Background())
	if err == nil {
		if _, err = conn.ExecContext(context.Background(), `BEGIN EXCLUSIVE`); err == nil {
			if _, err = conn.ExecContext(context.Background(), `PRAGMA user_version = 1`); err == nil {
				_, err = conn.ExecContext(context.Background(), `COMMIT`)
			}
		}
		if err != nil {
			_ = conn.Close()
		}
	}
	if err != nil {
		_ = sqlDB.Close()
		var se *sqlite.Error
		if errors.As(err, &se) {
			switch se.Code() & 0xff {
			case 5: // SQLITE_BUSY
				return nil, fmt.Errorf("another velo serve, or a velo backup run by a user who cannot write it, is using the data directory %s; stop it first (a backup ends by itself), or give this one its own --data", dir)
			case 8, 14: // SQLITE_READONLY, SQLITE_CANTOPEN: velo.lock cannot be made or written
				return nil, fmt.Errorf("this user cannot write the data directory %s or its velo.lock (check their owner): %w", dir, err)
			case 26: // SQLITE_NOTADB
				return nil, fmt.Errorf("%s is not a lock file Velo made; if no velo serve is running, remove it", path)
			}
		}
		return nil, fmt.Errorf("lock the data directory %s: %w", dir, err)
	}
	return &dataDirLock{db: sqlDB, conn: conn}, nil
}

// Ping runs a query, so a database that cannot be read fails it. The query
// alone can answer from SQLite's cache, so Ping also checks that the file at
// the database's path is still the one opened and still an SQLite database.
func (s *Store) Ping(ctx context.Context) error {
	var n int
	if err := s.raw.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil {
		return err
	}
	if s.file == nil {
		return nil
	}
	now, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	if !os.SameFile(s.file, now) {
		return fmt.Errorf("%s was replaced while the server runs", s.path)
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 16)
	if _, err := io.ReadFull(f, head); err != nil || string(head) != "SQLite format 3\x00" {
		return fmt.Errorf("%s is no longer an SQLite database", s.path)
	}
	return nil
}
