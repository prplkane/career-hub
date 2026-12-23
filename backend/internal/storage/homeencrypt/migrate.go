package homeencrypt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/documents/keys"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/homevault"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
	"careerhub.local/backend/internal/storage/sqlitestore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// checkpoint is a private seam: tests stop the process at each named step.
var checkpoint = func(string) {}

// plainHeader starts every plain SQLite database.
const plainHeader = "SQLite format 3\x00"

// openPlainHome opens the owned Home and requires a plain (format 2) marker
// with no recovery pending. It returns the marker as parsed.
func openPlainHome(ctx context.Context, request Request) (*runtimepaths.Root, *datahome.Info, *Error) {
	if ctx == nil || ctx.Err() != nil {
		return nil, nil, failure("ENCRYPTION_CANCELED")
	}
	if p := request.valid(); p != nil {
		return nil, nil, p
	}
	root, e := runtimepaths.Open(request.DataRoot)
	if e != nil {
		return nil, nil, failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	info, p := plainHome(root, request.Channel)
	if p != nil {
		_ = root.Close()
		return nil, nil, p
	}
	return root, info, nil
}

func plainHome(root *runtimepaths.Root, channel string) (*datahome.Info, *Error) {
	if root.RequireProcessOwnership() != nil {
		return nil, failure("ENCRYPTION_OWNERSHIP_REQUIRED")
	}
	classification, admission := datahome.ClassifyOwnedRecovery(root, &channel)
	if admission != nil {
		return nil, failure(admission.Code)
	}
	if classification.Marker != datahome.RecoveryMarkerInitialized {
		return nil, failure("DATA_HOME_UNAVAILABLE")
	}
	if classification.Cardinality != datahome.RecoveryNone {
		return nil, failure("DATA_HOME_RECOVERY_REQUIRED")
	}
	info, p := readMarker(root)
	if p != nil {
		return nil, p
	}
	if info.FormatVersion != 2 {
		return nil, failure("ENCRYPTION_NOT_REQUIRED")
	}
	return info, nil
}

func readMarker(root *runtimepaths.Root) (*datahome.Info, *Error) {
	raw, present, e := root.ReadFile(datahome.MarkerPath, datahome.MaxMarkerBytes)
	if e != nil || !present {
		return nil, failure("DATA_HOME_UNAVAILABLE")
	}
	info, problem := datahome.ParseMarker(raw)
	if problem != nil {
		return nil, failure(problem.Code)
	}
	return info, nil
}

func readState(root *runtimepaths.Root, home *datahome.Info) (vaultkey.State, []byte, *Error) {
	raw, present, e := root.ReadFile(runtimepaths.VaultKeyStateFile, vaultkey.MaxStateBytes)
	if e != nil {
		return vaultkey.State{}, nil, failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	if !present {
		return vaultkey.State{}, nil, failure("ENCRYPTION_NOT_PREPARED")
	}
	state, err := vaultkey.ParseState(raw)
	if err != nil || state.DataHomeID != home.DataHomeID {
		return vaultkey.State{}, raw, failure("ENCRYPTION_VAULT_STATE_INVALID")
	}
	return state, raw, nil
}

// untouched reports whether nothing in s has been encrypted: no sealed file
// and a plain (or no) database. Only then may a key without a journal be
// discarded.
func untouched(ctx context.Context, root *runtimepaths.Root, s *survey) *Error {
	if len(s.foreign) > 0 {
		return failure("ENCRYPTION_UNEXPECTED_DATABASE")
	}
	for _, file := range s.sealed {
		sealed, p := isSealed(ctx, root, file.path)
		if p != nil {
			return p
		}
		if sealed {
			return failure("ENCRYPTION_FILE_ALREADY_SEALED")
		}
	}
	if s.database != nil {
		head, _, p := readStored(ctx, root, databasePath, 0, 100)
		if p != nil {
			return p
		}
		if !bytes.HasPrefix(head, []byte(plainHeader)) {
			return failure("ENCRYPTION_DATABASE_NOT_PLAIN")
		}
	}
	return nil
}

// Prepare creates the vault key for the plain Home, stores its state beside
// the marker and its Windows slot through manager, proves the slot unlocks it
// and returns the recovery key, shown once. Nothing is encrypted: a key state
// left by an earlier Prepare that was never migrated is discarded first, after
// proving that nothing in the Home was encrypted under it.
func Prepare(ctx context.Context, request Request, manager *vaultkey.Manager) (_ Prepared, problem *Error) {
	if manager == nil {
		return Prepared{}, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	root, home, p := openPlainHome(ctx, request)
	if p != nil {
		return Prepared{}, p
	}
	defer func() {
		if root.Close() != nil && problem == nil {
			problem = failure("ENCRYPTION_HOME_UNAVAILABLE")
		}
	}()
	state, raw, p := readState(root, home)
	switch {
	case p == nil || p.Code == "ENCRYPTION_VAULT_STATE_INVALID":
		s, p := surveyHome(ctx, root)
		if p != nil {
			return Prepared{}, p
		}
		if p := untouched(ctx, root, s); p != nil {
			return Prepared{}, p
		}
		if state.KeyID != "" && manager.DiscardWindowsSlot(state) != nil {
			return Prepared{}, failure("ENCRYPTION_VAULT_UNAVAILABLE")
		}
		if removed, e := root.RemoveFile(runtimepaths.VaultKeyStateFile, raw); e != nil || !removed {
			return Prepared{}, failure("ENCRYPTION_CLEANUP_FAILED")
		}
	case p.Code != "ENCRYPTION_NOT_PREPARED":
		return Prepared{}, p
	}
	vault, recovery, err := manager.Create(home.DataHomeID, func(content []byte) error {
		if created, e := root.CreateFile(runtimepaths.VaultKeyStateFile, content); e != nil || !created {
			return failure("ENCRYPTION_VAULT_STATE_UNWRITTEN")
		}
		return nil
	})
	if err != nil {
		return Prepared{}, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	defer vault.Forget()
	again, err := manager.Unlock(vault.State())
	if err != nil {
		recovery.Forget()
		return Prepared{}, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	again.Forget()
	return Prepared{RecoveryKey: recovery, KeyID: vault.State().KeyID}, nil
}

// Migrate encrypts the prepared plain Home. Before anything changes it checks
// that every file can be converted, makes a plain backup of the whole Home
// (documents through backend) and verifies it, then writes the journal and
// rolls forward. unlock opens the vault Prepare created.
func Migrate(ctx context.Context, request MigrateRequest, unlock Unlock, backend keys.Backend) (result Result, problem *Error) {
	if request.RecoveryKeySavedFor == "" {
		return result, failure("ENCRYPTION_RECOVERY_KEY_CONFIRMATION_REQUIRED")
	}
	if unlock == nil {
		return result, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	root, home, p := openPlainHome(ctx, request.Request)
	if p != nil {
		return result, p
	}
	closed := false
	defer func() {
		if !closed && root.Close() != nil && problem == nil {
			problem = failure("ENCRYPTION_HOME_UNAVAILABLE")
		}
	}()
	state, _, p := readState(root, home)
	if p != nil {
		return result, p
	}
	// The owner saved the recovery key of another, earlier preparation.
	if state.KeyID != request.RecoveryKeySavedFor {
		return result, failure("ENCRYPTION_RECOVERY_KEY_CONFIRMATION_STALE")
	}
	vault, p := unlockState(unlock, state)
	if p != nil {
		return result, p
	}
	handed := false
	defer func() {
		if !handed {
			vault.Forget()
		}
	}()

	s, p := surveyHome(ctx, root)
	if p != nil {
		return result, p
	}
	if p := untouched(ctx, root, s); p != nil {
		return result, p
	}
	// Every refusal the roll-forward could meet is met here, before the
	// journal, while refusing still leaves the Home as it was.
	if s.database != nil && s.database.readOnly {
		return result, failure("ENCRYPTION_FILE_READ_ONLY")
	}
	if s.database != nil {
		if _, p := settleDatabase(ctx, root, filepath.Join(request.DataRoot, filepath.FromSlash(databasePath))); p != nil {
			return result, p
		}
	} else if len(s.companions) > 0 {
		return result, failure("ENCRYPTION_DATABASE_BUSY")
	}
	var trim *logTrim
	for _, file := range s.sealed {
		if file.readOnly {
			return result, failure("ENCRYPTION_FILE_READ_ONLY")
		}
		if file.size <= runtimepaths.MaxObjectReadBytes || stageLeftover(file.path) {
			continue
		}
		if file.path != legacyLogPath || file.size > runtimepaths.MaxLegacyLogBytes {
			return result, failure("ENCRYPTION_FILE_TOO_LARGE")
		}
		size, digest, p := digestStored(ctx, root, legacyLogPath)
		if p != nil {
			return result, p
		}
		from, p := keepFrom(ctx, root, size)
		if p != nil {
			return result, p
		}
		trim = &logTrim{Size: size, SHA256: digest, KeepFrom: from}
	}

	backup, p := makeBackup(ctx, root, request.Request, home, trim, backend)
	if p != nil {
		return result, p
	}
	j := journal{Version: journalVersion, DataHomeID: home.DataHomeID, Channel: home.Channel, KeyID: state.KeyID, Backup: backup, Log: trim}
	raw, p := encodeJournal(j)
	if p != nil {
		return result, p
	}
	if created, e := root.CreateFile(JournalPath, raw); e != nil || !created {
		return result, failure("ENCRYPTION_JOURNAL_UNWRITTEN")
	}
	checkpoint("after_journal")
	closed = true
	if root.Close() != nil {
		return result, failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	handed = true
	return rollForward(ctx, request.Request, j, vault)
}

func unlockState(unlock Unlock, state vaultkey.State) (*vaultkey.Vault, *Error) {
	vault, err := unlock(state)
	if err != nil || vault == nil {
		return nil, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	if got := vault.State(); got.KeyID != state.KeyID || got.DataHomeID != state.DataHomeID {
		vault.Forget()
		return nil, failure("ENCRYPTION_VAULT_MISMATCH")
	}
	return vault, nil
}

// makeBackup writes and verifies the plain pre-migration backup. When the log
// is trimmed, the backup must hold the whole log as it is now.
func makeBackup(ctx context.Context, root *runtimepaths.Root, request Request, home *datahome.Info, trim *logTrim, backend keys.Backend) (storedFile, *Error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return storedFile{}, failure("ENCRYPTION_BACKUP_FAILED")
	}
	path := backupPrefix + hex.EncodeToString(id[:]) + ".zip"
	if _, p := homebackup.CreateOwned(ctx, homebackup.CreateRequest{DataRoot: request.DataRoot, Channel: request.Channel, ArchiveRelativePath: path, ConfirmWritersStopped: true}, backend); p != nil {
		return storedFile{}, failure("ENCRYPTION_BACKUP_FAILED")
	}
	manifest, p := homebackup.VerifyLocal(ctx, root, path)
	if p != nil || manifest.DataHomeID != home.DataHomeID {
		return storedFile{}, failure("ENCRYPTION_BACKUP_UNVERIFIED")
	}
	if trim != nil {
		found := false
		for _, file := range manifest.Files {
			found = found || (file.RelativePath == legacyLogPath && file.SizeBytes == trim.Size && file.SHA256 == trim.SHA256)
		}
		if !found {
			return storedFile{}, failure("ENCRYPTION_BACKUP_INCOMPLETE")
		}
	}
	size, digest, q := digestStored(ctx, root, path)
	if q != nil {
		return storedFile{}, q
	}
	return storedFile{Path: path, Size: size, SHA256: digest}, nil
}

// Recover finishes an interrupted migration. On a Home still marked plain it
// opens the journal's vault through unlock and rolls forward. On a Home
// already marked encrypted, which this process must have unlocked, every
// file was already converted and checked: it checks again and commits.
func Recover(ctx context.Context, recovery RecoverRequest, unlock Unlock) (result Result, problem *Error) {
	request := recovery.Request
	if ctx == nil || ctx.Err() != nil {
		return result, failure("ENCRYPTION_CANCELED")
	}
	if p := request.valid(); p != nil {
		return result, p
	}
	root, e := runtimepaths.Open(request.DataRoot)
	if e != nil {
		return result, failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	j, home, p := pendingJournal(root, request.Channel)
	var state vaultkey.State
	if p == nil && home.FormatVersion == 2 {
		state, _, p = readState(root, home)
	}
	if root.Close() != nil && p == nil {
		p = failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	if p != nil {
		return result, p
	}
	if home.FormatVersion != 2 {
		return finish(ctx, request, j)
	}
	if unlock == nil {
		return result, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	if state.KeyID != j.KeyID {
		return result, failure("ENCRYPTION_VAULT_MISMATCH")
	}
	j.dropOlderLines = recovery.DropOlderLogLines
	vault, p := unlockState(unlock, state)
	if p != nil {
		return result, p
	}
	return rollForward(ctx, request, j, vault)
}

func pendingJournal(root *runtimepaths.Root, channel string) (journal, *datahome.Info, *Error) {
	if root.RequireProcessOwnership() != nil {
		return journal{}, nil, failure("ENCRYPTION_OWNERSHIP_REQUIRED")
	}
	classification, admission := datahome.ClassifyOwnedRecovery(root, &channel)
	if admission != nil {
		return journal{}, nil, failure(admission.Code)
	}
	if classification.Marker != datahome.RecoveryMarkerInitialized || classification.Cardinality != datahome.RecoverySingle ||
		classification.Kind != datahome.RecoveryEncryption {
		return journal{}, nil, failure("ENCRYPTION_NOT_PENDING")
	}
	home, p := readMarker(root)
	if p != nil {
		return journal{}, nil, p
	}
	raw, present, e := root.ReadFile(JournalPath, maxJournalBytes)
	if e != nil || !present {
		return journal{}, nil, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	j, p := parseJournal(raw)
	if p != nil {
		return journal{}, nil, p
	}
	if j.DataHomeID != home.DataHomeID || j.Channel != home.Channel {
		return journal{}, nil, failure("ENCRYPTION_JOURNAL_INVALID")
	}
	return j, home, nil
}

// rollForward converts the journaled Home and commits. It owns vault.
func rollForward(ctx context.Context, request Request, j journal, vault *vaultkey.Vault) (Result, *Error) {
	unlocked, p := convert(ctx, request, j, vault)
	if p != nil {
		return Result{}, p
	}
	defer unlocked.Lock()
	return finish(ctx, request, j)
}

// convert encrypts the database, seals every file, and turns on encryption
// at rest for the Home in this process. It owns vault.
func convert(ctx context.Context, request Request, j journal, vault *vaultkey.Vault) (*homevault.Unlocked, *Error) {
	handed := false
	defer func() {
		if !handed {
			vault.Forget()
		}
	}()
	files, err := vault.Subkey(vaultkey.PurposeFiles)
	if err != nil {
		return nil, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	defer clear(files)
	databaseKeyBytes, err := vault.Subkey(vaultkey.PurposeDatabase)
	if err != nil {
		return nil, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	databaseKey, err := sqlitestore.RegisterDatabaseKey(databaseKeyBytes)
	clear(databaseKeyBytes)
	if err != nil {
		return nil, failure("ENCRYPTION_VAULT_UNAVAILABLE")
	}
	defer databaseKey.Forget()

	if p := withRoot(request, func(root *runtimepaths.Root) *Error {
		return encryptDatabase(ctx, root, request.DataRoot, databaseKey)
	}); p != nil {
		return nil, p
	}
	disable, e := runtimepaths.EnableSealing(request.DataRoot, files, sealedfile.Context{DataHomeID: j.DataHomeID, KeyID: j.KeyID}, runtimepaths.SealingAcceptPlaintext)
	if e != nil {
		return nil, failure("ENCRYPTION_SEALING_UNAVAILABLE")
	}
	p := withRoot(request, func(root *runtimepaths.Root) *Error { return sealFiles(ctx, root, j) })
	disable()
	if p != nil {
		return nil, p
	}
	checkpoint("after_seal")
	handed = true
	unlocked, q := homevault.Enable(request.DataRoot, vault)
	if q != nil {
		return nil, failure("ENCRYPTION_SEALING_UNAVAILABLE")
	}
	return unlocked, nil
}

// withRoot runs use on a Root opened now, so it sees the sealing active now.
func withRoot(request Request, use func(*runtimepaths.Root) *Error) *Error {
	root, e := runtimepaths.Open(request.DataRoot)
	if e != nil {
		return failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	if root.RequireProcessOwnership() != nil {
		_ = root.Close()
		return failure("ENCRYPTION_OWNERSHIP_REQUIRED")
	}
	p := use(root)
	if root.Close() != nil && p == nil {
		p = failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	return p
}

// encryptDatabase replaces a plain database with an encrypted copy. A copy
// staged by an interrupted run is discarded and made again; an encrypted
// database is left alone.
func encryptDatabase(ctx context.Context, root *runtimepaths.Root, dataRoot string, key *sqlitestore.DatabaseKey) *Error {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		present, e := root.Exists(stagedDatabasePath + suffix)
		if e != nil {
			return failure("ENCRYPTION_HOME_UNAVAILABLE")
		}
		if present {
			if p := removeStored(ctx, root, stagedDatabasePath+suffix); p != nil {
				return p
			}
		}
	}
	present, e := root.Exists(databasePath)
	if e != nil {
		return failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	if !present {
		return noCompanions(root)
	}
	head, _, p := readStored(ctx, root, databasePath, 0, 4096)
	if p != nil {
		return p
	}
	if !bytes.HasPrefix(head, []byte(plainHeader)) {
		if _, err := sqlitestore.DatabaseHeader(head, key); err != nil {
			return failure("ENCRYPTION_DATABASE_INVALID")
		}
		return noCompanions(root)
	}
	database := filepath.Join(dataRoot, filepath.FromSlash(databasePath))
	staged := filepath.Join(dataRoot, filepath.FromSlash(stagedDatabasePath))
	version, p := settleDatabase(ctx, root, database)
	if p != nil {
		return p
	}
	if created, e := root.CreateFile(stagedDatabasePath, nil); e != nil || !created {
		return failure("ENCRYPTION_DATABASE_STAGE_FAILED")
	}
	if p := copyEncrypted(ctx, database, staged, key, version); p != nil {
		return p
	}
	checkpoint("after_database_copy")
	if committed, e := root.ReplaceSQLiteDatabase(databasePath, stagedDatabasePath); e != nil || !committed {
		return failure("ENCRYPTION_DATABASE_UNPUBLISHED")
	}
	checkpoint("after_database")
	return noCompanions(root)
}

// settleDatabase brings the plain database at database to rest: a read-write
// open rolls back a hot journal a crash left, and leaving WAL mode folds the
// write-ahead log into the database and removes it. Afterwards no journal
// file may remain. It returns the schema version.
func settleDatabase(ctx context.Context, root *runtimepaths.Root, database string) (int, *Error) {
	writer, err := sqlitestore.OpenReadWriteExisting(ctx, database)
	if err != nil {
		return 0, failure("ENCRYPTION_DATABASE_INVALID")
	}
	writer.SetMaxOpenConns(1)
	var mode string
	var version int
	err = writer.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode)
	if err == nil && mode != "delete" {
		err = errors.New("journal mode unchanged")
	}
	if err == nil {
		err = writer.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	}
	if closeErr := writer.Close(); err != nil || closeErr != nil {
		return 0, failure("ENCRYPTION_DATABASE_BUSY")
	}
	if p := noCompanions(root); p != nil {
		return 0, p
	}
	return version, nil
}

func copyEncrypted(ctx context.Context, database, staged string, key *sqlitestore.DatabaseKey, version int) *Error {
	source, err := sqlitestore.OpenReadOnly(ctx, database)
	if err != nil {
		return failure("ENCRYPTION_DATABASE_INVALID")
	}
	conn, err := source.Conn(ctx)
	if err == nil {
		err = sqlitestore.BackupIntoEmptyEncrypted(ctx, conn, staged, key)
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
	}
	if closeErr := source.Close(); err != nil || closeErr != nil {
		return failure("ENCRYPTION_DATABASE_COPY_FAILED")
	}
	copied, err := sqlitestore.OpenReadOnlyEncrypted(ctx, staged, key)
	if err != nil {
		return failure("ENCRYPTION_DATABASE_COPY_FAILED")
	}
	conn, err = copied.Conn(ctx)
	if err == nil {
		err = sqlitestore.VerifyBackup(ctx, conn, version)
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
	}
	if closeErr := copied.Close(); err != nil || closeErr != nil {
		return failure("ENCRYPTION_DATABASE_COPY_FAILED")
	}
	return nil
}

// noCompanions requires that no journal file of the database remains: one
// left beside a database it does not belong to would corrupt it.
func noCompanions(root *runtimepaths.Root) *Error {
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		present, e := root.Exists(databasePath + suffix)
		if e != nil {
			return failure("ENCRYPTION_HOME_UNAVAILABLE")
		}
		if present {
			return failure("ENCRYPTION_DATABASE_BUSY")
		}
	}
	return nil
}

// sealFiles seals every sealed-class file still holding plaintext. root sees
// SealingAcceptPlaintext: reads return plaintext either way and every write
// is sealed. The oversized legacy log is cut to its kept tail.
func sealFiles(ctx context.Context, root *runtimepaths.Root, j journal) *Error {
	s, p := surveyHome(ctx, root)
	if p != nil {
		return p
	}
	if len(s.foreign) > 0 {
		return failure("ENCRYPTION_UNEXPECTED_DATABASE")
	}
	for _, file := range s.sealed {
		if ctx.Err() != nil {
			return failure("ENCRYPTION_CANCELED")
		}
		// A stage cut short by a crash may start like a sealed file and never
		// open; nothing reads stages, so remove them rather than seal them.
		if stageLeftover(file.path) {
			if p := removeStored(ctx, root, file.path); p != nil {
				return p
			}
			continue
		}
		sealed, p := isSealed(ctx, root, file.path)
		if p != nil {
			return p
		}
		if sealed {
			continue // sealed by an earlier run; the final check opens it
		}
		if j.Log != nil && file.path == legacyLogPath && file.size == j.Log.Size {
			if p := trimLog(ctx, root, j); p != nil {
				return p
			}
			continue
		}
		if file.size > runtimepaths.MaxObjectReadBytes {
			return failure("ENCRYPTION_FILE_TOO_LARGE")
		}
		plain, present, e := root.ReadSingleLinkObjectFile(file.path, runtimepaths.MaxObjectReadBytes)
		if e != nil || !present {
			return failure("ENCRYPTION_FILE_UNAVAILABLE")
		}
		if committed, e := root.ReplaceObjectFile(file.path, plain, plain); e != nil || !committed {
			return failure("ENCRYPTION_FILE_UNSEALED")
		}
		checkpoint("mid_seal")
	}
	return nil
}

// trimLog replaces the legacy log with its kept tail. The older lines then
// exist only in the pre-migration backup, so the backup must still be the one
// the journal recorded.
func trimLog(ctx context.Context, root *runtimepaths.Root, j journal) *Error {
	trim := *j.Log
	size, digest, p := digestStored(ctx, root, j.Backup.Path)
	if (p != nil || size != j.Backup.Size || digest != j.Backup.SHA256) && !j.dropOlderLines {
		return failure("ENCRYPTION_BACKUP_MISSING")
	}
	tail, size, p := readStored(ctx, root, legacyLogPath, trim.KeepFrom, trim.Size-trim.KeepFrom)
	if p != nil {
		return p
	}
	if size != trim.Size {
		return failure("ENCRYPTION_FILE_CHANGED")
	}
	if committed, e := root.ReplaceLargeFile(legacyLogPath, trim.Size, trim.SHA256, tail); e != nil || !committed {
		return failure("ENCRYPTION_FILE_UNSEALED")
	}
	checkpoint("after_log")
	return nil
}

// finish checks the whole Home under the active vault, marks it encrypted and
// removes the journal, which commits the migration. This process has turned
// on encryption at rest for the Home.
func finish(ctx context.Context, request Request, j journal) (result Result, problem *Error) {
	problem = withRoot(request, func(root *runtimepaths.Root) *Error {
		if !root.SealingRequired() {
			return failure("ENCRYPTION_SEALING_UNAVAILABLE")
		}
		s, p := surveyHome(ctx, root)
		if p != nil {
			return p
		}
		if p := verifyConverted(ctx, root, request.DataRoot, s); p != nil {
			return p
		}
		marker, present, e := root.ReadFile(datahome.MarkerPath, datahome.MaxMarkerBytes)
		if e != nil || !present {
			return failure("DATA_HOME_UNAVAILABLE")
		}
		info, q := datahome.ParseMarker(marker)
		if q != nil || info.DataHomeID != j.DataHomeID || info.Channel != j.Channel {
			return failure("ENCRYPTION_JOURNAL_INVALID")
		}
		if info.FormatVersion != datahome.EncryptedFormatVersion {
			encrypted, q := datahome.MarkerBytesFor(info.Channel, info.DataHomeID, datahome.EncryptedFormatVersion)
			if q != nil {
				return failure("ENCRYPTION_MARKER_UNWRITTEN")
			}
			if committed, e := root.ReplaceFile(datahome.MarkerPath, marker, encrypted); e != nil || !committed {
				return failure("ENCRYPTION_MARKER_UNWRITTEN")
			}
			checkpoint("after_marker")
		}
		raw, present, e := root.ReadFile(JournalPath, maxJournalBytes)
		if e != nil || !present {
			return failure("ENCRYPTION_JOURNAL_INVALID")
		}
		if removed, e := root.RemoveFile(JournalPath, raw); e != nil || !removed {
			return failure("ENCRYPTION_JOURNAL_UNREMOVED")
		}
		result = Result{BackupRelativePath: j.Backup.Path, Remainders: []string{}}
		for _, file := range s.remainders {
			result.Remainders = append(result.Remainders, file.path)
		}
		return nil
	})
	if problem != nil {
		return Result{}, problem
	}
	return result, nil
}

// verifyConverted is the commit condition: every sealed-class file opens
// under the vault, the database passes integrity_check with its key and no database journal
// or other database is left.
func verifyConverted(ctx context.Context, root *runtimepaths.Root, dataRoot string, s *survey) *Error {
	if len(s.foreign) > 0 {
		return failure("ENCRYPTION_UNEXPECTED_DATABASE")
	}
	if len(s.companions) > 0 {
		return failure("ENCRYPTION_DATABASE_BUSY")
	}
	for _, file := range s.sealed {
		if ctx.Err() != nil {
			return failure("ENCRYPTION_CANCELED")
		}
		if _, present, e := root.ReadSingleLinkObjectFile(file.path, runtimepaths.MaxObjectReadBytes); e != nil || !present {
			return failure("ENCRYPTION_FILE_NOT_SEALED")
		}
	}
	if s.database == nil {
		return nil
	}
	// Database encryption is on for the Home: a plain open uses its key.
	db, err := sqlitestore.OpenReadOnly(ctx, filepath.Join(dataRoot, filepath.FromSlash(databasePath)))
	if err != nil {
		return failure("ENCRYPTION_DATABASE_NOT_ENCRYPTED")
	}
	conn, err := db.Conn(ctx)
	if err == nil {
		var version int
		err = conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
		if err == nil {
			err = sqlitestore.VerifyBackup(ctx, conn, version)
		}
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
	}
	if closeErr := db.Close(); err != nil || closeErr != nil {
		return failure("ENCRYPTION_DATABASE_NOT_ENCRYPTED")
	}
	return noCompanions(root)
}
