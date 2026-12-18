//go:build windows

package startup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"careerhub.local/backend/internal/sidecar/protocol"
	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/homeencrypt"
	"careerhub.local/backend/internal/storage/homevault"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/secretstore"
	"careerhub.local/backend/internal/storage/vaultkey"
)

const encryptedJob = "synthetic encrypted job"

// vaultSlots is a credential store kept in files outside the Home, so the
// vault key slot one helper process writes is there for the next.
type vaultSlots struct{ dir string }

func (s vaultSlots) path(target string) string {
	sum := sha256.Sum256([]byte(target))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:]))
}
func (s vaultSlots) Write(target string, secret []byte) error {
	return os.WriteFile(s.path(target), secret, 0600)
}
func (s vaultSlots) Read(target string) ([]byte, bool, error) {
	raw, err := os.ReadFile(s.path(target))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return raw, err == nil, err
}
func (s vaultSlots) Delete(target string) (bool, error) {
	err := os.Remove(s.path(target))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func TestEncryptedHomeBackupMaintenance(t *testing.T) {
	start, slots := fixture(t), t.TempDir()
	writeFixture(t, start.DataRoot, "jobs/a.txt", encryptedJob)
	raw, p := datahome.MarkerBytes("dev", "dh_"+strings.Repeat("a", 32))
	if p != nil {
		t.Fatal(p)
	}
	writeFixture(t, start.DataRoot, datahome.MarkerPath, string(raw))
	// Each maintenance call claims the Home until its process exits.
	for _, mode := range []string{"encrypt", "locked-create", "locked-recover", "create-without-vault", "create", "restore-plain", "restore"} {
		runEncryptedMaintenance(t, start, slots, mode)
	}
	// An encrypted archive brought into a plain Home is refused.
	plain := fixture(t)
	writeFixture(t, plain.DataRoot, "jobs/a.txt", "plain job")
	raw, p = datahome.MarkerBytes("dev", "dh_"+strings.Repeat("c", 32))
	if p != nil {
		t.Fatal(p)
	}
	writeFixture(t, plain.DataRoot, datahome.MarkerPath, string(raw))
	archive, err := os.ReadFile(filepath.Join(start.DataRoot, "backups", "encrypted.zip"))
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, plain.DataRoot, "backups/encrypted.zip", string(archive))
	runEncryptedMaintenance(t, plain, slots, "plain-restore")
}

func runEncryptedMaintenance(t *testing.T, start protocol.StartRecord, slots, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEncryptedHomeBackupMaintenanceHelper$")
	cmd.Env = append(os.Environ(), "CH_ENC_MAINT_HOME="+start.DataRoot, "CH_ENC_MAINT_RES="+start.ResourceRoot, "CH_ENC_MAINT_SLOTS="+slots, "CH_ENC_MAINT_MODE="+mode)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", mode, err, out)
	}
}

func maintenanceCode(err error) string {
	switch p := err.(type) {
	case *Error:
		return p.Code
	case *homebackup.Error:
		return p.Code
	}
	return ""
}

func TestEncryptedHomeBackupMaintenanceHelper(t *testing.T) {
	mode := os.Getenv("CH_ENC_MAINT_MODE")
	if mode == "" {
		return
	}
	ctx := context.Background()
	start := protocol.StartRecord{DataRoot: os.Getenv("CH_ENC_MAINT_HOME"), ResourceRoot: os.Getenv("CH_ENC_MAINT_RES"), Channel: "dev"}
	slots := vaultSlots{os.Getenv("CH_ENC_MAINT_SLOTS")}
	factory := func() (secretstore.Backend, error) { return &backupTestKeys{t: t}, nil }
	backupRequest := func(archive string) protocol.BackupCreateRequest {
		return protocol.BackupCreateRequest{Start: start, ConfirmWritersStopped: true, ArchiveRelativePath: archive}
	}
	restoreRequest := func(archive string) protocol.BackupRestoreRequest {
		return protocol.BackupRestoreRequest{Command: protocol.BackupRestoreCommand, Start: start, ConfirmWritersStopped: true, ArchiveRelativePath: archive}
	}
	unlock := func() *homevault.Unlocked {
		unlocked, p := homevault.Unlock(start.DataRoot, "dev", func() (vaultkey.Backend, error) { return slots, nil })
		if p != nil || unlocked == nil {
			t.Fatal("unlock", p)
		}
		return unlocked
	}
	switch mode {
	case "encrypt":
		root, e := runtimepaths.Open(start.DataRoot)
		if e != nil {
			t.Fatal(e)
		}
		defer root.Close()
		if e := root.ClaimForProcess(); e != nil {
			t.Fatal(e)
		}
		manager, err := vaultkey.NewManager("dev", slots, nil)
		if err != nil {
			t.Fatal(err)
		}
		request := homeencrypt.Request{DataRoot: start.DataRoot, Channel: "dev", ConfirmWritersStopped: true}
		prepared, p := homeencrypt.Prepare(ctx, request, manager)
		if p != nil {
			t.Fatal("prepare", p)
		}
		prepared.RecoveryKey.Forget()
		if _, p := homeencrypt.Migrate(ctx, homeencrypt.MigrateRequest{Request: request, RecoveryKeySavedFor: prepared.KeyID}, manager.Unlock, &backupTestKeys{t: t}); p != nil {
			t.Fatal("migrate", p)
		}
	// Nothing unlocked the Home in the locked steps: each command stops at
	// admission, before any key or archive is read.
	case "locked-create":
		_, err := createBackupForProcess(ctx, backupRequest("backups/locked.zip"), factory, processVault)
		if code := maintenanceCode(err); code != "DATA_HOME_LOCKED" {
			t.Fatal("locked backup", code, err)
		}
	case "locked-recover":
		recover := protocol.BackupRestoreRequest{Command: protocol.BackupRestoreRecoverCommand, Start: start, ConfirmWritersStopped: true}
		_, err := runBackupRestoreForProcess(ctx, recover, factory, processVault)
		if code := maintenanceCode(err); code != "DATA_HOME_LOCKED" {
			t.Fatal("locked recovery", code, err)
		}
	case "create-without-vault":
		unlocked := unlock()
		defer unlocked.Lock()
		_, err := createBackupForProcess(ctx, backupRequest("backups/no-vault.zip"), factory, nil)
		if code := maintenanceCode(err); code != "BACKUP_VAULT_REQUIRED" {
			t.Fatal("backup without the vault", code, err)
		}
	case "create":
		unlocked := unlock()
		defer unlocked.Lock()
		if _, err := createBackupForProcess(ctx, backupRequest("backups/encrypted.zip"), factory, unlocked.Vault); err != nil {
			t.Fatal("encrypted backup", err)
		}
		archive := readEncryptedArchive(t, start.DataRoot, "backups/encrypted.zip")
		if bytes.Contains(archive, []byte(encryptedJob)) {
			t.Fatal("encrypted backup holds plaintext")
		}
		if unlocked.Vault() == nil {
			t.Fatal("the backup forgot the process vault")
		}
	case "restore-plain":
		// The plain pre-migration backup cannot be restored in place.
		unlocked := unlock()
		defer unlocked.Lock()
		plain, err := filepath.Glob(filepath.Join(start.DataRoot, "backups", "pre-encryption-*.zip"))
		if err != nil || len(plain) != 1 {
			t.Fatal(plain, err)
		}
		before := snapshot(t, start.DataRoot)
		_, err = runBackupRestoreForProcess(ctx, restoreRequest("backups/"+filepath.Base(plain[0])), factory, unlocked.Vault)
		if code := maintenanceCode(err); code != "BACKUP_ENCRYPTION_REQUIRED" {
			t.Fatal("plain archive restored into an encrypted Home", code, err)
		}
		wantUnchanged(t, start.DataRoot, before)
	case "restore":
		unlocked := unlock()
		defer unlocked.Lock()
		if _, err := runBackupRestoreForProcess(ctx, restoreRequest("backups/encrypted.zip"), factory, unlocked.Vault); err != nil {
			t.Fatal("encrypted restore", err)
		}
		info, p := datahome.Inspect(start.DataRoot, &start.Channel)
		if p != nil || info.FormatVersion != datahome.EncryptedFormatVersion {
			t.Fatal("restored Home", info, p)
		}
		root, e := runtimepaths.Open(start.DataRoot)
		if e != nil {
			t.Fatal(e)
		}
		defer root.Close()
		if content, _, e := root.ReadObjectFile("jobs/a.txt", runtimepaths.MaxObjectReadBytes); e != nil || string(content) != encryptedJob {
			t.Fatal("restored job", e)
		}
	case "plain-restore":
		before := snapshot(t, start.DataRoot)
		_, err := runBackupRestoreForProcess(ctx, restoreRequest("backups/encrypted.zip"), factory, processVault)
		if code := maintenanceCode(err); code != "BACKUP_VAULT_REQUIRED" {
			t.Fatal("encrypted archive restored into a plain Home", code, err)
		}
		wantUnchanged(t, start.DataRoot, before)
	default:
		t.Fatal("unknown mode", mode)
	}
}

// wantUnchanged checks that every file before a refusal is still there as it
// was. A refused restore may leave empty working folders.
func wantUnchanged(t *testing.T, home string, before map[string]string) {
	t.Helper()
	after := snapshot(t, home)
	for name, content := range before {
		if after[name] != content {
			t.Fatal("refusal changed the Home", name)
		}
	}
}

func readEncryptedArchive(t *testing.T, home, relative string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(relative)))
	if err != nil {
		t.Fatal(err)
	}
	archive, p := homebackup.Inspect(context.Background(), bytes.NewReader(raw), int64(len(raw)))
	if p != nil || !archive.Encrypted() {
		t.Fatal("archive is not encrypted", p)
	}
	return raw
}
