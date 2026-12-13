package updatecontrol

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const databaseFile = "control.db"

type Store struct {
	db              *sql.DB
	release, online ed25519.PublicKey
	now             func() time.Time
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func connect(dir string) (*Store, error) {
	root, err := privatePath(dir, true)
	if err != nil || strings.ContainsAny(root, "?#") {
		return nil, errors.New("use an owner-only local state directory without links")
	}
	path, err := privatePath(filepath.Join(root, databaseFile), false)
	if err != nil {
		return nil, errors.New("missing or unsafe control database")
	}
	// Immediate transactions serialize management commands with other
	// processes, including event and timer updates from the HTTP server.
	db, err := sql.Open("sqlite", path+"?_txlock=immediate&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db, now: time.Now}, nil
}

func validKeys(release, online ed25519.PublicKey) bool {
	return len(release) == ed25519.PublicKeySize && len(online) == ed25519.PublicKeySize && !bytes.Equal(release, online)
}

// Init will not merge with or replace any existing directory.
func Init(ctx context.Context, dir string, release, online ed25519.PublicKey) error {
	if !validKeys(release, online) {
		return errors.New("distinct release and online signing public keys required")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, databaseFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	s, err := connect(dir)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
CREATE TABLE pins (release BLOB NOT NULL, online BLOB NOT NULL);
CREATE TABLE releases (channel TEXT, version TEXT, body BLOB NOT NULL, signature BLOB NOT NULL, PRIMARY KEY(channel,version));
CREATE TABLE targeting (channel TEXT, version TEXT, rules BLOB NOT NULL, PRIMARY KEY(channel, version));
CREATE TABLE current (channel TEXT PRIMARY KEY, state BLOB NOT NULL);
CREATE TABLE history (channel TEXT, sequence INTEGER, report BLOB NOT NULL, PRIMARY KEY(channel,sequence));
CREATE TABLE used (event BLOB PRIMARY KEY, ticket BLOB UNIQUE NOT NULL, expires INTEGER NOT NULL);
CREATE INDEX used_expiry ON used(expires);`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO pins VALUES (?,?)", []byte(release), []byte(online))
		return err
	})
}

func Open(ctx context.Context, dir string) (*Store, error) {
	s, err := connect(dir)
	if err != nil {
		return nil, err
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT release, online FROM pins").Scan(&s.release, &s.online)
	})
	if err != nil || !validKeys(s.release, s.online) {
		_ = s.Close()
		return nil, errors.New("invalid update control state or signing pins")
	}
	return s, nil
}

func channelOK(channel string) bool {
	return channel == "stable" || channel == "beta" || channel == "canary"
}

func stateFor(tx *sql.Tx, channel string) (State, error) {
	var c State
	var raw []byte
	if !channelOK(channel) {
		return c, errors.New("invalid channel")
	}
	if err := tx.QueryRow("SELECT state FROM current WHERE channel=?", channel).Scan(&raw); err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil || c.Channel != channel || c.Sequence < 1 || c.Policy.validate() != nil {
		return State{}, errors.New("invalid rollout state")
	}
	return c, nil
}

func save(tx *sql.Tx, c State) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO current VALUES(?,?) ON CONFLICT(channel) DO UPDATE SET state=excluded.state", c.Channel, raw)
	return err
}

// Save only counters and the rollout decision. No raw event or user data.
func archive(tx *sql.Tx, c State) error {
	if c.Sequence == 0 {
		return nil
	}
	raw, err := json.Marshal(c.Summary)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO history VALUES(?,?,?)", c.Channel, c.Sequence, raw)
	return err
}

type Report struct {
	State
	Serving       bool      `json:"serving"`
	RollbackReady bool      `json:"rollbackReady"`
	History       []Summary `json:"history"`
}

func (s *Store) Status(ctx context.Context, channel string) (Report, error) {
	var r Report
	r.History = []Summary{}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		c, err := stateFor(tx, channel)
		if err != nil {
			return err
		}
		r.State = c
		_, _, leaseErr := s.manifest(tx, c, s.now())
		r.Serving = leaseErr == nil
		if c.KnownGood != "" && c.KnownGood != c.Version {
			_, err = s.rollback(tx, c, s.now())
			r.RollbackReady = err == nil
		}
		rows, err := tx.Query("SELECT report FROM history WHERE channel=? ORDER BY sequence DESC LIMIT 50", channel)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var summary Summary
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &summary); err != nil {
				return err
			}
			r.History = append(r.History, summary)
		}
		return rows.Err()
	})
	return r, err
}
