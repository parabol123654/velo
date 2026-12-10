package db

import "database/sql"

// querier runs SQL: on the database, or in one transaction.
type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// txn is the transaction a Store method runs its writes in.
type txn interface {
	querier
	Commit() error
	Rollback() error
}

// conn is where a Store's queries go: the database (dbConn), or one
// transaction that a whole operation runs in (txConn, see inTx).
type conn interface {
	querier
	Begin() (txn, error)
}

type dbConn struct{ *sql.DB }

func (c dbConn) Begin() (txn, error) {
	tx, err := c.DB.Begin()
	if err != nil {
		return nil, err // not a typed nil in the interface
	}
	return tx, nil
}

// txConn runs every query in one transaction. A method's own Begin opens a
// savepoint in it, so its Commit and Rollback act on its part only.
type txConn struct{ tx *sql.Tx }

func (c txConn) Exec(q string, args ...any) (sql.Result, error) { return c.tx.Exec(q, args...) }
func (c txConn) Query(q string, args ...any) (*sql.Rows, error) { return c.tx.Query(q, args...) }
func (c txConn) QueryRow(q string, args ...any) *sql.Row        { return c.tx.QueryRow(q, args...) }

func (c txConn) Begin() (txn, error) {
	if _, err := c.tx.Exec(`SAVEPOINT nested`); err != nil {
		return nil, err
	}
	return &savepoint{txConn: c}, nil
}

// savepoint is a nested "transaction". Savepoints of one name nest: RELEASE
// and ROLLBACK TO act on the latest one still open. They go one level deep
// (no method begins inside another's transaction), and an error from them
// ends the whole inTx, so a savepoint a failed ROLLBACK TO leaves open is
// discarded with the outer transaction.
type savepoint struct {
	txConn
	done bool
}

func (sp *savepoint) Commit() error {
	if sp.done {
		return sql.ErrTxDone
	}
	sp.done = true
	_, err := sp.tx.Exec(`RELEASE nested`)
	return err
}

func (sp *savepoint) Rollback() error {
	if sp.done {
		return sql.ErrTxDone
	}
	sp.done = true
	if _, err := sp.tx.Exec(`ROLLBACK TO nested`); err != nil {
		return err
	}
	_, err := sp.tx.Exec(`RELEASE nested`)
	return err
}

// inTx runs f with a Store whose every query, its methods' own transactions
// included, goes to one transaction, committed when f returns nil. Nothing f
// writes is seen by others before that, and an error or a crash leaves none
// of it. The Store f gets is quiet: notifications would go out before the
// commit, for writes that may yet be rolled back. It runs on the import
// connection (longDB), so s keeps reading meanwhile, without f's writes,
// and a write through s waits for f's transaction: f must not use s.
func (s *Store) inTx(f func(*Store) error) error {
	defer s.beginImport()()
	tx, err := s.longDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c := *s
	c.db = txConn{tx}
	c.quiet = true
	if err := f(&c); err != nil {
		return err
	}
	return tx.Commit()
}
