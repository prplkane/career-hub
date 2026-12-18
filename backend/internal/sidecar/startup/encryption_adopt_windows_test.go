//go:build windows

package startup

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"careerhub.local/backend/internal/sidecar/protocol"
	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/documents/keys"
	"careerhub.local/backend/internal/storage/homevault"
	"careerhub.local/backend/internal/storage/secretstore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

const adoptArchive = "backups/moving.zip"

// An encrypted backup restored on another PC through the maintenance entry
// points, one process per command as the app runs them. PC1 encrypts and
// backs up the fixture Home; PC2 is a freshly bootstrapped Home with stores
// of its own.
func TestEncryptionMaintenanceAdoptsOnANewPC(t *testing.T) {
	first, firstSlots := encryptionFixture(t), t.TempDir()
	keyFile := filepath.Join(t.TempDir(), "recovery")
	for _, mode := range []string{"pc1-prepare", "pc1-migrate", "pc1-backup"} {
		runAdoptStep(t, first, firstSlots, "", mode, keyFile)
	}
	archive, err := os.ReadFile(filepath.Join(first.DataRoot, filepath.FromSlash(adoptArchive)))
	if err != nil {
		t.Fatal(err)
	}
	second, secondSlots, secondDocuments := fixture(t), t.TempDir(), t.TempDir()
	runAdoptStep(t, second, secondSlots, secondDocuments, "bootstrap", keyFile)
	if err := os.WriteFile(filepath.Join(second.DataRoot, filepath.FromSlash(adoptArchive)), archive, 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"adopt-wrong-key", "import-plain", "adopt", "adopt-again", "import", "restore", "check"} {
		runAdoptStep(t, second, secondSlots, secondDocuments, mode, keyFile)
	}
}

func runAdoptStep(t *testing.T, start protocol.StartRecord, slots, documents, mode, keyFile string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEncryptionAdoptHelper$")
	cmd.Env = append(os.Environ(), "CH_ADOPT_STEP_HOME="+start.DataRoot, "CH_ADOPT_STEP_RES="+start.ResourceRoot,
		"CH_ADOPT_STEP_SLOTS="+slots, "CH_ADOPT_STEP_DOCS="+documents, "CH_ADOPT_STEP_MODE="+mode, "CH_ADOPT_STEP_KEYFILE="+keyFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", mode, err, out)
	}
}

func TestEncryptionAdoptHelper(t *testing.T) {
	mode := os.Getenv("CH_ADOPT_STEP_MODE")
	if mode == "" {
		return
	}
	ctx := context.Background()
	start := protocol.StartRecord{DataRoot: os.Getenv("CH_ADOPT_STEP_HOME"), ResourceRoot: os.Getenv("CH_ADOPT_STEP_RES"), Channel: "dev"}
	slots, keyFile := vaultSlots{os.Getenv("CH_ADOPT_STEP_SLOTS")}, os.Getenv("CH_ADOPT_STEP_KEYFILE")
	// PC1 reads the fixture's document key; PC2 has a store of its own.
	var documents secretstore.Backend = &backupTestKeys{t: t}
	if dir := os.Getenv("CH_ADOPT_STEP_DOCS"); dir != "" {
		documents = vaultSlots{dir}
	}
	stores := encryptionStores{
		slots:     func() (vaultkey.Backend, error) { return slots, nil },
		documents: func() (secretstore.Backend, error) { return documents, nil },
	}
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
	run := func(request protocol.EncryptionRequest) (EncryptionOutcome, string) {
		request.Start = start
		out, err := runEncryptionForProcess(ctx, request, stores, source)
		if err != nil {
			return out, encryptionCode(err)
		}
		return out, ""
	}
	want := func(got, code string) {
		t.Helper()
		if got != code {
			t.Fatalf("%s: got %q, want %q", mode, got, code)
		}
	}
	recoveryKey := func() string {
		raw, err := os.ReadFile(keyFile)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	switch mode {
	case "pc1-prepare":
		out, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionPrepareCommand})
		want(code, "")
		defer out.Prepared.RecoveryKey.Forget()
		if err := os.WriteFile(keyFile, []byte(out.Prepared.RecoveryKey.Text()), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyFile+".id", []byte(out.Prepared.KeyID), 0600); err != nil {
			t.Fatal(err)
		}
	case "pc1-migrate":
		id, err := os.ReadFile(keyFile + ".id")
		if err != nil {
			t.Fatal(err)
		}
		_, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionMigrateCommand, RecoveryKeySavedFor: string(id)})
		want(code, "")
	case "pc1-backup":
		unlock()
		if _, err := createBackupForProcess(ctx, protocol.BackupCreateRequest{Start: start, ConfirmWritersStopped: true, ArchiveRelativePath: adoptArchive}, func() (secretstore.Backend, error) { return documents, nil }, source); err != nil {
			t.Fatal("encrypted backup", err)
		}
	case "bootstrap":
		if _, p := datahome.Bootstrap(ctx, start.DataRoot, start.Channel); p != nil {
			t.Fatal("bootstrap", p.Code)
		}
	case "adopt-wrong-key":
		// Another valid key: refused before anything changes.
		other, err := vaultkey.NewManager("dev", vaultSlots{t.TempDir()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		vault, wrong, err := other.Create(encryptionHomeID, func([]byte) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		vault.Forget()
		_, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionAdoptCommand, ArchiveRelativePath: adoptArchive, RecoveryKey: wrong.Text()})
		want(code, "ENCRYPTION_RECOVERY_KEY_INCORRECT")
		if entries, err := os.ReadDir(slots.dir); err != nil || len(entries) != 0 {
			t.Fatal("a refused key wrote a slot", entries, err)
		}
	case "import-plain":
		// Nothing to import into before the Home is adopted.
		_, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionImportKeysCommand, ArchiveRelativePath: adoptArchive})
		want(code, "ENCRYPTION_HOME_NOT_ENCRYPTED")
	case "adopt":
		out, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionAdoptCommand, ArchiveRelativePath: adoptArchive, RecoveryKey: recoveryKey()})
		want(code, "")
		if len(out.Result.Remainders) == 0 {
			t.Fatal("the adopted Home lists no plain copies")
		}
	case "adopt-again":
		// A Home adopted already is encrypted: the app moves on to importing.
		unlock()
		_, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionAdoptCommand, ArchiveRelativePath: adoptArchive, RecoveryKey: recoveryKey()})
		want(code, "ENCRYPTION_NOT_REQUIRED")
	case "import":
		unlock()
		out, code := run(protocol.EncryptionRequest{Command: protocol.EncryptionImportKeysCommand, ArchiveRelativePath: adoptArchive})
		want(code, "")
		if out.Imported != 1 {
			t.Fatal("imported", out.Imported)
		}
	case "restore":
		unlock()
		if _, err := runBackupRestoreForProcess(ctx, protocol.BackupRestoreRequest{Command: protocol.BackupRestoreCommand, Start: start, ArchiveRelativePath: adoptArchive, ConfirmWritersStopped: true}, func() (secretstore.Backend, error) { return documents, nil }, source); err != nil {
			t.Fatal("restore", err)
		}
	case "check":
		unlock()
		wantEncryptedHome(t, start)
		manager, err := keys.NewManager("dev", documents, nil)
		if err != nil {
			t.Fatal(err)
		}
		key, err := manager.LoadKey(encryptionHomeID, "key_"+string(bytes.Repeat([]byte("b"), 32)))
		if err != nil || !bytes.Equal(key, bytes.Repeat([]byte{7}, 32)) {
			t.Fatal("document key not on PC2", err)
		}
	default:
		t.Fatal("unknown mode", mode)
	}
}
