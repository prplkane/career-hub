package sqlitestore

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"sync"

	"github.com/ncruces/go-sqlite3/vfs"
	"github.com/ncruces/go-sqlite3/vfs/adiantum"
	adiantumcipher "lukechampine.com/adiantum"
	"lukechampine.com/adiantum/hbsh"
)

// vaultVFS is the encrypting VFS for databases opened with a DatabaseKey. It
// wraps the default VFS with Adiantum, so main database pages, rollback
// journals and write-ahead logs are encrypted before they reach the disk.
const vaultVFS = "careerhub-vault"

// DatabaseKeyBytes is the length of a database encryption key.
const DatabaseKeyBytes = 32

var (
	// ErrInvalidDatabaseKey reports a key of the wrong length or a forgotten key.
	ErrInvalidDatabaseKey = errors.New("SQLite database key is invalid")
	// ErrDatabaseKeyMismatch reports an existing file that the key does not
	// decrypt to a SQLite database: a wrong key, or a file that is not encrypted.
	ErrDatabaseKeyMismatch = errors.New("SQLite database key does not match the database")
	// ErrNotPlainDatabase reports a plain read-write open of a file that does
	// not begin with the SQLite header, such as an encrypted database.
	ErrNotPlainDatabase = errors.New("SQLite file is not a plain database")
)

// sqliteHeader begins page 1 of every SQLite database.
const sqliteHeader = "SQLite format 3\x00"

// cipherBlockBytes is the Adiantum VFS block size; block 0 holds page 1's header.
const cipherBlockBytes = 4096

func init() {
	vfs.Register(vaultVFS, adiantum.Wrap(vfs.Find(""), registryCipher{}))
}

// databaseKeys maps opaque key ids to key bytes held in process memory. URIs
// carry only the id: the driver exposes URI parameters to VFS code and a URI
// can reach error paths, so key material never appears in one.
var databaseKeys = struct {
	sync.RWMutex
	byID map[string][]byte
}{byID: map[string][]byte{}}

// DatabaseKey is a handle to a registered database key. It holds no key bytes.
type DatabaseKey struct{ id string }

// RegisterDatabaseKey copies key into process memory and returns its handle.
// The caller owns the handle and calls Forget when no new connection may open.
func RegisterDatabaseKey(key []byte) (*DatabaseKey, error) {
	if len(key) != DatabaseKeyBytes {
		return nil, ErrInvalidDatabaseKey
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, err
	}
	id := "dbk_" + hex.EncodeToString(idBytes[:])
	databaseKeys.Lock()
	databaseKeys.byID[id] = bytes.Clone(key)
	databaseKeys.Unlock()
	return &DatabaseKey{id: id}, nil
}

// Forget clears and removes the key. Connections already open keep working,
// because each file keeps its own cipher; new connections fail closed.
func (k *DatabaseKey) Forget() {
	if k == nil {
		return
	}
	databaseKeys.Lock()
	if key, ok := databaseKeys.byID[k.id]; ok {
		clear(key)
		delete(databaseKeys.byID, k.id)
	}
	databaseKeys.Unlock()
}

// verifyDatabaseKey decrypts the first block of an existing database file and
// requires the SQLite header, before SQLite opens anything. SQLite itself would
// treat a wrong key's garbage as a damaged database and could delete a hot
// rollback journal or WAL file, losing committed data. An empty file is a new
// database and passes. The check reads the file once; the caller's guards still
// own the path.
func verifyDatabaseKey(path string, key *DatabaseKey) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	block := make([]byte, cipherBlockBytes)
	n, err := io.ReadFull(file, block)
	if n == 0 && err == io.EOF {
		return nil
	}
	if err != nil {
		return ErrDatabaseKeyMismatch
	}
	cipher := registryCipher{}.HBSH(registryCipher{}.KDF(key.id))
	if cipher == nil {
		return ErrInvalidDatabaseKey
	}
	var tweak [8]byte // block offset 0, little-endian
	if !bytes.HasPrefix(cipher.Decrypt(block, tweak[:]), []byte(sqliteHeader)) {
		return ErrDatabaseKeyMismatch
	}
	return nil
}

// DatabaseHeader returns the 100-byte SQLite header from the first 4096 bytes
// of a database file, decrypted when key is not nil. It lets a caller that
// already holds the file's bytes check the header without opening SQLite.
func DatabaseHeader(firstBlock []byte, key *DatabaseKey) ([]byte, error) {
	if key == nil {
		if len(firstBlock) < 100 {
			return nil, ErrNotPlainDatabase
		}
		return bytes.Clone(firstBlock[:100]), nil
	}
	if !key.registered() {
		return nil, ErrInvalidDatabaseKey
	}
	if len(firstBlock) < cipherBlockBytes {
		return nil, ErrDatabaseKeyMismatch
	}
	cipher := registryCipher{}.HBSH(registryCipher{}.KDF(key.id))
	if cipher == nil {
		return nil, ErrInvalidDatabaseKey
	}
	var tweak [8]byte // block offset 0, little-endian
	block := cipher.Decrypt(bytes.Clone(firstBlock[:cipherBlockBytes]), tweak[:])
	if !bytes.HasPrefix(block, []byte(sqliteHeader)) {
		return nil, ErrDatabaseKeyMismatch
	}
	return bytes.Clone(block[:100]), nil
}

// verifyPlainDatabase refuses a plain read-write open of a non-empty file that
// lacks the SQLite header. Opened read-write, an encrypted database looks
// damaged to SQLite, which could then delete its hot journal or WAL file. A
// missing file is left to SQLite, which refuses it without creating it.
func verifyPlainDatabase(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	header := make([]byte, len(sqliteHeader))
	n, err := io.ReadFull(file, header)
	if n == 0 && err == io.EOF {
		return nil
	}
	if err != nil || string(header) != sqliteHeader {
		return ErrNotPlainDatabase
	}
	return nil
}

func (k *DatabaseKey) registered() bool {
	if k == nil {
		return false
	}
	databaseKeys.RLock()
	defer databaseKeys.RUnlock()
	_, ok := databaseKeys.byID[k.id]
	return ok
}

// registryCipher resolves a key id to its registered key. An empty id names a
// temporary file, which gets a fresh random key. An unknown id yields no key,
// so the VFS refuses the open with SQLITE_IOERR_BADKEY.
type registryCipher struct{}

func (registryCipher) KDF(id string) []byte {
	if id == "" {
		key := make([]byte, DatabaseKeyBytes)
		if _, err := rand.Read(key); err != nil {
			return nil
		}
		return key
	}
	databaseKeys.RLock()
	defer databaseKeys.RUnlock()
	key, ok := databaseKeys.byID[id]
	if !ok {
		return nil
	}
	return bytes.Clone(key)
}

func (registryCipher) HBSH(key []byte) *hbsh.HBSH {
	if len(key) != DatabaseKeyBytes {
		return nil
	}
	return adiantumcipher.New(key)
}
