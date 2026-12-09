// Package homeencrypt migrates a plain Data Home (marker format 2) to an
// encrypted one (datahome.EncryptedFormatVersion) once, through a journal.
//
// Prepare creates the vault key and returns its recovery key; nothing is
// encrypted yet, so an abandoned preparation is discarded by the next one.
// Migrate checks that every file can be converted, makes and verifies a plain
// backup, then writes the journal. From then on the migration only moves
// forward: it encrypts the database, seals every sealed-class file in place
// (the legacy diagnostics log is cut to its newest whole lines that fit),
// checks the whole Home under the vault, writes the format 3 marker and
// removes the journal. Removing the journal is the commit point. Data Home
// admission refuses the Home while the journal exists; Recover finishes an
// interrupted migration.
//
// The caller owns the Data Home for the process and has stopped every writer.
package homeencrypt

import (
	"fmt"
	"io"
	"strings"

	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/vaultkey"
)

const (
	// JournalPath is the plain journal of a migration in progress.
	JournalPath = runtimepaths.EncryptionJournalFile

	databasePath       = "applications/career_hub.sqlite3"
	stagedDatabasePath = "applications/.career_hub_encrypting.sqlite3"
	legacyLogPath      = "career_vault/logs/intake.jsonl"
	backupPrefix       = "backups/pre-encryption-"
	maxJournalBytes    = 64 << 10
)

// Error carries a fixed code and never file content or key material.
type Error struct{ Code string }

func (e *Error) Error() string              { return "Data Home encryption failed: " + e.Code }
func (e *Error) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, e.Error()) }

func failure(code string) *Error { return &Error{Code: code} }

// Request names the Data Home. ConfirmWritersStopped states that nothing else
// writes to it while the migration runs.
type Request struct {
	DataRoot              string
	Channel               string
	ConfirmWritersStopped bool
}

// MigrateRequest adds the owner's confirmation that the recovery key Prepare
// returned is saved: after Migrate, it is the only way back in without this
// Windows account. RecoveryKeySavedFor is the KeyID Prepare returned with
// it, so a confirmation never carries over to a key prepared since.
type MigrateRequest struct {
	Request
	RecoveryKeySavedFor string
}

// RecoverRequest finishes an interrupted migration. A migration that cuts the
// legacy log to its newest lines needs the plain pre-migration backup the
// journal names, which holds the older lines; recovery refuses without it
// (ENCRYPTION_BACKUP_MISSING). DropOlderLogLines is the owner's choice to
// finish anyway and lose those older lines.
type RecoverRequest struct {
	Request
	DropOlderLogLines bool
}

// Prepared is what Prepare returns: the recovery key, shown to the owner
// once, and the id of the vault key it opens.
type Prepared struct {
	RecoveryKey *vaultkey.RecoveryKey
	KeyID       string
}

// Unlock returns the vault for the key state Prepare wrote, for example from
// its Windows slot or with its recovery key. The migration forgets it.
type Unlock func(vaultkey.State) (*vaultkey.Vault, error)

// Result reports a finished migration. Remainders are the Home-relative files
// still holding plaintext that encryption does not cover: backup archives
// (including BackupRelativePath, the plain pre-migration backup) and the
// stored-bytes areas. The owner decides whether to delete them.
type Result struct {
	BackupRelativePath string
	Remainders         []string
}

func (r Request) valid() *Error {
	if r.DataRoot == "" || (r.Channel != "dev" && r.Channel != "stable") {
		return failure("ENCRYPTION_REQUEST_INVALID")
	}
	if !r.ConfirmWritersStopped {
		return failure("ENCRYPTION_WRITER_CONFIRMATION_REQUIRED")
	}
	return nil
}

// class is what the migration does with a file, decided once by its
// Home-relative path for preflight, conversion, the final check and the
// remainder list alike.
type class int

const (
	// classPlain files are never converted: the marker, key state, journals,
	// the agent connection file and documents/, which has its own encryption.
	classPlain class = iota
	// classSealed files are sealed under the vault.
	classSealed
	// classDatabase is the Home's database, encrypted by the database layer.
	classDatabase
	// classCompanion is a database journal file, which must not remain.
	classCompanion
	// classRemainder files are kept as stored and listed: backup archives and
	// the stored-bytes areas.
	classRemainder
	// classForeign is a database file that is not the Home's database.
	classForeign
)

func classify(relative string) (class, *Error) {
	sealed, e := runtimepaths.SealedHomePath(relative)
	if e != nil {
		return 0, failure("ENCRYPTION_PATH_INVALID")
	}
	if sealed {
		return classSealed, nil
	}
	parts := strings.Split(relative, "/")
	switch {
	case relative == runtimepaths.AgentConnectionFile || parts[0] == "documents":
		return classPlain, nil
	case len(parts) == 1 && plainRootFiles[relative]:
		return classPlain, nil
	// Not sealed under backups/ or .career_hub_staging/ means a backup
	// archive or a stored-bytes area, database copies included.
	case len(parts) > 1 && (parts[0] == "backups" || parts[0] == ".career_hub_staging"):
		return classRemainder, nil
	case strings.EqualFold(relative, databasePath):
		return classDatabase, nil
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if strings.HasSuffix(relative, ".sqlite3"+suffix) && strings.EqualFold(strings.TrimSuffix(relative, suffix), databasePath) {
			return classCompanion, nil
		}
	}
	// Any other plain-class file is a database the app does not own, or the
	// staged copy of an interrupted migration.
	return classForeign, nil
}

var plainRootFiles = map[string]bool{
	runtimepaths.MarkerFile:            true,
	runtimepaths.VaultKeyStateFile:     true,
	runtimepaths.RestoreJournalFile:    true,
	runtimepaths.EncryptionJournalFile: true,
}
