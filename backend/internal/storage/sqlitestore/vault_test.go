package sqlitestore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	vaultMarker       = "vault-plaintext-marker-7c1e"
	cipherKnownAnswer = "bd2907e3cd202fc27efdaba6594ec58fd586d3fd2b8a343b09e0a06cfc4b23fc"
)

func newDatabaseKey(t *testing.T) (*DatabaseKey, []byte) {
	t.Helper()
	raw := make([]byte, DatabaseKeyBytes)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	key, err := RegisterDatabaseKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(key.Forget)
	return key, raw
}

func reserveEmpty(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// encryptedFixture copies a plain fixture holding vaultMarker into an
// encrypted database at path, through the same backup production uses.
func encryptedFixture(t *testing.T, ctx context.Context, path string, key *DatabaseKey) {
	t.Helper()
	plain := filepath.Join(filepath.Dir(path), "plain-"+filepath.Base(path))
	createFixture(t, plain)
	writer, err := OpenReadWriteExisting(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err = writer.ExecContext(ctx, "INSERT INTO sample VALUES (2,?,NULL,NULL)", vaultMarker); err != nil {
		t.Fatal(err)
	}
	if _, err = writer.ExecContext(ctx, "PRAGMA user_version=7"); err != nil {
		t.Fatal(err)
	}
	conn, err := writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reserveEmpty(t, path)
	if err = BackupIntoEmptyEncrypted(ctx, conn, path, key); err != nil {
		t.Fatal(err)
	}
}

// encryptedCopy writes an encrypted copy of the plain fixture to path.
func encryptedCopy(t *testing.T, ctx context.Context, path string, key *DatabaseKey) {
	t.Helper()
	plain := filepath.Join(filepath.Dir(path), "plain-"+filepath.Base(path))
	createFixture(t, plain)
	reader, err := OpenReadOnly(ctx, plain)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	conn, err := reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reserveEmpty(t, path)
	if err = BackupIntoEmptyEncrypted(ctx, conn, path, key); err != nil {
		t.Fatal(err)
	}
}

func assertNoPlaintext(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		t.Fatalf("%s is empty", filepath.Base(path))
	}
	if bytes.HasPrefix(raw, []byte("SQLite format 3")) || bytes.Contains(raw, []byte(vaultMarker)) || bytes.Contains(raw, []byte("CREATE TABLE")) {
		t.Fatalf("%s holds plaintext", filepath.Base(path))
	}
}

func TestEncryptedBackupRoundTripLeavesNoPlaintext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newDatabaseKey(t)
	path := ownedPath(t, "vault.sqlite")
	encryptedFixture(t, ctx, path, key)
	assertNoPlaintext(t, path)

	reader, err := OpenReadOnlyEncrypted(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = VerifyBackup(ctx, conn, 7); err != nil {
		t.Fatal(err)
	}
	var text string
	if err = conn.QueryRowContext(ctx, "SELECT text_value FROM sample WHERE id=2").Scan(&text); err != nil || text != vaultMarker {
		t.Fatalf("encrypted read %q %v", text, err)
	}
	conn.Close()
	reader.Close()

	// An encrypted-to-encrypted copy stays encrypted.
	source, err := OpenReadWriteExistingEncrypted(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	sourceConn, err := source.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sourceConn.Close()
	copyPath := ownedPath(t, "copy.sqlite")
	reserveEmpty(t, copyPath)
	if err = BackupIntoEmptyEncrypted(ctx, sourceConn, copyPath, key); err != nil {
		t.Fatal(err)
	}
	assertNoPlaintext(t, copyPath)
}

func TestEncryptedWritesThroughJournalAndWAL(t *testing.T) {
	for _, mode := range []string{"delete", "wal"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			key, _ := newDatabaseKey(t)
			path := ownedPath(t, "vault.sqlite")
			encryptedFixture(t, ctx, path, key)
			db, err := OpenReadWriteExistingEncrypted(ctx, path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var got string
			if err = db.QueryRowContext(ctx, "PRAGMA journal_mode="+mode).Scan(&got); err != nil || got != mode {
				t.Fatalf("journal mode %q %v", got, err)
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.ExecContext(ctx, "UPDATE sample SET text_value=? WHERE id=1", vaultMarker+"-updated"); err != nil {
				t.Fatal(err)
			}
			if mode == "delete" {
				// The rollback journal exists while the write transaction is open.
				assertNoPlaintext(t, path+"-journal")
			}
			if err = tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if mode == "wal" {
				// Committed pages sit in the WAL until a checkpoint.
				assertNoPlaintext(t, path+"-wal")
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			assertNoPlaintext(t, path)
			reader, err := OpenReadOnlyEncrypted(ctx, path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if err = reader.QueryRowContext(ctx, "SELECT text_value FROM sample WHERE id=1").Scan(&got); err != nil || got != vaultMarker+"-updated" {
				t.Fatalf("reopened %q %v", got, err)
			}
		})
	}
}

func TestEncryptedDatabaseFailsClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key, _ := newDatabaseKey(t)
	path := ownedPath(t, "vault.sqlite")
	encryptedFixture(t, ctx, path, key)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	readFails := func(t *testing.T, db *sql.DB, err error) {
		t.Helper()
		if err != nil {
			return
		}
		defer db.Close()
		var text string
		if err = db.QueryRowContext(ctx, "SELECT text_value FROM sample WHERE id=2").Scan(&text); err == nil {
			t.Fatalf("read succeeded: %q", text)
		}
		if strings.Contains(err.Error(), key.id) {
			t.Fatal("error text names the key id")
		}
	}
	t.Run("plain open", func(t *testing.T) {
		db, err := OpenReadOnly(ctx, path)
		readFails(t, db, err)
	})
	t.Run("wrong key", func(t *testing.T) {
		other, _ := newDatabaseKey(t)
		db, err := OpenReadOnlyEncrypted(ctx, path, other)
		readFails(t, db, err)
		db, err = OpenReadWriteExistingEncrypted(ctx, path, other)
		readFails(t, db, err)
	})
	t.Run("forgotten key", func(t *testing.T) {
		gone, _ := newDatabaseKey(t)
		gone.Forget()
		if _, err := OpenReadOnlyEncrypted(ctx, path, gone); !errors.Is(err, ErrInvalidDatabaseKey) {
			t.Fatalf("forgotten key %v", err)
		}
		if _, err := OpenReadOnlyEncrypted(ctx, path, nil); !errors.Is(err, ErrInvalidDatabaseKey) {
			t.Fatalf("nil key %v", err)
		}
		// A URI naming a forgotten id resolves no key.
		dsn, err := readOnlyURI(path, gone)
		if err != nil {
			t.Fatal(err)
		}
		db, err := openURI(ctx, dsn)
		readFails(t, db, err)
	})
	t.Run("no key on the encrypting VFS", func(t *testing.T) {
		dsn, err := readWriteURI(path, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(dsn)
		q := u.Query()
		q.Set("vfs", vaultVFS)
		u.RawQuery = q.Encode()
		db, err := openURI(ctx, u.String())
		if err == nil {
			_, err = db.ExecContext(ctx, "CREATE TABLE leak (v TEXT)")
			db.Close()
		}
		if err == nil {
			t.Fatal("write without a key succeeded")
		}
	})
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a failed open changed the encrypted database")
	}
	if _, err = os.Stat(path + "-journal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a failed open left a journal")
	}
}

func TestEncryptedURIsCarryOnlyTheKeyID(t *testing.T) {
	key, raw := newDatabaseKey(t)
	path := ownedPath(t, "vault.sqlite")
	ro, err := readOnlyURI(path, key)
	if err != nil {
		t.Fatal(err)
	}
	rw, err := readWriteURI(path, false, key)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := readWriteURI(path, true, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, dsn := range []string{ro, rw, backup} {
		if strings.Contains(strings.ToLower(dsn), hex.EncodeToString(raw)) || bytes.Contains([]byte(dsn), raw) {
			t.Fatal("key material in URI")
		}
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if q.Get("vfs") != vaultVFS || q.Get("textkey") != key.id || !strings.HasPrefix(key.id, "dbk_") {
			t.Fatalf("encryption parameters %v", q)
		}
		if _, ok := q["key"]; ok {
			t.Fatal("raw key parameter")
		}
		if _, ok := q["hexkey"]; ok {
			t.Fatal("hex key parameter")
		}
	}
	plain, err := readOnlyURI(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "vfs=") || strings.Contains(plain, "textkey") {
		t.Fatal("plain URI selects encryption")
	}
}

func TestRegisterDatabaseKeyCopiesAndValidates(t *testing.T) {
	for _, size := range []int{0, 16, 31, 33, 64} {
		if _, err := RegisterDatabaseKey(make([]byte, size)); !errors.Is(err, ErrInvalidDatabaseKey) {
			t.Fatalf("size %d accepted", size)
		}
	}
	raw := bytes.Repeat([]byte{7}, DatabaseKeyBytes)
	key, err := RegisterDatabaseKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Forget()
	raw[0] = 9
	if got := (registryCipher{}).KDF(key.id); len(got) != DatabaseKeyBytes || got[0] != 7 {
		t.Fatal("registry aliases the caller's buffer")
	}
	if (registryCipher{}).KDF("dbk_unknown") != nil {
		t.Fatal("unknown id resolved")
	}
	if len((registryCipher{}).KDF("")) != DatabaseKeyBytes {
		t.Fatal("temporary files need a random key")
	}
	var nilKey *DatabaseKey
	nilKey.Forget()
}

// TestDatabaseCipherKnownAnswer pins the page cipher. Encrypted databases on
// disk depend on these exact bytes, so a dependency upgrade that changes them
// must fail here, not on an owner's data.
func TestDatabaseCipherKnownAnswer(t *testing.T) {
	key := make([]byte, DatabaseKeyBytes)
	block := make([]byte, 4096)
	for i := range key {
		key[i] = byte(i)
	}
	for i := range block {
		block[i] = byte(i * 7)
	}
	cipher := (registryCipher{}).HBSH(key)
	if cipher == nil {
		t.Fatal("no cipher for a 32-byte key")
	}
	tweak := []byte{0, 0x10, 0, 0, 0, 0, 0, 0} // page offset 4096, little-endian
	encrypted := cipher.Encrypt(bytes.Clone(block), tweak)
	sum := sha256.Sum256(encrypted)
	if got := hex.EncodeToString(sum[:]); got != cipherKnownAnswer {
		t.Fatalf("database cipher output changed: %s", got)
	}
	if !bytes.Equal(cipher.Decrypt(encrypted, tweak), block) {
		t.Fatal("database cipher does not round-trip")
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(to, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestWrongKeyNeverTouchesCrashFiles copies a database as a crash would leave
// it: with an uncommitted rollback journal, or with committed rows that are
// only in the WAL. Left to itself, SQLite under a wrong key reads garbage and
// deletes those files, losing the rows. The key check must refuse the open
// before SQLite runs, and the right key must still recover the data.
func TestWrongKeyNeverTouchesCrashFiles(t *testing.T) {
	for _, mode := range []string{"delete", "wal"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			key, _ := newDatabaseKey(t)
			path := ownedPath(t, "vault.sqlite")
			encryptedFixture(t, ctx, path, key)
			db, err := OpenReadWriteExistingEncrypted(ctx, path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var got string
			if err = db.QueryRowContext(ctx, "PRAGMA journal_mode="+mode).Scan(&got); err != nil || got != mode {
				t.Fatalf("journal mode %q %v", got, err)
			}
			for _, pragma := range []string{"PRAGMA cache_size=1", "PRAGMA wal_autocheckpoint=0"} {
				if _, err = db.ExecContext(ctx, pragma); err != nil {
					t.Fatal(err)
				}
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 50; i++ {
				if _, err = tx.ExecContext(ctx, "INSERT INTO sample VALUES (NULL,?,randomblob(3000),NULL)", "crash-row"); err != nil {
					t.Fatal(err)
				}
			}
			side, wantRows := "-journal", 0
			if mode == "wal" {
				// Commit, but keep the rows only in the WAL.
				if err = tx.Commit(); err != nil {
					t.Fatal(err)
				}
				side, wantRows = "-wal", 50
			}
			crash := filepath.Join(filepath.Dir(path), "crash.sqlite")
			copyFile(t, path, crash)
			copyFile(t, path+side, crash+side)
			if mode == "delete" {
				_ = tx.Rollback()
			}
			sideBefore, _ := os.ReadFile(crash + side)
			mainBefore, _ := os.ReadFile(crash)

			other, _ := newDatabaseKey(t)
			for _, open := range []func(context.Context, string, *DatabaseKey) (*sql.DB, error){OpenReadWriteExistingEncrypted, OpenReadOnlyEncrypted} {
				wrong, err := open(ctx, crash, other)
				if err == nil {
					wrong.Close()
					t.Fatal("wrong key opened the database")
				}
				if !errors.Is(err, ErrDatabaseKeyMismatch) {
					t.Fatalf("wrong key error %v", err)
				}
			}
			// A plain read-write open is refused before SQLite runs; a plain
			// read-only open fails on its first read without touching the files.
			if wrong, err := OpenReadWriteExisting(ctx, crash); err == nil || !errors.Is(err, ErrNotPlainDatabase) {
				if wrong != nil {
					wrong.Close()
				}
				t.Fatalf("plain read-write open of an encrypted file: %v", err)
			}
			if wrong, err := OpenReadOnly(ctx, crash); err == nil {
				var n int
				if wrong.QueryRowContext(ctx, "SELECT count(*) FROM sample").Scan(&n) == nil {
					t.Fatal("plain read-only open read an encrypted file")
				}
				wrong.Close()
			}
			sideAfter, err := os.ReadFile(crash + side)
			if err != nil || !bytes.Equal(sideBefore, sideAfter) {
				t.Fatalf("%s changed or removed: %v", side, err)
			}
			if mainAfter, _ := os.ReadFile(crash); !bytes.Equal(mainBefore, mainAfter) {
				t.Fatal("main file changed")
			}

			right, err := OpenReadWriteExistingEncrypted(ctx, crash, key)
			if err != nil {
				t.Fatal(err)
			}
			defer right.Close()
			var rows int
			if err = right.QueryRowContext(ctx, "SELECT count(*) FROM sample WHERE text_value='crash-row'").Scan(&rows); err != nil || rows != wantRows {
				t.Fatalf("recovered rows %d %v", rows, err)
			}
		})
	}
}

func TestKeyCheckRefusesPlainAndShortFiles(t *testing.T) {
	ctx := context.Background()
	key, _ := newDatabaseKey(t)
	plain := ownedPath(t, "plain.sqlite")
	createFixture(t, plain)
	if _, err := OpenReadOnlyEncrypted(ctx, plain, key); !errors.Is(err, ErrDatabaseKeyMismatch) {
		t.Fatalf("plain file %v", err)
	}
	short := ownedPath(t, "short.sqlite")
	if err := os.WriteFile(short, make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReadWriteExistingEncrypted(ctx, short, key); !errors.Is(err, ErrDatabaseKeyMismatch) {
		t.Fatalf("short file %v", err)
	}
	missing := ownedPath(t, "missing.sqlite")
	if _, err := OpenReadWriteExistingEncrypted(ctx, missing, key); err == nil {
		t.Fatal("missing file opened")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("encrypted open created a missing database")
	}
}

// TestGoldenEncryptedDatabaseOpens reads a database encrypted when this format
// was introduced, under the fixed key 00..1f. It covers the whole on-disk
// layout (cipher, block size, tweak and VFS), not only the cipher primitive,
// so a driver upgrade that cannot read existing files fails here.
func TestGoldenEncryptedDatabaseOpens(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "golden-vault-v1.hex"))
	if err != nil {
		t.Fatal(err)
	}
	image, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(image) != 4096 {
		t.Fatalf("fixture %d bytes %v", len(image), err)
	}
	raw := make([]byte, DatabaseKeyBytes)
	for i := range raw {
		raw[i] = byte(i)
	}
	key, err := RegisterDatabaseKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Forget()
	path := ownedPath(t, "golden.sqlite")
	if err = os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
	}
	assertNoPlaintext(t, path)
	db, err := OpenReadOnlyEncrypted(context.Background(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	var integrity string
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 24301 {
		t.Fatalf("golden user_version %d %v", version, err)
	}
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("golden integrity %q %v", integrity, err)
	}
}

func TestDatabaseHeaderDecryptsTheFirstBlock(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("testdata", "golden-vault-v1.hex"))
	if err != nil {
		t.Fatal(err)
	}
	image, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, DatabaseKeyBytes)
	for i := range raw {
		raw[i] = byte(i)
	}
	key, err := RegisterDatabaseKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Forget()
	original := bytes.Clone(image)
	header, err := DatabaseHeader(image, key)
	if err != nil || len(header) != 100 || string(header[:16]) != sqliteHeader {
		t.Fatalf("header %x %v", header, err)
	}
	if version := int(header[60])<<24 | int(header[61])<<16 | int(header[62])<<8 | int(header[63]); version != 24301 {
		t.Fatalf("user_version %d", version)
	}
	if !bytes.Equal(image, original) {
		t.Fatal("caller's bytes were changed")
	}
	other, err := RegisterDatabaseKey(bytes.Repeat([]byte{7}, DatabaseKeyBytes))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Forget()
	if _, err = DatabaseHeader(image, other); !errors.Is(err, ErrDatabaseKeyMismatch) {
		t.Fatalf("wrong key %v", err)
	}
	if _, err = DatabaseHeader(image[:100], key); !errors.Is(err, ErrDatabaseKeyMismatch) {
		t.Fatalf("short block %v", err)
	}
	other.Forget()
	if _, err = DatabaseHeader(image, other); !errors.Is(err, ErrInvalidDatabaseKey) {
		t.Fatalf("forgotten key %v", err)
	}
	if plain, err := DatabaseHeader(image, nil); err != nil || string(plain[:16]) == sqliteHeader {
		t.Fatalf("encrypted bytes read as a plain header: %v", err)
	}
	if _, err = DatabaseHeader(image[:99], nil); !errors.Is(err, ErrNotPlainDatabase) {
		t.Fatalf("short plain %v", err)
	}
}
