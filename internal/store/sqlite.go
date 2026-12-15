package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const sqliteDSNPragmas = "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"

// Store wraps SQLite persistence for folders, credentials, hosts, and sessions.
type Store struct {
	db *sql.DB
}

func buildSQLiteDSN(dbPath string) string {
	if dbPath == ":memory:" {
		return ":memory:?" + sqliteDSNPragmas
	}
	if strings.HasPrefix(dbPath, "file:") {
		sep := "?"
		if strings.Contains(dbPath, "?") {
			sep = "&"
		}
		return dbPath + sep + sqliteDSNPragmas
	}
	if strings.Contains(dbPath, "?") {
		// Encode literal '?'/'#'/'%' in a file: URI so modernc.org/sqlite does not
		// split the filename at the path's '?' before opening the database.
		escaped := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(dbPath))
		if len(escaped) >= 2 && escaped[1] == ':' && ((escaped[0] >= 'A' && escaped[0] <= 'Z') || (escaped[0] >= 'a' && escaped[0] <= 'z')) {
			escaped = "/" + escaped
		}
		if strings.HasPrefix(escaped, "/") {
			return "file://" + escaped + "?" + sqliteDSNPragmas
		}
		return "file:" + escaped + "?" + sqliteDSNPragmas
	}
	return dbPath + "?" + sqliteDSNPragmas
}

// Open opens (or creates) the SQLite database, sets required PRAGMAs, and applies DDL.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if dir := filepath.Dir(dbPath); dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create db directory: %w", err)
			}
		}
	}

	db, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Single writer connection prevents SQLITE_BUSY under concurrent writes.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if _, err := db.ExecContext(ctx, schemaDDL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema DDL: %w", err)
	}

	if err := ensureColumn(ctx, db, "credentials", "totp_secret_encrypted", "BLOB"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate credentials totp column: %w", err)
	}
	if err := ensureColumn(ctx, db, "ssh_hosts", "disable_sftp", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts disable_sftp column: %w", err)
	}
	if err := ensureColumn(ctx, db, "ssh_hosts", "ignore_folder_jumps", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts ignore_folder_jumps column: %w", err)
	}
	if err := ensureColumn(ctx, db, "ssh_hosts", "protocol", "TEXT NOT NULL DEFAULT 'ssh'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts protocol column: %w", err)
	}
	if err := ensureColumn(ctx, db, "ssh_hosts", "rdp_options_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts rdp_options_json column: %w", err)
	}
	if err := migrateHostsNullableCredential(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts nullable credential_id: %w", err)
	}
	if err := migrateHostsVNCPhase4(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts phase4 vnc schema: %w", err)
	}
	if err := migrateHostsXRDPSSH(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate ssh_hosts xrdp ssh schema: %w", err)
	}

	return &Store{db: db}, nil
}

func columnIsNotNull(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return notnull != 0, nil
		}
	}
	return false, rows.Err()
}

// migrateHostsNullableCredential rebuilds ssh_hosts when upgrading pre-3B databases
// whose credential_id column carried a NOT NULL constraint so RDP hosts can omit credentials.
func migrateHostsNullableCredential(ctx context.Context, db *sql.DB) error {
	notNull, err := columnIsNotNull(ctx, db, "ssh_hosts", "credential_id")
	if err != nil {
		return err
	}
	if !notNull {
		return nil
	}

	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = OFF;"); err != nil {
		return err
	}
	restoreFK := func() {
		_, _ = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON;")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		restoreFK()
		return err
	}

	stmts := []string{
		`CREATE TABLE ssh_hosts_new (
			id                  TEXT PRIMARY KEY,
			folder_id           TEXT REFERENCES folders(id) ON DELETE SET NULL,
			name                TEXT NOT NULL,
			protocol            TEXT NOT NULL DEFAULT 'ssh' CHECK (protocol IN ('ssh', 'rdp')),
			address             TEXT NOT NULL,
			port                INTEGER NOT NULL DEFAULT 22,
			username            TEXT NOT NULL DEFAULT '',
			credential_id       TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
			keepalive_sec       INTEGER NOT NULL DEFAULT 15,
			timeout_sec         INTEGER NOT NULL DEFAULT 10,
			tags_json           TEXT NOT NULL DEFAULT '[]',
			notes               TEXT NOT NULL DEFAULT '',
			disable_sftp        INTEGER NOT NULL DEFAULT 0,
			ignore_folder_jumps INTEGER NOT NULL DEFAULT 0,
			rdp_options_json    TEXT NOT NULL DEFAULT '{}',
			sort_order          INTEGER NOT NULL DEFAULT 0,
			created_at          TEXT NOT NULL,
			updated_at          TEXT NOT NULL
		)`,
		`INSERT INTO ssh_hosts_new (
			id, folder_id, name, protocol, address, port, username, credential_id,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			rdp_options_json, sort_order, created_at, updated_at
		)
		SELECT
			id, folder_id, name,
			COALESCE(NULLIF(protocol, ''), 'ssh'),
			address, port, username, credential_id,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			COALESCE(NULLIF(rdp_options_json, ''), '{}'),
			sort_order, created_at, updated_at
		FROM ssh_hosts`,
		`DROP TABLE ssh_hosts`,
		`ALTER TABLE ssh_hosts_new RENAME TO ssh_hosts`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_folder ON ssh_hosts(folder_id)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			restoreFK()
			return err
		}
	}

	// Check foreign keys inside the transaction before committing so any violation rolls back cleanly.
	fkRows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check;")
	if err != nil {
		_ = tx.Rollback()
		restoreFK()
		return err
	}
	hasFKViolation := fkRows.Next()
	fkErr := fkRows.Err()
	_ = fkRows.Close()
	if fkErr != nil {
		_ = tx.Rollback()
		restoreFK()
		return fkErr
	}
	if hasFKViolation {
		_ = tx.Rollback()
		restoreFK()
		return fmt.Errorf("foreign_key_check failed after ssh_hosts migration")
	}

	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		restoreFK()
		return err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
		return err
	}
	return nil
}

func hasColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// migrateHostsVNCPhase4 rebuilds ssh_hosts when upgrading pre-Phase-4 databases so protocol
// permits 'vnc' and vnc_credential_id carries an ON DELETE RESTRICT foreign key.
func migrateHostsVNCPhase4(ctx context.Context, db *sql.DB) error {
	var tableSQL string
	if err := db.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'ssh_hosts'`).Scan(&tableSQL); err != nil {
		return err
	}
	hasVNCCredCol, err := hasColumn(ctx, db, "ssh_hosts", "vnc_credential_id")
	if err != nil {
		return err
	}
	hasVNCOptsCol, err := hasColumn(ctx, db, "ssh_hosts", "vnc_options_json")
	if err != nil {
		return err
	}
	if strings.Contains(tableSQL, "'vnc'") && hasVNCCredCol && hasVNCOptsCol {
		_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_ssh_hosts_vnc_cred ON ssh_hosts(vnc_credential_id)`)
		return err
	}

	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = OFF;"); err != nil {
		return err
	}
	restoreFK := func() {
		_, _ = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON;")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		restoreFK()
		return err
	}

	vncCredSelect := "NULL"
	if hasVNCCredCol {
		vncCredSelect = "vnc_credential_id"
	}
	vncOptsSelect := "'{}'"
	if hasVNCOptsCol {
		vncOptsSelect = "COALESCE(NULLIF(vnc_options_json, ''), '{}')"
	}

	stmts := []string{
		`CREATE TABLE ssh_hosts_new (
			id                  TEXT PRIMARY KEY,
			folder_id           TEXT REFERENCES folders(id) ON DELETE SET NULL,
			name                TEXT NOT NULL,
			protocol            TEXT NOT NULL DEFAULT 'ssh' CHECK (protocol IN ('ssh', 'rdp', 'vnc')),
			address             TEXT NOT NULL,
			port                INTEGER NOT NULL DEFAULT 22,
			username            TEXT NOT NULL DEFAULT '',
			credential_id       TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
			vnc_credential_id   TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
			keepalive_sec       INTEGER NOT NULL DEFAULT 15,
			timeout_sec         INTEGER NOT NULL DEFAULT 10,
			tags_json           TEXT NOT NULL DEFAULT '[]',
			notes               TEXT NOT NULL DEFAULT '',
			disable_sftp        INTEGER NOT NULL DEFAULT 0,
			ignore_folder_jumps INTEGER NOT NULL DEFAULT 0,
			rdp_options_json    TEXT NOT NULL DEFAULT '{}',
			vnc_options_json    TEXT NOT NULL DEFAULT '{}',
			sort_order          INTEGER NOT NULL DEFAULT 0,
			created_at          TEXT NOT NULL,
			updated_at          TEXT NOT NULL
		)`,
		fmt.Sprintf(`INSERT INTO ssh_hosts_new (
			id, folder_id, name, protocol, address, port, username, credential_id, vnc_credential_id,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			rdp_options_json, vnc_options_json, sort_order, created_at, updated_at
		)
		SELECT
			id, folder_id, name,
			COALESCE(NULLIF(protocol, ''), 'ssh'),
			address, port, username, credential_id, %s,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			COALESCE(NULLIF(rdp_options_json, ''), '{}'),
			%s,
			sort_order, created_at, updated_at
		FROM ssh_hosts`, vncCredSelect, vncOptsSelect),
		`DROP TABLE ssh_hosts`,
		`ALTER TABLE ssh_hosts_new RENAME TO ssh_hosts`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_folder ON ssh_hosts(folder_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_vnc_cred ON ssh_hosts(vnc_credential_id)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			restoreFK()
			return err
		}
	}

	fkRows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check;")
	if err != nil {
		_ = tx.Rollback()
		restoreFK()
		return err
	}
	hasFKViolation := fkRows.Next()
	fkErr := fkRows.Err()
	_ = fkRows.Close()
	if fkErr != nil {
		_ = tx.Rollback()
		restoreFK()
		return fkErr
	}
	if hasFKViolation {
		_ = tx.Rollback()
		restoreFK()
		return fmt.Errorf("foreign_key_check failed after phase4 vnc ssh_hosts migration")
	}

	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		restoreFK()
		return err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
		return err
	}
	return nil
}

// migrateHostsXRDPSSH rebuilds ssh_hosts when upgrading pre-xRDP-SFTP databases so
// rdp_ssh_credential_id carries an ON DELETE RESTRICT foreign key.
func migrateHostsXRDPSSH(ctx context.Context, db *sql.DB) error {
	hasCol, err := hasColumn(ctx, db, "ssh_hosts", "rdp_ssh_credential_id")
	if err != nil {
		return err
	}
	if hasCol {
		_, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_ssh_hosts_rdp_ssh_cred ON ssh_hosts(rdp_ssh_credential_id)`)
		return err
	}

	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = OFF;"); err != nil {
		return err
	}
	restoreFK := func() {
		_, _ = db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON;")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		restoreFK()
		return err
	}

	stmts := []string{
		`CREATE TABLE ssh_hosts_new (
			id                    TEXT PRIMARY KEY,
			folder_id             TEXT REFERENCES folders(id) ON DELETE SET NULL,
			name                  TEXT NOT NULL,
			protocol              TEXT NOT NULL DEFAULT 'ssh' CHECK (protocol IN ('ssh', 'rdp', 'vnc')),
			address               TEXT NOT NULL,
			port                  INTEGER NOT NULL DEFAULT 22,
			username              TEXT NOT NULL DEFAULT '',
			credential_id         TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
			vnc_credential_id     TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
			rdp_ssh_credential_id TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
			keepalive_sec         INTEGER NOT NULL DEFAULT 15,
			timeout_sec           INTEGER NOT NULL DEFAULT 10,
			tags_json             TEXT NOT NULL DEFAULT '[]',
			notes                 TEXT NOT NULL DEFAULT '',
			disable_sftp          INTEGER NOT NULL DEFAULT 0,
			ignore_folder_jumps   INTEGER NOT NULL DEFAULT 0,
			rdp_options_json      TEXT NOT NULL DEFAULT '{}',
			vnc_options_json      TEXT NOT NULL DEFAULT '{}',
			sort_order            INTEGER NOT NULL DEFAULT 0,
			created_at            TEXT NOT NULL,
			updated_at            TEXT NOT NULL
		)`,
		`INSERT INTO ssh_hosts_new (
			id, folder_id, name, protocol, address, port, username, credential_id, vnc_credential_id, rdp_ssh_credential_id,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			rdp_options_json, vnc_options_json, sort_order, created_at, updated_at
		)
		SELECT
			id, folder_id, name,
			COALESCE(NULLIF(protocol, ''), 'ssh'),
			address, port, username, credential_id, vnc_credential_id, NULL,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			COALESCE(NULLIF(rdp_options_json, ''), '{}'),
			COALESCE(NULLIF(vnc_options_json, ''), '{}'),
			sort_order, created_at, updated_at
		FROM ssh_hosts`,
		`DROP TABLE ssh_hosts`,
		`ALTER TABLE ssh_hosts_new RENAME TO ssh_hosts`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_folder ON ssh_hosts(folder_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_vnc_cred ON ssh_hosts(vnc_credential_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ssh_hosts_rdp_ssh_cred ON ssh_hosts(rdp_ssh_credential_id)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			restoreFK()
			return err
		}
	}

	fkRows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check;")
	if err != nil {
		_ = tx.Rollback()
		restoreFK()
		return err
	}
	hasFKViolation := fkRows.Next()
	fkErr := fkRows.Err()
	_ = fkRows.Close()
	if fkErr != nil {
		_ = tx.Rollback()
		restoreFK()
		return fkErr
	}
	if hasFKViolation {
		_ = tx.Rollback()
		restoreFK()
		return fmt.Errorf("foreign_key_check failed after xrdp ssh_hosts migration")
	}

	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		restoreFK()
		return err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
		return err
	}
	return nil
}

func ensureColumn(ctx context.Context, db *sql.DB, table, column, colType string) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	_, err = db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s;", table, column, colType))
	return err
}

// Close closes the underlying SQLite connection pool.
func (s *Store) Close() error {
	return s.db.Close()
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

const schemaDDL = `
CREATE TABLE IF NOT EXISTS credentials (
    id                    TEXT PRIMARY KEY,
    name                  TEXT NOT NULL UNIQUE,
    auth_type             TEXT NOT NULL CHECK (auth_type IN ('password', 'private_key', 'key_file')),
    secret_encrypted      BLOB,
    key_file_path         TEXT,
    passphrase_encrypted  BLOB,
    totp_secret_encrypted BLOB,
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS folders (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    parent_id   TEXT REFERENCES folders(id) ON DELETE CASCADE,
    sort_order  INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS ssh_hosts (
    id                  TEXT PRIMARY KEY,
    folder_id           TEXT REFERENCES folders(id) ON DELETE SET NULL,
    name                TEXT NOT NULL,
    protocol            TEXT NOT NULL DEFAULT 'ssh' CHECK (protocol IN ('ssh', 'rdp', 'vnc')),
    address             TEXT NOT NULL,
    port                INTEGER NOT NULL DEFAULT 22,
    username            TEXT NOT NULL DEFAULT '',
    credential_id         TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
    vnc_credential_id     TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
    rdp_ssh_credential_id TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
    keepalive_sec         INTEGER NOT NULL DEFAULT 15,
    timeout_sec         INTEGER NOT NULL DEFAULT 10,
    tags_json           TEXT NOT NULL DEFAULT '[]',
    notes               TEXT NOT NULL DEFAULT '',
    disable_sftp        INTEGER NOT NULL DEFAULT 0,
    ignore_folder_jumps INTEGER NOT NULL DEFAULT 0,
    rdp_options_json    TEXT NOT NULL DEFAULT '{}',
    vnc_options_json    TEXT NOT NULL DEFAULT '{}',
    sort_order          INTEGER NOT NULL DEFAULT 0,
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS folder_jumps (
    folder_id    TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    seq          INTEGER NOT NULL,
    jump_host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE RESTRICT,
    PRIMARY KEY (folder_id, seq)
);

CREATE TABLE IF NOT EXISTS ssh_host_jumps (
    host_id          TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE CASCADE,
    seq              INTEGER NOT NULL,
    jump_host_id     TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE RESTRICT,
    PRIMARY KEY (host_id, seq),
    CHECK (host_id != jump_host_id)
);

CREATE TABLE IF NOT EXISTS ssh_sessions (
    id             TEXT PRIMARY KEY,
    host_id        TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE CASCADE,
    status         TEXT NOT NULL CHECK (status IN ('connecting', 'active', 'detached', 'disconnected', 'error')),
    remote_banner  TEXT NOT NULL DEFAULT '',
    error_message  TEXT NOT NULL DEFAULT '',
    started_at     TEXT NOT NULL,
    ended_at       TEXT
);

CREATE TABLE IF NOT EXISTS app_settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS command_snippets (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    category     TEXT NOT NULL DEFAULT '',
    command      TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    tags_json    TEXT NOT NULL DEFAULT '[]',
    send_enter   INTEGER NOT NULL DEFAULT 1,
    pinned       INTEGER NOT NULL DEFAULT 0,
    sort_order   INTEGER NOT NULL DEFAULT 0,
    use_count    INTEGER NOT NULL DEFAULT 0,
    last_used_at TEXT,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_ssh_hosts_folder ON ssh_hosts(folder_id);
CREATE INDEX IF NOT EXISTS idx_folder_jumps_jump ON folder_jumps(jump_host_id);
CREATE INDEX IF NOT EXISTS idx_ssh_host_jumps_jump ON ssh_host_jumps(jump_host_id);
CREATE INDEX IF NOT EXISTS idx_ssh_sessions_host ON ssh_sessions(host_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_command_snippets_cat ON command_snippets(category, pinned DESC, sort_order ASC);
`
