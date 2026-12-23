//go:build windows

package startup

import (
	"bytes"
	"careerhub.local/backend/internal/sidecar/readonly"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"careerhub.local/backend/internal/sidecar/protocol"
	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/documents/envelope"
	"careerhub.local/backend/internal/storage/documents/keys"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/homeencrypt"
	"careerhub.local/backend/internal/storage/homevault"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/secretstore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

const (
	encryptionHomeID   = "dh_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	encryptionDocument = "synthetic stored document"
)

// encryptionFixture is a plain Home with a job and one stored document under
// the key backupTestKeys serves.
func encryptionFixture(t *testing.T) protocol.StartRecord {
	t.Helper()
	start := fixture(t)
	writeFixture(t, start.DataRoot, "jobs/a.txt", encryptedJob)
	raw, p := datahome.MarkerBytes("dev", encryptionHomeID)
	if p != nil {
		t.Fatal(p)
	}
	writeFixture(t, start.DataRoot, datahome.MarkerPath, string(raw))
	keyID, docID := "key_"+strings.Repeat("b", 32), "doc_"+strings.Repeat("c", 32)
	key := bytes.Repeat([]byte{7}, 32)
	state := keys.State{Version: 1, Algorithm: keys.Algorithm, DataHomeID: encryptionHomeID, ActiveKeyID: keyID}
	stateRaw, err := state.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, start.DataRoot, "documents/key_state.json", string(stateRaw))
	plain := []byte(encryptionDocument)
	blob, err := envelope.Encrypt(plain, key, envelope.Context{DataHomeID: encryptionHomeID, KeyID: keyID, Purpose: "blob", ObjectID: docID})
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, start.DataRoot, "documents/files/"+docID+".chdoc", string(blob))
	sum := sha256.Sum256(plain)
	record := map[string]any{"id": docID, "title": "Synthetic", "category": "Identity", "issued_on": "", "expires_on": "", "notes": "", "filename": "fixture.pdf", "content_type": "application/pdf", "size_bytes": len(plain), "sha256": hex.EncodeToString(sum[:]), "created_at": "2026-09-08T12:00:00+00:00", "updated_at": "2026-09-08T12:00:00+00:00", "archived": false}
	ledger, err := json.Marshal(map[string]any{"version": 1, "documents": []any{record}})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := envelope.Encrypt(ledger, key, envelope.Context{DataHomeID: encryptionHomeID, KeyID: keyID, Purpose: "ledger", ObjectID: "ledger"})
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, start.DataRoot, "documents/ledger.chdoc", string(sealed))
	return start
}

// The whole encryption flow, one maintenance process per command as the app
// runs it: each claims the Home until it exits.
func TestEncryptionMaintenance(t *testing.T) {
	start, slots := encryptionFixture(t), t.TempDir()
	for _, mode := range []string{
		"remainders-plain", "migrate-unprepared", "prepare", "prepare-again", "migrate-stale", "migrate",
		"remainders-locked", "migrate-again", "recover-not-pending", "list-without-backup", "remove-without-backup", "backup",
		"list", "remove", "check",
	} {
		runEncryptionStep(t, start, slots, mode)
	}
}

// An interrupted migration is reported by recovery inspection and finished by
// recover, from a Home still marked plain and from one already marked
// encrypted.
func TestEncryptionMaintenanceRecovers(t *testing.T) {
	start, slots := encryptionFixture(t), t.TempDir()
	for _, mode := range []string{"prepare", "interrupt", "inspect", "remainders-pending", "recover", "check", "interrupt-encrypted", "inspect", "recover", "check"} {
		runEncryptionStep(t, start, slots, mode)
	}
}

func runEncryptionStep(t *testing.T, start protocol.StartRecord, slots, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEncryptionMaintenanceHelper$")
	cmd.Env = append(os.Environ(), "CH_ENC_STEP_HOME="+start.DataRoot, "CH_ENC_STEP_RES="+start.ResourceRoot, "CH_ENC_STEP_SLOTS="+slots, "CH_ENC_STEP_MODE="+mode)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", mode, err, out)
	}
}

func encryptionCode(err error) string {
	switch p := err.(type) {
	case *Error:
		return p.Code
	case *homeencrypt.Error:
		return p.Code
	}
	return ""
}

func TestEncryptionMaintenanceHelper(t *testing.T) {
	mode := os.Getenv("CH_ENC_STEP_MODE")
	if mode == "" {
		return
	}
	ctx := context.Background()
	start := protocol.StartRecord{DataRoot: os.Getenv("CH_ENC_STEP_HOME"), ResourceRoot: os.Getenv("CH_ENC_STEP_RES"), Channel: "dev"}
	slots := vaultSlots{os.Getenv("CH_ENC_STEP_SLOTS")}
	stores := encryptionStores{
		slots:     func() (vaultkey.Backend, error) { return slots, nil },
		documents: func() (secretstore.Backend, error) { return &backupTestKeys{t: t}, nil },
	}
	// The app unlocks the Home in every maintenance process before the
	// command, as unlockForProcess does through the Windows slot.
	var unlocked *homevault.Unlocked
	defer func() { unlocked.Lock() }()
	unlock := func() {
		home, p := homevault.Unlock(start.DataRoot, start.Channel, func() (vaultkey.Backend, error) { return slots, nil })
		if p != nil {
			t.Fatal("unlock", p)
		}
		unlocked = home
	}
	source := func() *vaultkey.Vault {
		if unlocked == nil {
			return nil
		}
		return unlocked.Vault()
	}
	run := func(command string, edit func(*protocol.EncryptionRequest)) (EncryptionOutcome, string) {
		request := protocol.EncryptionRequest{Command: command, Start: start}
		if edit != nil {
			edit(&request)
		}
		out, err := runEncryptionForProcess(ctx, request, stores, source)
		if err != nil {
			return out, encryptionCode(err)
		}
		return out, ""
	}
	want := func(step, got, code string) {
		t.Helper()
		if got != code {
			t.Fatalf("%s: got %q, want %q", step, got, code)
		}
	}
	keyID := func() string {
		raw, err := os.ReadFile(filepath.Join(start.DataRoot, runtimepaths.VaultKeyStateFile))
		if err != nil {
			t.Fatal(err)
		}
		state, err := vaultkey.ParseState(raw)
		if err != nil {
			t.Fatal(err)
		}
		return state.KeyID
	}
	// Each command runs in its own process: a listing's fingerprints reach
	// the removal through a file, as they reach it through the app.
	listed := filepath.Join(slots.dir, "listed")
	keep := func(items []homeencrypt.Remainder) {
		var fingerprints []string
		for _, item := range items {
			fingerprints = append(fingerprints, item.Fingerprint+" "+item.Path)
		}
		if err := os.WriteFile(listed, []byte(strings.Join(fingerprints, "|")), 0600); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() (fingerprints, paths []string) {
		raw, err := os.ReadFile(listed)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "|") {
			fingerprint, path, _ := strings.Cut(line, " ")
			fingerprints, paths = append(fingerprints, fingerprint), append(paths, path)
		}
		return fingerprints, paths
	}
	saved := func(id string) func(*protocol.EncryptionRequest) {
		return func(r *protocol.EncryptionRequest) { r.RecoveryKeySavedFor = id }
	}
	switch mode {
	case "remainders-plain":
		_, code := run(protocol.EncryptionRemaindersCommand, nil)
		want(mode, code, "ENCRYPTION_HOME_NOT_ENCRYPTED")
	case "migrate-unprepared":
		_, code := run(protocol.EncryptionMigrateCommand, saved("vk_"+strings.Repeat("0", 32)))
		want(mode, code, "ENCRYPTION_NOT_PREPARED")
	case "prepare", "prepare-again":
		out, code := run(protocol.EncryptionPrepareCommand, nil)
		want(mode, code, "")
		defer out.Prepared.RecoveryKey.Forget()
		if out.Prepared.KeyID != keyID() {
			t.Fatal("prepare returned another key's id")
		}
		if _, err := protocol.EncryptionPreparedRecord(out.Prepared.KeyID, out.Prepared.RecoveryKey.Text()); err != nil {
			t.Fatal("recovery key does not fit its record", err)
		}
		if mode == "prepare" {
			// Keep the first key's id: preparing again makes its
			// confirmation stale.
			if err := os.WriteFile(filepath.Join(slots.dir, "first-key"), []byte(out.Prepared.KeyID), 0600); err != nil {
				t.Fatal(err)
			}
		}
	case "migrate-stale":
		first, err := os.ReadFile(filepath.Join(slots.dir, "first-key"))
		if err != nil || string(first) == keyID() {
			t.Fatal("first key", err)
		}
		_, code := run(protocol.EncryptionMigrateCommand, saved(string(first)))
		want(mode, code, "ENCRYPTION_RECOVERY_KEY_CONFIRMATION_STALE")
		if _, err := os.Stat(filepath.Join(start.DataRoot, homeencrypt.JournalPath)); err == nil {
			t.Fatal("a stale confirmation started the migration")
		}
	case "migrate":
		out, code := run(protocol.EncryptionMigrateCommand, saved(keyID()))
		want(mode, code, "")
		if len(out.Result.Remainders) != 1 || !strings.HasPrefix(out.Result.Remainders[0], "backups/pre-encryption-") {
			t.Fatal("remainders", out.Result.Remainders)
		}
	case "remainders-locked":
		_, code := run(protocol.EncryptionRemaindersCommand, nil)
		want(mode, code, "DATA_HOME_LOCKED")
	case "migrate-again":
		unlock()
		_, code := run(protocol.EncryptionMigrateCommand, saved(keyID()))
		want(mode, code, "ENCRYPTION_NOT_REQUIRED")
	case "recover-not-pending":
		unlock()
		_, code := run(protocol.EncryptionRecoverCommand, nil)
		want(mode, code, "ENCRYPTION_NOT_PENDING")
	case "list-without-backup":
		unlock()
		out, code := run(protocol.EncryptionRemaindersCommand, nil)
		want(mode, code, "")
		if len(out.Listing.Remainders) != 1 || out.Listing.Remainders[0].Kind != homeencrypt.RemainderArchive || len(out.Listing.EncryptedBackups) != 0 {
			t.Fatal("listing", out.Listing)
		}
		keep(out.Listing.Remainders)
	case "remove-without-backup":
		// The plain backup is the only other copy until an encrypted one exists.
		unlock()
		fingerprints, _ := kept()
		out, code := run(protocol.EncryptionRemoveRemaindersCommand, func(r *protocol.EncryptionRequest) { r.Remove = fingerprints })
		want(mode, code, "ENCRYPTION_NO_ENCRYPTED_BACKUP")
		if len(out.Removed.Outcomes) != 0 {
			t.Fatal("removed without a backup", out.Removed)
		}
	case "backup":
		unlock()
		if _, err := createBackupForProcess(ctx, protocol.BackupCreateRequest{Start: start, ConfirmWritersStopped: true, ArchiveRelativePath: "backups/encrypted.zip"}, func() (secretstore.Backend, error) { return &backupTestKeys{t: t}, nil }, source); err != nil {
			t.Fatal("encrypted backup", err)
		}
		if bytes.Contains(readEncryptedArchive(t, start.DataRoot, "backups/encrypted.zip"), []byte(encryptedJob)) {
			t.Fatal("encrypted backup holds plaintext")
		}
	case "list":
		unlock()
		out, code := run(protocol.EncryptionRemaindersCommand, nil)
		want(mode, code, "")
		if !slices.Equal(out.Listing.EncryptedBackups, []string{"backups/encrypted.zip"}) || len(out.Listing.Remainders) != 1 {
			t.Fatal("listing", out.Listing)
		}
		keep(out.Listing.Remainders)
	case "remove":
		unlock()
		fingerprints, paths := kept()
		unknown := strings.Repeat("0", 64)
		out, code := run(protocol.EncryptionRemoveRemaindersCommand, func(r *protocol.EncryptionRequest) { r.Remove = append(fingerprints, unknown) })
		want(mode, code, "")
		if len(out.Removed.Outcomes) != 2 || out.Removed.Outcomes[0].Code != "" || out.Removed.Outcomes[1].Code != "REMAINDER_NOT_OFFERED" || len(out.Removed.Remaining.Remainders) != 0 {
			t.Fatal("removal", out.Removed)
		}
		if _, err := os.Stat(filepath.Join(start.DataRoot, filepath.FromSlash(paths[0]))); !os.IsNotExist(err) {
			t.Fatal("plain backup kept", err)
		}
	case "check":
		unlock()
		wantEncryptedHome(t, start)
	case "interrupt":
		interruptMigration(t, ctx, start, keyID())
	case "interrupt-encrypted":
		// Marked encrypted, every file converted, the journal not yet removed.
		interruptEncrypted(t, start)
	case "inspect":
		unlock()
		kind, err := InspectRecoveryForProcess(ctx, start)
		if err != nil || kind != datahome.RecoveryEncryption {
			t.Fatal("inspection", kind, err)
		}
	case "remainders-pending":
		_, code := run(protocol.EncryptionRemaindersCommand, nil)
		want(mode, code, "DATA_HOME_RECOVERY_REQUIRED")
	case "recover":
		unlock()
		out, code := run(protocol.EncryptionRecoverCommand, nil)
		want(mode, code, "")
		if len(out.Result.Remainders) == 0 {
			t.Fatal("the pre-migration backup was not listed")
		}
		if _, err := os.Stat(filepath.Join(start.DataRoot, homeencrypt.JournalPath)); !os.IsNotExist(err) {
			t.Fatal("journal kept", err)
		}
	default:
		t.Fatal("unknown mode", mode)
	}
}

// wantEncryptedHome checks the Home is encrypted, readable through the
// process unlock, and holds no plaintext of the job.
func wantEncryptedHome(t *testing.T, start protocol.StartRecord) {
	t.Helper()
	info, p := datahome.Inspect(start.DataRoot, &start.Channel)
	if p != nil || info.FormatVersion != datahome.EncryptedFormatVersion {
		t.Fatal("encrypted Home", info, p)
	}
	raw, err := os.ReadFile(filepath.Join(start.DataRoot, "jobs", "a.txt"))
	if err != nil || bytes.Contains(raw, []byte(encryptedJob)) {
		t.Fatal("job not sealed", err)
	}
	root, e := runtimepaths.Open(start.DataRoot)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if content, _, e := root.ReadObjectFile("jobs/a.txt", runtimepaths.MaxObjectReadBytes); e != nil || string(content) != encryptedJob {
		t.Fatal("job unreadable", e)
	}
	// documents/ keeps its own encryption: it is copied as it was.
	if _, err := os.Stat(filepath.Join(start.DataRoot, "documents", "ledger.chdoc")); err != nil {
		t.Fatal("documents", err)
	}
	// The app learns the Home is encrypted from the runtime facts.
	workspace, err := readonly.Open(start)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := workspace.RuntimeInfo(context.Background())
	var runtime map[string]any
	if err != nil || json.Unmarshal(facts, &runtime) != nil || runtime["data_home_encryption"] != "encrypted" || fmt.Sprint(runtime["data_home_format_version"]) != "3" {
		t.Fatal("runtime facts", string(facts), err)
	}
}

// interruptMigration leaves the Home as a migration that stopped right after
// its journal: a verified plain backup and the journal, nothing converted.
func interruptMigration(t *testing.T, ctx context.Context, start protocol.StartRecord, keyID string) {
	t.Helper()
	root, e := runtimepaths.Open(start.DataRoot)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e := root.ClaimForProcess(); e != nil {
		t.Fatal(e)
	}
	backup := "backups/pre-encryption-" + strings.Repeat("d", 32) + ".zip"
	if _, p := homebackup.CreateOwned(ctx, homebackup.CreateRequest{DataRoot: start.DataRoot, Channel: start.Channel, ArchiveRelativePath: backup, ConfirmWritersStopped: true}, &backupTestKeys{t: t}); p != nil {
		t.Fatal("backup", p)
	}
	writeJournal(t, start, keyID, backup)
}

func interruptEncrypted(t *testing.T, start protocol.StartRecord) {
	t.Helper()
	backups, err := filepath.Glob(filepath.Join(start.DataRoot, "backups", "pre-encryption-*.zip"))
	if err != nil || len(backups) != 1 {
		t.Fatal(backups, err)
	}
	raw, err := os.ReadFile(filepath.Join(start.DataRoot, runtimepaths.VaultKeyStateFile))
	if err != nil {
		t.Fatal(err)
	}
	state, err := vaultkey.ParseState(raw)
	if err != nil {
		t.Fatal(err)
	}
	writeJournal(t, start, state.KeyID, "backups/"+filepath.Base(backups[0]))
}

func writeJournal(t *testing.T, start protocol.StartRecord, keyID, backup string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(start.DataRoot, filepath.FromSlash(backup)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	// The journal's own field order, which recovery requires.
	type stored struct {
		Path   string `json:"path"`
		Size   int    `json:"size"`
		SHA256 string `json:"sha256"`
	}
	journal, err := json.Marshal(struct {
		Version    int    `json:"version"`
		DataHomeID string `json:"data_home_id"`
		Channel    string `json:"channel"`
		KeyID      string `json:"key_id"`
		Backup     stored `json:"backup"`
		Log        any    `json:"log"`
	}{1, encryptionHomeID, start.Channel, keyID, stored{backup, len(raw), hex.EncodeToString(sum[:])}, nil})
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, start.DataRoot, homeencrypt.JournalPath, string(journal)+"\n")
}
