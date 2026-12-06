package vaultkey

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"careerhub.local/backend/internal/storage/sqlitestore"
)

const recordMarker = "career-record-marker-41b9"

func registerDatabaseKey(t *testing.T, v *Vault) (*sqlitestore.DatabaseKey, func()) {
	t.Helper()
	subkey, err := v.Subkey(PurposeDatabase)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sqlitestore.RegisterDatabaseKey(subkey)
	clear(subkey)
	if err != nil {
		t.Fatal(err)
	}
	return key, key.Forget
}

// TestRecoveryKeyOpensDatabaseOnFreshAccount follows the whole key path: a new
// vault encrypts a database through its database subkey, the Windows slot is
// lost, and the printed recovery key alone opens the data again.
func TestRecoveryKeyOpensDatabaseOnFreshAccount(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "career-hub.sqlite3")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	backend := newFakeBackend()
	m, err := NewManager("dev", backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stateBytes []byte
	vault, recovery, err := m.Create(testHome, func(s []byte) error { stateBytes = bytes.Clone(s); return nil })
	if err != nil {
		t.Fatal(err)
	}
	printed := recovery.Text()
	recovery.Forget()

	key, forget := registerDatabaseKey(t, vault)
	db, err := sqlitestore.OpenReadWriteExistingEncrypted(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "CREATE TABLE record (v TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO record VALUES (?)", recordMarker); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	forget()
	vault.Forget()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || bytes.Contains(raw, []byte(recordMarker)) || bytes.HasPrefix(raw, []byte("SQLite format 3")) {
		t.Fatal("database written as plaintext")
	}

	// A new Windows account: the slot is gone, the state file and data remain.
	backend.entries = map[string][]byte{}
	state, err := ParseState(stateBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Unlock(state); code(err) != CodeUnavailable {
		t.Fatalf("fresh account unlocked silently: %v", err)
	}
	recovered, err := m.Recover(state, printed)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Forget()
	key, forget = registerDatabaseKey(t, recovered)
	defer forget()
	reader, err := sqlitestore.OpenReadOnlyEncrypted(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var got string
	if err = reader.QueryRowContext(ctx, "SELECT v FROM record").Scan(&got); err != nil || got != recordMarker {
		t.Fatalf("recovered read %q %v", got, err)
	}
	if err = m.StoreWindowsSlot(recovered); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Unlock(state); err != nil {
		t.Fatalf("restored slot %v", err)
	}
}
