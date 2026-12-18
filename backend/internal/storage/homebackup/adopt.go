package homebackup

import (
	"context"

	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// An encrypted archive brought to another PC is opened in two stages. Before
// any key is on the PC, ReadEncryptedArchive verifies every digest and returns
// the vault key state the archive carries, whose recovery slot the owner's
// recovery key opens. With that vault, AuthenticateArchive proves the archive
// was written under it and ArchiveDocumentKeys unwraps its document keys.

// EncryptedArchive is what an encrypted archive says before it is
// authenticated. KeyStateBytes are the key state's exact canonical bytes.
type EncryptedArchive struct {
	Manifest      Manifest
	KeyState      vaultkey.State
	KeyStateBytes []byte
}

// ReadEncryptedArchive verifies the archive at archivePath, under backups/ of a
// process-owned Root, and returns its key state. A plain archive is refused:
// only an encrypted one carries a key state to adopt.
func ReadEncryptedArchive(ctx context.Context, root *runtimepaths.Root, archivePath string) (out EncryptedArchive, problem *Error) {
	problem = withArchive(ctx, root, archivePath, func(archive *Archive) *Error {
		if !archive.Encrypted() {
			return failure("BACKUP_ENCRYPTION_REQUIRED")
		}
		if p := archive.Verify(ctx); p != nil {
			return p
		}
		keyState, err := archive.state.CanonicalBytes()
		if err != nil {
			return failure("BACKUP_VAULT_INVALID")
		}
		// A fresh parse, so the caller shares nothing with the archive.
		state, err := vaultkey.ParseState(keyState)
		if err != nil {
			return failure("BACKUP_VAULT_INVALID")
		}
		out = EncryptedArchive{Manifest: archive.Manifest(), KeyState: state, KeyStateBytes: keyState}
		return nil
	})
	if problem != nil {
		return EncryptedArchive{}, problem
	}
	return out, nil
}

// AuthenticateArchive proves the archive at archivePath was written under v.
func AuthenticateArchive(ctx context.Context, root *runtimepaths.Root, archivePath string, v *Vault) *Error {
	return withArchive(ctx, root, archivePath, func(archive *Archive) *Error {
		if v == nil {
			return failure("BACKUP_VAULT_REQUIRED")
		}
		return archive.Authenticate(v)
	})
}

// ArchiveDocumentKeys authenticates the archive at archivePath under v and
// returns its document keys by key id. The caller clears them.
func ArchiveDocumentKeys(ctx context.Context, root *runtimepaths.Root, archivePath string, v *Vault) (keys map[string][]byte, problem *Error) {
	problem = withArchive(ctx, root, archivePath, func(archive *Archive) *Error {
		if v == nil {
			return failure("BACKUP_VAULT_REQUIRED")
		}
		var p *Error
		keys, p = archive.DocumentKeys(v)
		return p
	})
	if problem != nil {
		for _, key := range keys {
			clear(key)
		}
		return nil, problem
	}
	return keys, nil
}

// withArchive inspects the archive at archivePath under a held read lease and
// calls use while the lease is open.
func withArchive(ctx context.Context, root *runtimepaths.Root, archivePath string, use func(*Archive) *Error) (problem *Error) {
	if ctx == nil || ctx.Err() != nil {
		return failure("BACKUP_CANCELED")
	}
	if !validArchiveDestination(archivePath) {
		return failure("BACKUP_SOURCE_UNAVAILABLE")
	}
	if root == nil || root.RequireProcessOwnership() != nil {
		return failure("BACKUP_OWNERSHIP_REQUIRED")
	}
	lease, q := root.OpenBackupRead(ctx, archivePath, MaxArchiveBytes)
	if q != nil {
		if ctx.Err() != nil {
			return failure("BACKUP_CANCELED")
		}
		return failure("BACKUP_SOURCE_UNAVAILABLE")
	}
	defer func() {
		if lease.Close() != nil && problem == nil {
			problem = failure("BACKUP_SOURCE_CLOSE_FAILED")
		}
	}()
	archive, problem := Inspect(ctx, lease, lease.Size())
	if problem != nil {
		return problem
	}
	return use(archive)
}
