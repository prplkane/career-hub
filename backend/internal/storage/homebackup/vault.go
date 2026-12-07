package homebackup

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
	"careerhub.local/backend/internal/storage/sqlitestore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// Vault holds an unlocked encrypted Data Home's keys for one backup, restore
// or recovery call. A nil *Vault means a plain Home. Backups of an encrypted
// Home copy stored bytes, so sealed files and the database stay ciphertext;
// the Vault is used only to validate their content and to authenticate the
// archive. The caller owns it and calls Forget when the operation returns.
type Vault struct {
	context  sealedfile.Context
	keyState []byte

	fileKey         []byte
	macKey          []byte
	documentWrapKey []byte
	database        *sqlitestore.DatabaseKey
}

// NewVault derives the backup keys from an unlocked vault. It does not keep v.
func NewVault(v *vaultkey.Vault) (_ *Vault, problem *Error) {
	if v == nil {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	state := v.State()
	keyState, err := state.CanonicalBytes()
	if err != nil {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	out := &Vault{context: sealedfile.Context{DataHomeID: state.DataHomeID, KeyID: state.KeyID}, keyState: keyState}
	defer func() {
		if problem != nil {
			out.Forget()
		}
	}()
	for purpose, target := range map[vaultkey.Purpose]*[]byte{
		vaultkey.PurposeFiles:           &out.fileKey,
		vaultkey.PurposeBackupMAC:       &out.macKey,
		vaultkey.PurposeDocumentKeyWrap: &out.documentWrapKey,
	} {
		if *target, err = v.Subkey(purpose); err != nil {
			return out, failure("BACKUP_VAULT_INVALID")
		}
	}
	databaseKey, err := v.Subkey(vaultkey.PurposeDatabase)
	if err != nil {
		return out, failure("BACKUP_VAULT_INVALID")
	}
	out.database, err = sqlitestore.RegisterDatabaseKey(databaseKey)
	clear(databaseKey)
	if err != nil {
		return out, failure("BACKUP_VAULT_INVALID")
	}
	return out, nil
}

// Forget clears every key; the Vault is unusable afterwards.
func (v *Vault) Forget() {
	if v == nil {
		return
	}
	for _, key := range [][]byte{v.fileKey, v.macKey, v.documentWrapKey} {
		clear(key)
	}
	v.fileKey, v.macKey, v.documentWrapKey = nil, nil, nil
	if v.database != nil {
		v.database.Forget()
		v.database = nil
	}
}

// matchHome requires a vault exactly for an encrypted Home, and that vault's
// own Home: a plain Home is backed up and restored without one.
func (v *Vault) matchHome(home datahome.Info) *Error {
	encrypted := home.FormatVersion == datahome.EncryptedFormatVersion
	switch {
	case encrypted && v == nil:
		return failure("BACKUP_VAULT_REQUIRED")
	case !encrypted && v != nil, v != nil && v.context.DataHomeID != home.DataHomeID:
		return failure("BACKUP_VAULT_MISMATCH")
	}
	return nil
}

// MatchHome reports whether v fits home: an encrypted Home needs the vault of
// its own Data Home, a plain Home needs none.
func (v *Vault) MatchHome(home datahome.Info) *Error { return v.matchHome(home) }

func (*Vault) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[backup vault]") }

func (v *Vault) databaseKey() *sqlitestore.DatabaseKey {
	if v == nil {
		return nil
	}
	return v.database
}

// unseal returns the plaintext of stored bytes that a Home holds at relative.
// A sealed-class path must hold a file sealed under this vault; a plain-class
// path is returned as stored.
func (v *Vault) unseal(relative string, stored []byte) ([]byte, *Error) {
	if v == nil {
		return stored, nil
	}
	sealed, pathProblem := runtimepaths.SealedHomePath(relative)
	if pathProblem != nil {
		return nil, failure("BACKUP_PATH_INVALID")
	}
	if !sealed {
		return stored, nil
	}
	if v.fileKey == nil {
		return nil, failure("BACKUP_VAULT_INVALID")
	}
	if !sealedfile.IsSealed(stored) {
		return nil, failure("BACKUP_PAYLOAD_NOT_SEALED")
	}
	plain, err := sealedfile.Open(stored, v.fileKey, v.context)
	if err != nil {
		return nil, failure("BACKUP_PAYLOAD_SEAL_INVALID")
	}
	return plain, nil
}

// storedLimit is the stored-size ceiling of a file whose plaintext limit is
// limit: sealed-class files carry the constant sealing overhead.
func (v *Vault) storedLimit(relative string, limit int64) int64 {
	if v == nil {
		return limit
	}
	if sealed, _ := runtimepaths.SealedHomePath(relative); sealed {
		return limit + int64(sealedfile.Overhead)
	}
	return limit
}

func openDatabaseReadOnly(ctx context.Context, path string, v *Vault) (*sql.DB, error) {
	if key := v.databaseKey(); key != nil {
		return sqlitestore.OpenReadOnlyEncrypted(ctx, path, key)
	}
	if v != nil {
		return nil, sqlitestore.ErrInvalidDatabaseKey
	}
	return sqlitestore.OpenReadOnly(ctx, path)
}

func openDatabaseReadWriteExisting(ctx context.Context, path string, v *Vault) (*sql.DB, error) {
	if key := v.databaseKey(); key != nil {
		return sqlitestore.OpenReadWriteExistingEncrypted(ctx, path, key)
	}
	if v != nil {
		return nil, sqlitestore.ErrInvalidDatabaseKey
	}
	return sqlitestore.OpenReadWriteExisting(ctx, path)
}

func backupDatabaseIntoEmpty(ctx context.Context, source *sql.Conn, destination string, v *Vault) error {
	if key := v.databaseKey(); key != nil {
		return sqlitestore.BackupIntoEmptyEncrypted(ctx, source, destination, key)
	}
	if v != nil {
		return sqlitestore.ErrInvalidDatabaseKey
	}
	return sqlitestore.BackupIntoEmpty(ctx, source, destination)
}

// standaloneHeader reports whether the first block of a stored database image
// is a standalone rollback-journal database (file format bytes 18 and 19 are
// 1), decrypting it under the vault's database key when the Home is encrypted.
func standaloneHeader(firstBlock []byte, v *Vault) bool {
	if v != nil && v.databaseKey() == nil {
		return false
	}
	header, err := sqlitestore.DatabaseHeader(firstBlock, v.databaseKey())
	return err == nil && bytes.HasPrefix(header, []byte("SQLite format 3\x00")) && header[18] == 1 && header[19] == 1
}
