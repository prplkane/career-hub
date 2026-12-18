package homeencrypt

import (
	"context"
	"errors"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/documents/keys"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// Restoring an encrypted backup on a new PC happens in three steps, each
// leaving a consistent Home:
//
//  1. Adopt makes the new PC's fresh plain Home the backup's Home: it opens
//     the backup's vault with the owner's recovery key, stores the vault key in
//     this account's Windows slot, gives the Home the backup's identity and
//     key state, and encrypts it with Migrate. A crash part way is finished by
//     Recover through the Windows slot, like any migration.
//  2. ImportDocumentKeys stores the backup's document keys in this account's
//     credential store.
//  3. The ordinary restore then replaces the Home's contents with the backup.
//
// Only Adopt needs the recovery key. Steps 2 and 3 open the vault through the
// Windows slot, so they can be retried without it.

// documentKeyStatePath marks a Home that has stored documents of its own.
const documentKeyStatePath = "documents/key_state.json"

// AdoptRequest names the fresh plain Home, the encrypted backup under its
// backups/ folder, and the recovery key the owner typed. RecoveryKey is never
// returned or reported.
type AdoptRequest struct {
	Request
	ArchiveRelativePath string
	RecoveryKey         string
}

// Adopt makes the fresh plain Home at request.DataRoot the encrypted backup's
// Home on this PC. The Home must be fresh: plain, with no recovery pending, no
// stored documents and no vault key of its own. A Home left part way by an
// earlier Adopt of the same backup may be adopted again. Nothing is written
// until the recovery key opens the backup's vault and the backup
// authenticates under it.
func Adopt(ctx context.Context, request AdoptRequest, manager *vaultkey.Manager, backend keys.Backend) (Result, *Error) {
	if manager == nil {
		return Result{}, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	keyID, p := adoptHome(ctx, request, manager)
	if p != nil {
		return Result{}, p
	}
	checkpoint("after_adopt")
	return Migrate(ctx, MigrateRequest{Request: request.Request, RecoveryKeySavedFor: keyID}, manager.Unlock, backend)
}

// adoptHome does everything before Migrate and returns the adopted key id.
func adoptHome(ctx context.Context, request AdoptRequest, manager *vaultkey.Manager) (_ string, problem *Error) {
	root, home, p := openPlainHome(ctx, request.Request)
	if p != nil {
		return "", p
	}
	defer func() {
		if root.Close() != nil && problem == nil {
			problem = failure("ENCRYPTION_HOME_UNAVAILABLE")
		}
	}()
	if present, e := root.Exists(documentKeyStatePath); e != nil || present {
		if e != nil {
			return "", failure("ENCRYPTION_HOME_UNAVAILABLE")
		}
		return "", failure("ENCRYPTION_ADOPT_HOME_NOT_FRESH")
	}
	ownState, statePresent, e := root.ReadFile(runtimepaths.VaultKeyStateFile, vaultkey.MaxStateBytes)
	if e != nil {
		return "", failure("ENCRYPTION_HOME_UNAVAILABLE")
	}

	archive, q := homebackup.ReadEncryptedArchive(ctx, root, request.ArchiveRelativePath)
	if q != nil {
		return "", archiveFailure(q, "ENCRYPTION_ARCHIVE_INVALID")
	}
	if archive.Manifest.DataHomeChannel != home.Channel {
		return "", failure("ENCRYPTION_ADOPT_CHANNEL_MISMATCH")
	}
	// An abandoned preparation may have left its key state behind. It can
	// be replaced only if it belongs to this still-plain Home and no bytes
	// were encrypted under it. A malformed or foreign state stays untouched.
	replaceUnused := statePresent && string(ownState) != string(archive.KeyStateBytes)
	if replaceUnused {
		state, err := vaultkey.ParseState(ownState)
		if err != nil || state.DataHomeID != home.DataHomeID {
			return "", failure("ENCRYPTION_ADOPT_HOME_NOT_FRESH")
		}
	} else if statePresent && home.DataHomeID != archive.KeyState.DataHomeID {
		return "", failure("ENCRYPTION_ADOPT_HOME_NOT_FRESH")
	}

	vault, err := manager.Recover(archive.KeyState, request.RecoveryKey)
	if err != nil {
		return "", recoveryFailure(err)
	}
	defer vault.Forget()
	backupVault, q := homebackup.NewVault(vault)
	if q != nil {
		return "", failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	q = homebackup.AuthenticateArchive(ctx, root, request.ArchiveRelativePath, backupVault)
	backupVault.Forget()
	if q != nil {
		return "", archiveFailure(q, "ENCRYPTION_ARCHIVE_INVALID")
	}
	s, p := surveyHome(ctx, root)
	if p != nil {
		return "", p
	}
	if p := untouched(ctx, root, s); p != nil {
		return "", p
	}

	// The key opens the backup. From here on the Home and the credential store
	// change; each step can be repeated by running Adopt again.
	created, err := manager.AdoptWindowsSlot(vault)
	if err != nil {
		var known *vaultkey.Error
		if errors.As(err, &known) && known.Code == vaultkey.CodeSlotConflict {
			return "", failure("ENCRYPTION_CREDENTIAL_CONFLICT")
		}
		return "", failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	stateWritten := statePresent && !replaceUnused
	defer func() {
		// A slot this call wrote, for a key state it never wrote, protects
		// nothing: take it away again.
		if problem != nil && created && !stateWritten {
			_ = manager.DiscardWindowsSlot(archive.KeyState)
		}
	}()
	if replaceUnused {
		if removed, e := root.RemoveFile(runtimepaths.VaultKeyStateFile, ownState); e != nil || !removed {
			return "", failure("ENCRYPTION_CLEANUP_FAILED")
		}
		// Retain the old Windows slot: another copy of a Home with that
		// identity may still depend on it.
		statePresent = false
	}
	checkpoint("after_adopt_slot")
	if home.DataHomeID != archive.KeyState.DataHomeID {
		marker, present, e := root.ReadFile(datahome.MarkerPath, datahome.MaxMarkerBytes)
		if e != nil || !present {
			return "", failure("DATA_HOME_UNAVAILABLE")
		}
		adopted, q := datahome.MarkerBytesFor(home.Channel, archive.KeyState.DataHomeID, 2)
		if q != nil {
			return "", failure("ENCRYPTION_MARKER_UNWRITTEN")
		}
		if committed, e := root.ReplaceFile(datahome.MarkerPath, marker, adopted); e != nil || !committed {
			return "", failure("ENCRYPTION_MARKER_UNWRITTEN")
		}
		checkpoint("after_adopt_marker")
	}
	if !statePresent {
		if written, e := root.CreateFile(runtimepaths.VaultKeyStateFile, archive.KeyStateBytes); e != nil || !written {
			return "", failure("ENCRYPTION_VAULT_STATE_UNWRITTEN")
		}
		stateWritten = true
	}
	return archive.KeyState.KeyID, nil
}

// ImportRequest names the adopted, encrypted Home and the backup it adopted.
type ImportRequest struct {
	Request
	ArchiveRelativePath string
}

// ImportDocumentKeys stores the document keys of the backup at
// request.ArchiveRelativePath in this account's credential store. The process
// must have unlocked the adopted Home first, as the maintenance process does
// before every command, and vault is that Home's vault: the backup must
// authenticate under it. Keys already stored with the same bytes are left
// alone; a different key under the same id is never overwritten. It returns
// how many keys it stored.
func ImportDocumentKeys(ctx context.Context, request ImportRequest, vault *homebackup.Vault, backend keys.Backend) (imported int, problem *Error) {
	if backend == nil {
		return 0, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	problem = withEncryptedHome(ctx, request.Request, vault, func(root *runtimepaths.Root) *Error {
		manager, err := keys.NewManager(request.Channel, backend, nil)
		if err != nil {
			return failure("ENCRYPTION_VAULT_UNAVAILABLE")
		}
		home, p := readMarker(root)
		if p != nil {
			return p
		}
		documentKeys, q := homebackup.ArchiveDocumentKeys(ctx, root, request.ArchiveRelativePath, vault)
		if q != nil {
			return archiveFailure(q, "ENCRYPTION_ARCHIVE_MISMATCH")
		}
		defer func() {
			for _, key := range documentKeys {
				clear(key)
			}
		}()
		for keyID, key := range documentKeys {
			created, err := manager.Import(home.DataHomeID, keyID, key)
			if err != nil {
				var known *keys.Error
				if errors.As(err, &known) && known.Code == keys.CodeKeyConflict {
					return failure("ENCRYPTION_CREDENTIAL_CONFLICT")
				}
				return failure("ENCRYPTION_VAULT_UNAVAILABLE")
			}
			if created {
				imported++
			}
		}
		return nil
	})
	return imported, problem
}

// recoveryFailure names what was wrong with the recovery key, and nothing
// about the key itself.
func recoveryFailure(err error) *Error {
	var known *vaultkey.Error
	if errors.As(err, &known) {
		switch known.Code {
		case vaultkey.CodeRecoveryMalformed:
			return failure("ENCRYPTION_RECOVERY_KEY_MALFORMED")
		case vaultkey.CodeRecoveryIncorrect:
			return failure("ENCRYPTION_RECOVERY_KEY_INCORRECT")
		}
	}
	return failure("ENCRYPTION_VAULT_UNAVAILABLE")
}

// archiveFailure names what is wrong with a backup in the fixed codes the
// app shows. mismatch is the code for a backup whose vault does not match:
// for Adopt, whose vault came from the backup itself, that means it was
// altered; for ImportDocumentKeys it belongs to another Home.
func archiveFailure(problem *homebackup.Error, mismatch string) *Error {
	if problem == nil {
		return failure("ENCRYPTION_ARCHIVE_INVALID")
	}
	switch problem.Code {
	case "BACKUP_ENCRYPTION_REQUIRED":
		return failure("ENCRYPTION_ARCHIVE_PLAIN")
	case "BACKUP_SOURCE_UNAVAILABLE", "BACKUP_SOURCE_CLOSE_FAILED":
		return failure("ENCRYPTION_ARCHIVE_UNAVAILABLE")
	case "BACKUP_VAULT_MISMATCH", "BACKUP_VAULT_REQUIRED":
		return failure(mismatch)
	case "BACKUP_CANCELED":
		return failure("ENCRYPTION_CANCELED")
	case "BACKUP_OWNERSHIP_REQUIRED":
		return failure("ENCRYPTION_OWNERSHIP_REQUIRED")
	}
	return failure("ENCRYPTION_ARCHIVE_INVALID")
}
