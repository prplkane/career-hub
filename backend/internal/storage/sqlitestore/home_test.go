package sqlitestore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Home encryption is process-wide: these tests must not run in parallel.

func homeDatabase(t *testing.T, path string, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := OpenReadWriteExisting(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE sample(value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO sample VALUES (?)", value); err != nil {
		t.Fatal(err)
	}
}

func homeValue(t *testing.T, path string) (string, error) {
	t.Helper()
	db, err := OpenReadOnly(context.Background(), path)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var value string
	err = db.QueryRow("SELECT value FROM sample").Scan(&value)
	return value, err
}

func plainOnDisk(t *testing.T, path string) bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.HasPrefix(raw, []byte(sqliteHeader))
}

func TestHomeEncryptionCoversDatabasesInsideTheHome(t *testing.T) {
	home := filepath.Dir(ownedPath(t, "x"))
	outside := ownedPath(t, "plain.sqlite3")

	// This test simulates one process owning an encrypted Home. End that
	// simulated process before t.TempDir removes its directory. A later test
	// can otherwise reuse the removed folder's inode on Linux and be
	// mistaken for the disabled Home. The production disabled-Home guard
	// remains active throughout every assertion below.
	t.Cleanup(func() {
		homeEncryption.Lock()
		defer homeEncryption.Unlock()
		if homeEncryption.home != nil && !homeEncryption.disabled {
			t.Error("test left an active Home encryption key")
			return
		}
		homeEncryption.home = nil
		homeEncryption.key = nil
		homeEncryption.disabled = false
	})
	key := bytes.Repeat([]byte{0x5a}, DatabaseKeyBytes)
	disable, err := EnableHomeEncryption(home, key)
	if err != nil {
		t.Fatal(err)
	}
	defer disable()
	if again, err := EnableHomeEncryption(home, key); !errors.Is(err, ErrHomeEncryptionActive) {
		if again != nil {
			again()
		}
		t.Fatal("second Home enabled", err)
	}

	inside := filepath.Join(home, "applications", "career_hub.sqlite3")
	homeDatabase(t, inside, "encrypted value")
	homeDatabase(t, outside, "plain value")
	if plainOnDisk(t, inside) || !plainOnDisk(t, outside) {
		t.Fatal("encryption followed the wrong paths")
	}
	if raw, _ := os.ReadFile(inside); bytes.Contains(raw, []byte("encrypted value")) {
		t.Fatal("plaintext row on disk")
	}
	if value, err := homeValue(t, inside); err != nil || value != "encrypted value" {
		t.Fatal(value, err)
	}
	if value, err := homeValue(t, outside); err != nil || value != "plain value" {
		t.Fatal(value, err)
	}
	// The same key given explicitly reads it; the Home is one database key.
	explicit, err := RegisterDatabaseKey(key)
	if err != nil {
		t.Fatal(err)
	}
	defer explicit.Forget()
	if db, err := OpenReadOnlyEncrypted(context.Background(), inside, explicit); err != nil {
		t.Fatal(err)
	} else {
		db.Close()
	}
	// Folder identity, not spelling, decides: another casing is the same Home.
	if runtime.GOOS == "windows" {
		if value, err := homeValue(t, strings.ToUpper(inside[:1])+strings.ToUpper(inside[1:])); err != nil || value != "encrypted value" {
			t.Fatal("respelled path", value, err)
		}
	}

	// A backup into the Home is encrypted even from a plain source.
	source, err := OpenReadWriteExisting(context.Background(), outside)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	conn, err := source.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	copyPath := filepath.Join(home, "applications", "copy.sqlite3")
	if err = os.WriteFile(copyPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = BackupIntoEmpty(context.Background(), conn, copyPath); err != nil {
		t.Fatal(err)
	}
	if plainOnDisk(t, copyPath) {
		t.Fatal("backup into the Home was written plain")
	}
	if value, err := homeValue(t, copyPath); err != nil || value != "plain value" {
		t.Fatal(value, err)
	}

	// Once disabled, the Home's databases fail closed instead of opening plain.
	disable()
	if _, err := homeValue(t, inside); !errors.Is(err, ErrInvalidDatabaseKey) {
		t.Fatal("disabled Home opened", err)
	}
	if _, err := OpenReadWriteExisting(context.Background(), inside); !errors.Is(err, ErrInvalidDatabaseKey) {
		t.Fatal("disabled Home opened for writing", err)
	}
	if value, err := homeValue(t, outside); err != nil || value != "plain value" {
		t.Fatal("outside database after disable", value, err)
	}
	// A disabled Home may be enabled again with the same key.
	again, err := EnableHomeEncryption(home, key)
	if err != nil {
		t.Fatal(err)
	}
	defer again()
	if value, err := homeValue(t, inside); err != nil || value != "encrypted value" {
		t.Fatal(value, err)
	}
}

func TestHomeEncryptionRefusesInvalidInput(t *testing.T) {
	if _, err := EnableHomeEncryption(ownedPath(t, "missing"), make([]byte, DatabaseKeyBytes)); err == nil {
		t.Fatal("missing Home enabled")
	}
	if _, err := EnableHomeEncryption(t.TempDir(), make([]byte, 31)); !errors.Is(err, ErrInvalidDatabaseKey) {
		t.Fatal("short key enabled", err)
	}
}
