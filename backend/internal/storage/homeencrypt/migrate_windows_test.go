//go:build windows

package homeencrypt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/documents/envelope"
	"careerhub.local/backend/internal/storage/documents/keys"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/homevault"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
	"careerhub.local/backend/internal/storage/sqlitestore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

// Encryption at rest and the Data Home claim are process-wide, so every
// migration runs in a helper process, as the maintenance process would.

const testHomeID = "dh_0123456789abcdef0123456789abcdef"

// Sealed-class files of the fixture Home and their plaintext.
var fixtureSealed = map[string]string{
	"jobs/a.txt":                          "synthetic job",
	"resume_versions/a.txt":               "synthetic resume",
	"career_vault/notes/a.md":             "synthetic note",
	"documents/private.pdf":               "synthetic unmanaged document",
	"jobs/.careerhub-create-personal.tmp": "synthetic non-stage file",
	"session/notes.json":                  "synthetic session note",
	"career_vault/logs/intake.jsonl":      "{\"event\":\"one\"}\n{\"event\":\"two\"}\n",
}

// Plaintext files encryption leaves as they are, listed as remainders.
var fixtureRemainders = map[string]string{
	"backups/old.zip": "older plain archive",
	"backups/restore-recovery/restore_0123/receipt.json":                      "old receipt",
	".career_hub_staging/backups/0123/jobs/a.txt":                             "old staged copy",
	".career_hub_staging/restores/orphan/applications/career_hub.sqlite3-wal": "old staged SQLite WAL",
	"backups/document-encryption-migration/sec240_0123/documents/a.bin":       "old document copy",
}

const agentConnection = "{\"synthetic\":true}"

// lookalike starts like a sealed file without being one.
var lookalike = []byte("CHSEAL\x00\x01not really sealed")

const tornStage = "jobs/.careerhub-replace-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp"

// fileSlots is a credential store kept in files outside the Home, so a slot
// written by one helper process is there for the next.
type fileSlots struct{ dir string }

func (s fileSlots) path(target string) string {
	sum := sha256.Sum256([]byte(target))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:]))
}

func (s fileSlots) Write(target string, secret []byte) error {
	return os.WriteFile(s.path(target), secret, 0600)
}

func (s fileSlots) Read(target string) ([]byte, bool, error) {
	raw, err := os.ReadFile(s.path(target))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return raw, err == nil, err
}

func (s fileSlots) Delete(target string) (bool, error) {
	err := os.Remove(s.path(target))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// runHelper runs one step in a fresh process. A crash step exits 87.
func runHelper(t *testing.T, home, slots, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEncryptionHelper$")
	cmd.Env = append(os.Environ(), "CH_ENCRYPT_HOME="+home, "CH_ENCRYPT_SLOTS="+slots, "CH_ENCRYPT_MODE="+mode)
	out, err := cmd.CombinedOutput()
	if mode == "seed-wal" {
		// Exits with the database open, leaving a live WAL behind, as an
		// application stopped mid-session would.
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 86 {
			return
		}
		t.Fatalf("%s: %v\n%s", mode, err, out)
	}
	if strings.HasPrefix(mode, "crash-") {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 87 {
			return
		}
		t.Fatalf("%s did not stop at its crash point: %v\n%s", mode, err, out)
	}
	if err != nil {
		t.Fatalf("%s: %v\n%s", mode, err, out)
	}
}

func newFixture(t *testing.T, seed string) (string, string) {
	t.Helper()
	home, slots := t.TempDir(), t.TempDir()
	runHelper(t, home, slots, seed)
	return home, slots
}

func TestMigrationEncryptsAPlainHome(t *testing.T) {
	home, slots := newFixture(t, "seed")
	// A file outside the backup roots with a stage-like but invalid name
	// must survive migration as sealed content.
	const rootNonStage = ".careerhub-replace-personal.tmp"
	const rootContent = "synthetic root non-stage content"
	writeRaw(t, home, rootNonStage, []byte(rootContent))
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "migrate")
	if raw := onDisk(t, home, rootNonStage); !sealedfile.IsSealed(raw) || bytes.Contains(raw, []byte(rootContent)) {
		t.Fatal("root-level file was not preserved as ciphertext")
	}
	runHelper(t, home, slots, "check")
	runHelper(t, home, slots, "backup-roundtrip")
}

func TestMigrationFoldsALiveWAL(t *testing.T) {
	home, slots := newFixture(t, "seed-wal")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "migrate")
	runHelper(t, home, slots, "check-wal")
}

// Once the log is cut, its older lines exist only in the backup: without the
// backup the journal names, recovery does not cut it.
func TestRecoveryKeepsTheLogWithoutItsBackup(t *testing.T) {
	home, slots := newFixture(t, "seed-big-log")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "crash-after_journal")
	runHelper(t, home, slots, "delete-backup")
	runHelper(t, home, slots, "recover-without-backup")
	// The owner may choose to finish anyway and lose the older lines.
	runHelper(t, home, slots, "recover-dropping-older-lines")
	runHelper(t, home, slots, "check-big-log-dropped")
}

func TestMigrationTrimsAnOversizedLog(t *testing.T) {
	home, slots := newFixture(t, "seed-big-log")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "migrate")
	runHelper(t, home, slots, "check-big-log")
	runHelper(t, home, slots, "remainders-older-log")
}

func TestMigrationRecoversFromEveryStep(t *testing.T) {
	for _, stage := range []string{"after_journal", "after_database_copy", "after_database", "mid_seal", "after_log", "after_seal", "after_marker"} {
		t.Run(stage, func(t *testing.T) {
			seed := "seed"
			if stage == "after_log" {
				seed = "seed-big-log"
			}
			home, slots := newFixture(t, seed)
			runHelper(t, home, slots, "prepare")
			runHelper(t, home, slots, "crash-"+stage)
			if stage == "mid_seal" {
				// A replace cut short leaves a stage that looks sealed.
				runHelper(t, home, slots, "torn-stage")
			}
			runHelper(t, home, slots, "refused-pending")
			runHelper(t, home, slots, "recover")
			if seed == "seed-big-log" {
				runHelper(t, home, slots, "check-big-log")
			} else {
				runHelper(t, home, slots, "check")
			}
		})
	}
}

func TestRecoveryRefusesDamagedPublishedDatabase(t *testing.T) {
	home, slots := newFixture(t, "seed")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "crash-after_database")
	raw := onDisk(t, home, databasePath)
	if len(raw) < 8192 {
		t.Fatal("fixture needs at least two database pages")
	}
	clear(raw[4096:8192])
	writeRaw(t, home, databasePath, raw)
	runHelper(t, home, slots, "recover-corrupt-database")
}

func TestMigrationRefusesBeforeChangingAnything(t *testing.T) {
	for _, mode := range []string{"refuse-unconfirmed", "refuse-stale-confirmation", "refuse-unprepared", "refuse-sealed-file", "refuse-large-file", "refuse-foreign-database", "refuse-wrong-vault", "refuse-read-only"} {
		t.Run(mode, func(t *testing.T) {
			home, slots := newFixture(t, "seed")
			if mode != "refuse-unprepared" {
				runHelper(t, home, slots, "prepare")
			}
			runHelper(t, home, slots, mode)
			runHelper(t, home, slots, "unchanged")
		})
	}
}

func TestPrepareReplacesAnUnusedKeyOnly(t *testing.T) {
	home, slots := newFixture(t, "seed")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "prepare-again")
	runHelper(t, home, slots, "prepare-refuses-sealed")
}

func TestEncryptionHelper(t *testing.T) {
	home, slotDir, mode := os.Getenv("CH_ENCRYPT_HOME"), os.Getenv("CH_ENCRYPT_SLOTS"), os.Getenv("CH_ENCRYPT_MODE")
	if home == "" || mode == "" {
		return
	}
	ctx := context.Background()
	slots := fileSlots{slotDir}
	request := Request{DataRoot: home, Channel: "stable", ConfirmWritersStopped: true}
	manager, err := vaultkey.NewManager("stable", slots, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(mode, "seed") {
		seedPlainHome(t, ctx, home, mode)
		return
	}
	switch mode {
	case "torn-stage":
		writeRaw(t, home, tornStage, lookalike)
		return
	case "delete-backup":
		backups, err := filepath.Glob(filepath.Join(home, "backups", "pre-encryption-*.zip"))
		if err != nil || len(backups) != 1 {
			t.Fatal(backups, err)
		}
		if err := os.Remove(backups[0]); err != nil {
			t.Fatal(err)
		}
		return
	}
	if stage, ok := strings.CutPrefix(mode, "crash-"); ok {
		checkpoint = func(at string) {
			if at == stage {
				os.Exit(87)
			}
		}
		mode = "migrate"
	}
	root, e := runtimepaths.Open(home)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e := root.ClaimForProcess(); e != nil {
		t.Fatal(e)
	}
	// migrate confirms the recovery key of the key prepared now, if any.
	migrate := func(confirm bool, unlock Unlock) (Result, *Error) {
		saved := ""
		if confirm {
			saved = "vk_" + strings.Repeat("0", 32)
			if _, err := os.Stat(filepath.Join(home, runtimepaths.VaultKeyStateFile)); err == nil {
				saved = stateOnDisk(t, home).KeyID
			}
		}
		return Migrate(ctx, MigrateRequest{Request: request, RecoveryKeySavedFor: saved}, unlock, documentKeys{t})
	}
	switch mode {
	case "prepare":
		prepared, p := Prepare(ctx, request, manager)
		if p != nil || prepared.RecoveryKey == nil || prepared.RecoveryKey.Text() == "" {
			t.Fatal("prepare", p)
		}
		prepared.RecoveryKey.Forget()
		if prepared.KeyID != stateOnDisk(t, home).KeyID {
			t.Fatal("prepare returned another key's id", prepared.KeyID)
		}
	case "migrate":
		result, p := migrate(true, manager.Unlock)
		if p != nil {
			t.Fatal("migrate", p)
		}
		wantResult(t, home, result)
	case "recover":
		result, p := recoverPending(t, ctx, home, request, manager)
		if p != nil {
			t.Fatal("recover", p)
		}
		wantResult(t, home, result)
	case "recover-corrupt-database":
		if _, p := recoverPending(t, ctx, home, request, manager); p == nil || p.Code != "ENCRYPTION_DATABASE_NOT_ENCRYPTED" {
			t.Fatal("corrupt database accepted or unexpected refusal", p)
		}
		wantFile(t, home, JournalPath)
		if backups, err := filepath.Glob(filepath.Join(home, "backups", "pre-encryption-*.zip")); err != nil || len(backups) != 1 {
			t.Fatal("original recovery backup missing", err)
		}
	case "refused-pending":
		// Ordinary admission refuses the Home until the migration finishes.
		if _, p := datahome.Inspect(home, nil); p == nil || (p.Code != "DATA_HOME_RECOVERY_REQUIRED" && p.Code != "DATA_HOME_LOCKED") {
			t.Fatal("half-migrated Home admitted", p)
		}
		if _, p := migrate(true, manager.Unlock); p == nil {
			t.Fatal("a second migration started over a pending one")
		}
	case "recover-dropping-older-lines":
		if _, p := Recover(ctx, RecoverRequest{Request: request, DropOlderLogLines: true}, manager.Unlock); p != nil {
			t.Fatal("recover dropping older lines", p)
		}
	case "check", "check-big-log", "check-big-log-dropped", "check-wal":
		checkEncrypted(t, ctx, home, slots, mode)
	case "recover-without-backup":
		if _, p := Recover(ctx, RecoverRequest{Request: request}, manager.Unlock); p == nil || p.Code != "ENCRYPTION_BACKUP_MISSING" {
			t.Fatal("log cut without its backup", p)
		}
		if !bytes.Equal(onDisk(t, home, legacyLogPath), bigLogContent()) {
			t.Fatal("log changed without its backup")
		}
		wantFile(t, home, JournalPath)
	case "backup-roundtrip":
		backupRoundTrip(t, ctx, home, slots)
	case "remainders-before-backup", "remainders-damaged-backup", "remainders-remove", "remainders-plain-restore", "remainders-older-log":
		remainderStep(t, ctx, home, slots, request, mode)
	case "plain-restore":
		plainRestore(t, ctx, home)
	case "migrate-only":
		if _, p := migrate(true, manager.Unlock); p != nil {
			t.Fatal("migrate", p)
		}
	case "refuse-unconfirmed":
		wantRefusal(t, home, func() *Error { _, p := migrate(false, manager.Unlock); return p }, "ENCRYPTION_RECOVERY_KEY_CONFIRMATION_REQUIRED")
	case "refuse-stale-confirmation":
		// The recovery key the owner saved opens a key prepared before this one.
		stale := MigrateRequest{Request: request, RecoveryKeySavedFor: "vk_" + strings.Repeat("0", 32)}
		wantRefusal(t, home, func() *Error { _, p := Migrate(ctx, stale, manager.Unlock, documentKeys{t}); return p }, "ENCRYPTION_RECOVERY_KEY_CONFIRMATION_STALE")
	case "refuse-unprepared":
		wantRefusal(t, home, func() *Error { _, p := migrate(true, manager.Unlock); return p }, "ENCRYPTION_NOT_PREPARED")
	case "refuse-sealed-file":
		writeRaw(t, home, "jobs/odd.txt", lookalike)
		wantRefusal(t, home, func() *Error { _, p := migrate(true, manager.Unlock); return p }, "ENCRYPTION_FILE_ALREADY_SEALED")
		removeRaw(t, home, "jobs/odd.txt")
	case "refuse-large-file":
		writeRaw(t, home, "outputs/large.txt", bytes.Repeat([]byte("x"), int(runtimepaths.MaxObjectReadBytes)+1))
		wantRefusal(t, home, func() *Error { _, p := migrate(true, manager.Unlock); return p }, "ENCRYPTION_FILE_TOO_LARGE")
		removeRaw(t, home, "outputs/large.txt")
	case "refuse-foreign-database":
		writeRaw(t, home, "jobs/extra.sqlite3", []byte("another database"))
		wantRefusal(t, home, func() *Error { _, p := migrate(true, manager.Unlock); return p }, "ENCRYPTION_UNEXPECTED_DATABASE")
		removeRaw(t, home, "jobs/extra.sqlite3")
	case "refuse-wrong-vault":
		other, err := vaultkey.NewManager("stable", fileSlots{t.TempDir()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, home, func() *Error { _, p := migrate(true, other.Unlock); return p }, "ENCRYPTION_VAULT_UNAVAILABLE")
	case "refuse-read-only":
		path := filepath.Join(home, "jobs", "a.txt")
		if err := os.Chmod(path, 0444); err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, home, func() *Error { _, p := migrate(true, manager.Unlock); return p }, "ENCRYPTION_FILE_READ_ONLY")
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	case "unchanged":
		checkPlain(t, ctx, home)
	case "prepare-again":
		first := stateOnDisk(t, home)
		prepared, p := Prepare(ctx, request, manager)
		if p != nil {
			t.Fatal("prepare again", p)
		}
		prepared.RecoveryKey.Forget()
		second := stateOnDisk(t, home)
		if second.KeyID == first.KeyID {
			t.Fatal("prepare kept the unused key")
		}
		if _, found, _ := slots.Read(slotTarget(first)); found {
			t.Fatal("the unused key's Windows slot was kept")
		}
	case "prepare-refuses-sealed":
		// With a sealed file in the Home a key may protect data: keep it.
		before := stateOnDisk(t, home)
		writeRaw(t, home, "jobs/odd.txt", lookalike)
		if _, p := Prepare(ctx, request, manager); p == nil || p.Code != "ENCRYPTION_FILE_ALREADY_SEALED" {
			t.Fatal("prepare discarded a key that may protect data", p)
		}
		if stateOnDisk(t, home).KeyID != before.KeyID {
			t.Fatal("key state replaced")
		}
		if _, found, _ := slots.Read(slotTarget(before)); !found {
			t.Fatal("slot deleted")
		}
	default:
		t.Fatal("unknown mode", mode)
	}
}

// The fixture's stored documents keep their own encryption (SEC-240) under
// one document key, which documentKeys serves as the Windows account would.
const (
	documentKeyID  = "key_" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	documentID     = "doc_" + "cccccccccccccccccccccccccccccccc"
	documentPlain  = "synthetic stored document"
	documentKeyRef = "CareerHub/stable/document-key/" + testHomeID + "/" + documentKeyID
)

var documentKey = bytes.Repeat([]byte{7}, 32)

// documentKeys is the document key store of the fixture Home. Nothing in a
// migration, backup or restore on the same Home writes or deletes a key.
type documentKeys struct{ t *testing.T }

func (b documentKeys) Read(target string) ([]byte, bool, error) {
	if target != documentKeyRef {
		return nil, false, nil
	}
	return bytes.Clone(documentKey), true, nil
}
func (b documentKeys) Write(string, []byte) error {
	b.t.Fatal("document key written")
	return nil
}
func (b documentKeys) Delete(string) (bool, error) {
	b.t.Fatal("document key deleted")
	return false, nil
}

// seedDocuments writes one stored document, its ledger and key state.
func seedDocuments(t *testing.T, home string) {
	t.Helper()
	state := keys.State{Version: 1, Algorithm: keys.Algorithm, DataHomeID: testHomeID, ActiveKeyID: documentKeyID}
	raw, err := state.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, home, "documents/key_state.json", raw)
	blob, err := envelope.Encrypt([]byte(documentPlain), documentKey, envelope.Context{DataHomeID: testHomeID, KeyID: documentKeyID, Purpose: "blob", ObjectID: documentID})
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, home, "documents/files/"+documentID+".chdoc", blob)
	sum := sha256.Sum256([]byte(documentPlain))
	record := map[string]any{"id": documentID, "title": "Synthetic", "category": "Identity", "issued_on": "", "expires_on": "", "notes": "", "filename": "fixture.pdf", "content_type": "application/pdf", "size_bytes": len(documentPlain), "sha256": hex.EncodeToString(sum[:]), "created_at": "2026-09-08T12:00:00+00:00", "updated_at": "2026-09-08T12:00:00+00:00", "archived": false}
	ledger, err := json.Marshal(map[string]any{"version": 1, "documents": []any{record}})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := envelope.Encrypt(ledger, documentKey, envelope.Context{DataHomeID: testHomeID, KeyID: documentKeyID, Purpose: "ledger", ObjectID: "ledger"})
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, home, "documents/ledger.chdoc", sealed)
}

// wantDocuments checks the stored document is on disk as SEC-240 wrote it
// and opens under its own key.
func wantDocuments(t *testing.T, home string) {
	t.Helper()
	blob := onDisk(t, home, "documents/files/"+documentID+".chdoc")
	opened, err := envelope.Decrypt(blob, documentKey, envelope.Context{DataHomeID: testHomeID, KeyID: documentKeyID, Purpose: "blob", ObjectID: documentID})
	if err != nil || string(opened.Plaintext) != documentPlain {
		t.Fatal("stored document", err)
	}
	if _, err := envelope.Decrypt(onDisk(t, home, "documents/ledger.chdoc"), documentKey, envelope.Context{DataHomeID: testHomeID, KeyID: documentKeyID, Purpose: "ledger", ObjectID: "ledger"}); err != nil {
		t.Fatal("document ledger", err)
	}
}

func slotTarget(state vaultkey.State) string {
	return "CareerHub/stable/vault-key/" + state.DataHomeID + "/" + state.KeyID
}

func recoverPending(t *testing.T, ctx context.Context, home string, request Request, manager *vaultkey.Manager) (Result, *Error) {
	t.Helper()
	marker, err := os.ReadFile(filepath.Join(home, datahome.MarkerPath))
	if err != nil {
		t.Fatal(err)
	}
	info, p := datahome.ParseMarker(marker)
	if p != nil {
		t.Fatal(p)
	}
	if info.FormatVersion != datahome.EncryptedFormatVersion {
		return Recover(ctx, RecoverRequest{Request: request}, manager.Unlock)
	}
	// Marked encrypted: the process unlocks the Home first, as at startup.
	unlocked, q := homevault.Unlock(home, "stable", func() (vaultkey.Backend, error) { return fileSlots{os.Getenv("CH_ENCRYPT_SLOTS")}, nil })
	if q != nil {
		t.Fatal(q)
	}
	defer unlocked.Lock()
	return Recover(ctx, RecoverRequest{Request: request}, nil)
}

func seedPlainHome(t *testing.T, ctx context.Context, home, mode string) {
	t.Helper()
	marker, p := datahome.MarkerBytes("stable", testHomeID)
	if p != nil {
		t.Fatal(p)
	}
	writeRaw(t, home, datahome.MarkerPath, marker)
	for name, content := range fixtureSealed {
		writeRaw(t, home, name, []byte(content))
	}
	if mode == "seed-big-log" {
		writeRaw(t, home, legacyLogPath, bigLogContent())
	}
	for name, content := range fixtureRemainders {
		writeRaw(t, home, name, []byte(content))
	}
	writeRaw(t, home, runtimepaths.AgentConnectionFile, []byte(agentConnection))
	seedDocuments(t, home)
	writeRaw(t, home, databasePath, nil)
	db, err := sqlitestore.OpenReadWriteExisting(ctx, filepath.Join(home, filepath.FromSlash(databasePath)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "PRAGMA user_version=1; CREATE TABLE fixture(value TEXT); INSERT INTO fixture VALUES ('synthetic database row')"); err != nil {
		t.Fatal(err)
	}
	if mode == "seed-wal" {
		db.SetMaxOpenConns(1)
		if _, err = db.ExecContext(ctx, "PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO fixture VALUES ('row only in the WAL')"); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.Join(home, filepath.FromSlash(databasePath+"-wal"))); err != nil || info.Size() == 0 {
			t.Fatal("no live WAL", err)
		}
		os.Exit(86)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
}

// bigLogContent is a legacy log over the sealing limit: numbered lines of
// varying length, so the kept tail starts mid-window.
func bigLogContent() []byte {
	var out bytes.Buffer
	for i := 0; out.Len() <= int(runtimepaths.MaxObjectReadBytes)+3<<20; i++ {
		out.WriteString("{\"line\":")
		out.WriteString(strings.Repeat("7", i%97+1))
		out.WriteString("}\n")
	}
	return out.Bytes()
}

func writeRaw(t *testing.T, home, name string, content []byte) {
	t.Helper()
	path := filepath.Join(home, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
}

func removeRaw(t *testing.T, home, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(home, filepath.FromSlash(name))); err != nil {
		t.Fatal(err)
	}
}

func onDisk(t *testing.T, home, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(name, err)
	}
	return raw
}

func wantFile(t *testing.T, home, name string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(name))); err != nil {
		t.Fatal(name, err)
	}
}

func wantNoFile(t *testing.T, home, name string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(name))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(name, "still present", err)
	}
}

func stateOnDisk(t *testing.T, home string) vaultkey.State {
	t.Helper()
	state, err := vaultkey.ParseState(onDisk(t, home, runtimepaths.VaultKeyStateFile))
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func wantRefusal(t *testing.T, home string, run func() *Error, code string) {
	t.Helper()
	if p := run(); p == nil || p.Code != code {
		t.Fatalf("want %s, got %v", code, p)
	}
	wantNoFile(t, home, JournalPath)
}

// checkPlain requires the fixture Home exactly as seeded: plain marker,
// plaintext files, plain database and no journal or backup of its own.
func checkPlain(t *testing.T, ctx context.Context, home string) {
	t.Helper()
	if info, p := datahome.Inspect(home, nil); p != nil || info.FormatVersion != 2 {
		t.Fatal("plain Home not admitted as plain", p)
	}
	for name, content := range fixtureSealed {
		if got := onDisk(t, home, name); string(got) != content {
			t.Fatalf("%s changed: %q", name, got)
		}
	}
	if !bytes.HasPrefix(onDisk(t, home, databasePath), []byte(plainHeader)) {
		t.Fatal("database changed")
	}
	entries, err := os.ReadDir(filepath.Join(home, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "pre-encryption-") {
			t.Fatal("a refused migration left a backup", entry.Name())
		}
	}
	wantNoFile(t, home, JournalPath)
	wantNoFile(t, home, stagedDatabasePath)
}

func wantResult(t *testing.T, home string, result Result) {
	t.Helper()
	if !backupPattern.MatchString(result.BackupRelativePath) {
		t.Fatal("backup path", result.BackupRelativePath)
	}
	want := []string{result.BackupRelativePath}
	for name := range fixtureRemainders {
		want = append(want, name)
	}
	got := slices.Clone(result.Remainders)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("remainders %v, want %v", got, want)
	}
}

// checkEncrypted unlocks the migrated Home as a fresh process would and
// compares every file and the database with what was seeded.
func checkEncrypted(t *testing.T, ctx context.Context, home string, slots fileSlots, mode string) {
	t.Helper()
	bigLog := mode == "check-big-log" || mode == "check-big-log-dropped"
	wantNoFile(t, home, tornStage)
	wantNoFile(t, home, JournalPath)
	wantNoFile(t, home, stagedDatabasePath)
	if _, p := datahome.Inspect(home, nil); p == nil || p.Code != "DATA_HOME_LOCKED" {
		t.Fatal("encrypted Home admitted without unlocking", p)
	}
	unlocked, p := homevault.Unlock(home, "stable", func() (vaultkey.Backend, error) { return slots, nil })
	if p != nil || unlocked == nil {
		t.Fatal("unlock", p)
	}
	defer unlocked.Lock()
	if info, p := datahome.Inspect(home, nil); p != nil || info.FormatVersion != datahome.EncryptedFormatVersion {
		t.Fatal("unlocked Home refused", p)
	}
	root, e := runtimepaths.Open(home)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	for name, content := range fixtureSealed {
		if name == legacyLogPath && bigLog {
			continue
		}
		if raw := onDisk(t, home, name); !sealedfile.IsSealed(raw) || bytes.Contains(raw, []byte(content)) {
			t.Fatalf("%s is not sealed on disk", name)
		}
		plain, _, e := root.ReadObjectFile(name, runtimepaths.MaxObjectReadBytes)
		if e != nil || string(plain) != content {
			t.Fatalf("%s: %q %v", name, plain, e)
		}
	}
	if bigLog {
		original := bigLogContent()
		plain, _, e := root.ReadObjectFile(legacyLogPath, runtimepaths.MaxObjectReadBytes)
		if e != nil {
			t.Fatal(e)
		}
		// The newest whole lines that fit: everything after the first line
		// break among the last MaxObjectReadBytes+1 bytes.
		window := original[len(original)-int(runtimepaths.MaxObjectReadBytes)-1:]
		want := window[bytes.IndexByte(window, '\n')+1:]
		if len(want) == 0 || !bytes.Equal(plain, want) {
			t.Fatalf("trimmed log is %d bytes, want the %d-byte whole-line tail", len(plain), len(want))
		}
	}
	for name, content := range fixtureRemainders {
		if got := onDisk(t, home, name); string(got) != content {
			t.Fatalf("remainder %s changed", name)
		}
	}
	if got := onDisk(t, home, runtimepaths.AgentConnectionFile); string(got) != agentConnection {
		t.Fatal("agent connection file changed")
	}
	wantDocuments(t, home)
	raw := onDisk(t, home, databasePath)
	if bytes.HasPrefix(raw, []byte(plainHeader)) || bytes.Contains(raw, []byte("synthetic database row")) {
		t.Fatal("database is plain on disk")
	}
	db, err := sqlitestore.OpenReadOnly(ctx, filepath.Join(home, filepath.FromSlash(databasePath)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows []string
	result, err := db.QueryContext(ctx, "SELECT value FROM fixture ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	for result.Next() {
		var value string
		if err := result.Scan(&value); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, value)
	}
	if err := result.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{"synthetic database row"}
	if mode == "check-wal" {
		want = append(want, "row only in the WAL")
	}
	if !slices.Equal(rows, want) {
		t.Fatal("database rows", rows)
	}
	var version int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatal("schema version", version, err)
	}
	if mode == "check-big-log-dropped" {
		// The owner finished without the backup; recovery wrote none.
		if backups, err := filepath.Glob(filepath.Join(home, "backups", "pre-encryption-*.zip")); err != nil || len(backups) != 0 {
			t.Fatal("backup after dropping older lines", backups, err)
		}
		return
	}
	// The plain pre-migration backup holds the whole log as it was.
	backups, err := filepath.Glob(filepath.Join(home, "backups", "pre-encryption-*.zip"))
	if err != nil || len(backups) != 1 {
		t.Fatal("pre-migration backup", backups, err)
	}
	manifest, q := homebackup.VerifyLocal(ctx, root, "backups/"+filepath.Base(backups[0]))
	if q != nil {
		t.Fatal(q)
	}
	logContent := []byte(fixtureSealed[legacyLogPath])
	if bigLog {
		logContent = bigLogContent()
	}
	sum := sha256.Sum256(logContent)
	if !slices.ContainsFunc(manifest.Files, func(f homebackup.File) bool {
		return f.RelativePath == legacyLogPath && f.SizeBytes == int64(len(logContent)) && f.SHA256 == hex.EncodeToString(sum[:])
	}) {
		t.Fatal("backup lacks the whole log")
	}
	for _, name := range []string{"documents/key_state.json", "documents/ledger.chdoc", "documents/files/" + documentID + ".chdoc"} {
		if !slices.ContainsFunc(manifest.Files, func(f homebackup.File) bool { return f.RelativePath == name }) {
			t.Fatal("pre-migration backup lacks", name)
		}
	}
}

// backupRoundTrip backs up the migrated Home under its vault and restores it.
func backupRoundTrip(t *testing.T, ctx context.Context, home string, slots fileSlots) {
	t.Helper()
	unlocked, p := homevault.Unlock(home, "stable", func() (vaultkey.Backend, error) { return slots, nil })
	if p != nil {
		t.Fatal(p)
	}
	defer unlocked.Lock()
	vault, q := homebackup.NewVault(unlocked.Vault())
	if q != nil {
		t.Fatal(q)
	}
	defer vault.Forget()
	const archive = "backups/after-encryption.zip"
	if _, q := homebackup.CreateOwned(ctx, homebackup.CreateRequest{DataRoot: home, Channel: "stable", ArchiveRelativePath: archive, ConfirmWritersStopped: true, Vault: vault}, documentKeys{t}); q != nil {
		t.Fatal("encrypted backup", q)
	}
	raw := onDisk(t, home, archive)
	for _, content := range fixtureSealed {
		if bytes.Contains(raw, []byte(content)) {
			t.Fatal("encrypted backup holds plaintext")
		}
	}
	// The backup carries the document key under the vault, so the recovery
	// key restores documents/ on another PC.
	archived, q := homebackup.Inspect(ctx, bytes.NewReader(raw), int64(len(raw)))
	if q != nil {
		t.Fatal(q)
	}
	wrapped, q := archived.DocumentKeys(vault)
	if q != nil || len(wrapped) != 1 || !bytes.Equal(wrapped[documentKeyID], documentKey) {
		t.Fatal("encrypted backup lacks the document key", q)
	}
	if _, q := homebackup.RestoreOwned(ctx, homebackup.RestoreRequest{DataRoot: home, Channel: "stable", ArchiveRelativePath: archive, ConfirmWritersStopped: true, Vault: vault}, documentKeys{t}); q != nil {
		t.Fatal("encrypted restore", q)
	}
	wantDocuments(t, home)
}
