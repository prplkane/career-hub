package startup

import (
	"context"

	"careerhub.local/backend/internal/sidecar/protocol"
	"careerhub.local/backend/internal/sidecar/readonly"
	"careerhub.local/backend/internal/storage/homeencrypt"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/secretstore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// EncryptionOutcome is what one encryption command returns. Prepared is set
// by prepare, Result by migrate, recover and adopt, Listing by the remainder
// list, Removed by removal and Imported by key import. The caller forgets
// Prepared.RecoveryKey.
type EncryptionOutcome struct {
	Prepared homeencrypt.Prepared
	Result   homeencrypt.Result
	Listing  homeencrypt.Listing
	Removed  homeencrypt.RemoveResult
	Imported int
}

// encryptionStores opens the Windows account's credential store: vault key
// slots for the vault, document keys for the pre-migration backup.
type encryptionStores struct {
	slots     func() (vaultkey.Backend, error)
	documents func() (secretstore.Backend, error)
}

func windowsStores() encryptionStores {
	return encryptionStores{
		slots:     func() (vaultkey.Backend, error) { return secretstore.NewWindowsBackend() },
		documents: secretstore.NewWindowsBackend,
	}
}

// RunEncryptionForProcess is a dedicated maintenance entry, like backup: the
// parent has stopped its app child and keeps it stopped until this process
// exits, and the request states that every other writer is stopped. The
// process claims the Home until it exits. The remainder commands need the
// Home this process unlocked before the command.
func RunEncryptionForProcess(ctx context.Context, request protocol.EncryptionRequest) (EncryptionOutcome, error) {
	return runEncryptionForProcess(ctx, request, windowsStores(), processVault)
}

func runEncryptionForProcess(ctx context.Context, request protocol.EncryptionRequest, stores encryptionStores, source vaultSource) (out EncryptionOutcome, problem error) {
	if ctx == nil || ctx.Err() != nil {
		return out, fail("DATA_HOME_STARTUP_CANCELLED")
	}
	if err := readonly.Preflight(request.Start); err != nil {
		return out, workspaceError(err)
	}
	root, pathProblem := runtimepaths.Open(request.Start.DataRoot)
	if pathProblem != nil {
		return out, fail("DATA_HOME_UNAVAILABLE")
	}
	defer func() {
		if err := root.Close(); err != nil && problem == nil {
			problem = fail("DATA_HOME_OWNERSHIP_UNAVAILABLE")
		}
	}()
	if p := root.ClaimForProcess(); p != nil {
		return out, recoveryOwnershipError(p)
	}
	home := homeencrypt.Request{DataRoot: request.Start.DataRoot, Channel: request.Start.Channel, ConfirmWritersStopped: true}
	switch request.Command {
	case protocol.EncryptionAdoptCommand:
		// The Home is plain: nothing was unlocked before this command.
		manager, err := encryptionManager(request.Start.Channel, stores)
		if err != nil {
			return out, err
		}
		documents, p := documentStore(stores)
		if p != nil {
			return out, p
		}
		result, q := homeencrypt.Adopt(ctx, homeencrypt.AdoptRequest{Request: home, ArchiveRelativePath: request.ArchiveRelativePath, RecoveryKey: request.RecoveryKey}, manager, documents)
		if q != nil {
			return out, q
		}
		out.Result = result
	case protocol.EncryptionImportKeysCommand:
		// The adopted Home was unlocked through this account's slot.
		vault, p := backupVault(source)
		if p != nil {
			return out, &homeencrypt.Error{Code: "ENCRYPTION_VAULT_UNAVAILABLE"}
		}
		defer vault.Forget()
		documents, q := documentStore(stores)
		if q != nil {
			return out, &homeencrypt.Error{Code: "ENCRYPTION_VAULT_UNAVAILABLE"}
		}
		imported, r := homeencrypt.ImportDocumentKeys(ctx, homeencrypt.ImportRequest{Request: home, ArchiveRelativePath: request.ArchiveRelativePath}, vault, documents)
		out.Imported = imported
		if r != nil {
			return out, r
		}
	case protocol.EncryptionPrepareCommand, protocol.EncryptionMigrateCommand, protocol.EncryptionRecoverCommand:
		manager, err := encryptionManager(request.Start.Channel, stores)
		if err != nil {
			return out, err
		}
		switch request.Command {
		case protocol.EncryptionPrepareCommand:
			prepared, p := homeencrypt.Prepare(ctx, home, manager)
			if p != nil {
				return out, p
			}
			out.Prepared = prepared
		case protocol.EncryptionMigrateCommand:
			documents, p := documentStore(stores)
			if p != nil {
				return out, p
			}
			result, p := homeencrypt.Migrate(ctx, homeencrypt.MigrateRequest{Request: home, RecoveryKeySavedFor: request.RecoveryKeySavedFor}, manager.Unlock, documents)
			if p != nil {
				return out, p
			}
			out.Result = result
		default:
			result, p := homeencrypt.Recover(ctx, homeencrypt.RecoverRequest{Request: home, DropOlderLogLines: request.DropOlderLogLines}, manager.Unlock)
			if p != nil {
				return out, p
			}
			out.Result = result
		}
	case protocol.EncryptionRemaindersCommand, protocol.EncryptionRemoveRemaindersCommand:
		// homeencrypt admits only an unlocked encrypted Home with no recovery
		// pending (DATA_HOME_LOCKED, DATA_HOME_RECOVERY_REQUIRED) before it
		// reads any archive.
		vault, p := backupVault(source)
		if p != nil {
			return out, &homeencrypt.Error{Code: "ENCRYPTION_VAULT_UNAVAILABLE"}
		}
		defer vault.Forget()
		if request.Command == protocol.EncryptionRemaindersCommand {
			listing, q := homeencrypt.ListRemainders(ctx, home, vault)
			if q != nil {
				return out, q
			}
			out.Listing = listing
			return out, nil
		}
		removals := make([]homeencrypt.Removal, 0, len(request.Remove))
		for _, fingerprint := range request.Remove {
			removals = append(removals, homeencrypt.Removal{Fingerprint: fingerprint})
		}
		removed, q := homeencrypt.RemoveRemainders(ctx, homeencrypt.RemoveRequest{Request: home, Remove: removals}, vault)
		out.Removed = removed
		if q != nil {
			return out, q
		}
	default:
		return out, fail("SIDECAR_COMMAND_UNSUPPORTED")
	}
	return out, nil
}

// documentStore opens the document key store. The migration's plain backup
// reads document keys from it; key import writes them.
func documentStore(stores encryptionStores) (secretstore.Backend, *homeencrypt.Error) {
	if stores.documents == nil {
		return nil, &homeencrypt.Error{Code: "ENCRYPTION_BACKUP_FAILED"}
	}
	documents, err := stores.documents()
	if err != nil || secretstore.IsNilBackend(documents) {
		return nil, &homeencrypt.Error{Code: "ENCRYPTION_BACKUP_FAILED"}
	}
	return documents, nil
}

func encryptionManager(channel string, stores encryptionStores) (*vaultkey.Manager, error) {
	if stores.slots == nil {
		return nil, &homeencrypt.Error{Code: "ENCRYPTION_VAULT_UNAVAILABLE"}
	}
	slots, err := stores.slots()
	if err != nil || slots == nil {
		return nil, &homeencrypt.Error{Code: "ENCRYPTION_VAULT_UNAVAILABLE"}
	}
	manager, err := vaultkey.NewManager(channel, slots, nil)
	if err != nil {
		return nil, &homeencrypt.Error{Code: "ENCRYPTION_VAULT_UNAVAILABLE"}
	}
	return manager, nil
}
