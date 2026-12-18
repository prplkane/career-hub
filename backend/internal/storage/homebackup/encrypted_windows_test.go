//go:build windows

package homebackup

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
	"careerhub.local/backend/internal/storage/sqlitestore"
)

// Plaintexts of the encrypted fixture Home. None may appear in an archive.
var encryptedHomeSecrets = []string{"synthetic library resume", "synthetic job", "synthetic resume", "committed encrypted value", "synthetic encrypted document", "changed live", "SQLite format 3"}

const encryptedArchive = "backups/encrypted.zip"

// A sealed resume library file whose database row holds its plaintext digest.
const encryptedLibraryFile = "applications/resumes/library/a.txt"

func runEncryptedHomeHelper(t *testing.T, dir, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEncryptedHomeHelper$")
	cmd.Env = append(os.Environ(), "CH_ENCRYPTED_HOME="+dir, "CH_ENCRYPTED_MODE="+mode)
	out, err := cmd.CombinedOutput()
	// A crash run exits 87 at its crash point; seed-wal exits 86 to leave a
	// live WAL behind, as an application stopped mid-session would.
	want := map[string]int{"seed-wal": 86}[mode]
	if strings.HasPrefix(mode, "crash-") {
		want = 87
	}
	if want != 0 {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == want {
			return
		}
	}
	if err != nil || want != 0 {
		t.Fatalf("%s: %v\n%s", mode, err, out)
	}
}

func TestEncryptedHomeBackupNative(t *testing.T) {
	for _, mode := range []string{"roundtrip", "roundtrip-large", "not-sealed", "foreign-database", "seal-invalid", "partial"} {
		t.Run(mode, func(t *testing.T) { runEncryptedHomeHelper(t, t.TempDir(), mode) })
	}
	// A maintenance process that never unlocked the Home is refused before it
	// reads anything, even when it holds the backup vault.
	t.Run("locked-process", func(t *testing.T) {
		dir := t.TempDir()
		runEncryptedHomeHelper(t, dir, "seed-only")
		runEncryptedHomeHelper(t, dir, "roundtrip-unsealed")
	})
	t.Run("wal", func(t *testing.T) {
		dir := t.TempDir()
		runEncryptedHomeHelper(t, dir, "seed-wal")
		runEncryptedHomeHelper(t, dir, "roundtrip-seeded")
	})
}

func TestEncryptedHomeRestoreCrashRecovery(t *testing.T) {
	for _, stage := range []string{"after_journal", "after_move", "after_roots", "after_marker", "after_receipt", "after_commit", "wal-after_roots"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			if wal := strings.TrimPrefix(stage, "wal-"); wal != stage {
				runEncryptedHomeHelper(t, dir, "seed-wal")
				runEncryptedHomeHelper(t, dir, "create")
				stage = wal
			} else {
				runEncryptedHomeHelper(t, dir, "seed")
			}
			runEncryptedHomeHelper(t, dir, "crash-"+stage)
			if stage == "after_commit" {
				runEncryptedHomeHelper(t, dir, "inspect-committed")
				return
			}
			runEncryptedHomeHelper(t, dir, "recover")
		})
	}
}

func TestEncryptedHomeHelper(t *testing.T) {
	dir, mode := os.Getenv("CH_ENCRYPTED_HOME"), os.Getenv("CH_ENCRYPTED_MODE")
	if dir == "" || mode == "" {
		return
	}
	ctx := context.Background()
	vault := testBackupVault(t, testHomeID, 0x31)
	if mode != "roundtrip-unsealed" {
		disable, e := runtimepaths.EnableSealing(dir, vault.fileKey, vault.context, runtimepaths.SealingRequireSealed)
		if e != nil {
			t.Fatal(e)
		}
		defer disable()
	}
	root, e := runtimepaths.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e = root.ClaimForProcess(); e != nil {
		t.Fatal(e)
	}
	backend := &syntheticValidationKeys{t: t}
	write := func(name string, raw []byte) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	unsealed := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || !sealedfile.IsSealed(raw) {
			t.Fatalf("%s is not sealed on disk: %v", name, err)
		}
		plain, err := sealedfile.Open(raw, vault.fileKey, vault.context)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return string(plain)
	}
	databaseValue := func() string {
		t.Helper()
		db, err := sqlitestore.OpenReadOnlyEncrypted(ctx, filepath.Join(dir, filepath.FromSlash(databasePath)), vault.databaseKey())
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var value string
		if err = db.QueryRowContext(ctx, "SELECT value FROM fixture").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	restore := func(archive string, v *Vault, ops restoreOperations) (RestoreResult, *Error) {
		return restoreOwned(ctx, RestoreRequest{DataRoot: dir, Channel: "stable", ArchiveRelativePath: archive, ConfirmWritersStopped: true, Vault: v}, backend, ops)
	}

	switch {
	case mode == "recover":
		if _, p := datahome.Inspect(dir, nil); p == nil {
			t.Fatal("interrupted restore admitted startup")
		}
		result, p := RecoverOwned(ctx, RecoverRequest{DataRoot: dir, Channel: "stable", ConfirmWritersStopped: true, Vault: vault}, backend)
		if p != nil || !result.Finish.Complete {
			t.Fatal("recovery failed", result, p)
		}
		if got := unsealed("jobs/a.txt"); got != "changed live" {
			t.Fatalf("recovery did not return the live Home: %q", got)
		}
		if databaseValue() != "committed encrypted value" {
			t.Fatal("database changed by recovery")
		}
		return
	case mode == "inspect-committed":
		if _, p := datahome.Inspect(dir, nil); p != nil {
			t.Fatal("committed restore refused startup", p)
		}
		if got := unsealed("jobs/a.txt"); got != "synthetic job" {
			t.Fatalf("committed restore lost the archive's file: %q", got)
		}
		return
	case strings.HasPrefix(mode, "crash-"):
		stop := func(stage string) *Error {
			if mode == "crash-"+stage {
				os.Exit(87)
			}
			return nil
		}
		ops := restoreOperations{newID: newBackupID, checkpoint: stop}
		ops.finish.checkpoint = stop
		ops.roots.afterMove = func(int, restoreRootMove) *Error { return stop("after_move") }
		result, p := restore(encryptedArchive, vault, ops)
		t.Fatal("restore passed its crash point", result, p)
	}

	// Seed an encrypted Home: sealed files through the Home's own sealing, an
	// encrypted database and SEC-240 documents with their document key.
	if mode != "roundtrip-seeded" && mode != "roundtrip-unsealed" && mode != "create" {
		seedEncryptedHome(t, ctx, dir, mode, root, vault, write)
	}
	if mode == "seed-only" {
		return
	}

	request := CreateRequest{DataRoot: dir, Channel: "stable", ArchiveRelativePath: encryptedArchive, ConfirmWritersStopped: true, Vault: vault}
	if mode == "partial" {
		request.IncludeRoots = []string{"jobs"}
	}
	created, p := CreateOwned(ctx, request, backend)
	switch mode {
	case "roundtrip-unsealed":
		wantProblem(t, p, "DATA_HOME_LOCKED")
		return
	case "not-sealed", "foreign-database":
		wantProblem(t, p, "BACKUP_PAYLOAD_NOT_SEALED")
		return
	case "seal-invalid":
		wantProblem(t, p, "BACKUP_PAYLOAD_SEAL_INVALID")
		return
	}
	if p != nil || created.FullSourceValidation == nil || created.FullSourceValidation.DocumentsValidated != 1 || created.FullSourceValidation.ResumeFilesValidated != 1 {
		t.Fatal("encrypted backup failed", created, p)
	}
	archiveRaw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(encryptedArchive)))
	if err != nil {
		t.Fatal(err)
	}
	members := readZIPMembers(t, archiveRaw)
	if members[VaultSectionName] == nil || members[MACName] == nil {
		t.Fatal("format 3 entries missing")
	}
	for name, content := range members {
		for _, secret := range encryptedHomeSecrets {
			if bytes.Contains(content, []byte(secret)) {
				t.Fatalf("archive member %s holds plaintext %q", name, secret)
			}
		}
	}
	archive, p := Inspect(ctx, bytes.NewReader(archiveRaw), int64(len(archiveRaw)))
	if p != nil || !archive.Encrypted() || archive.Verify(ctx) != nil || archive.Authenticate(vault) != nil {
		t.Fatal("published archive does not authenticate", p)
	}
	documentKeys, p := archive.DocumentKeys(vault)
	if mode == "partial" {
		// An archive without documents/ carries no document key.
		if p != nil || len(documentKeys) != 0 {
			t.Fatal("partial archive carries document keys", p)
		}
		return
	}
	if p != nil || len(documentKeys) != 1 || !bytes.Equal(documentKeys[testDocumentKeyID], bytes.Repeat([]byte{7}, 32)) {
		t.Fatal("document key not carried", p)
	}
	clear(documentKeys[testDocumentKeyID])

	// The live Home moves on after the backup. Seal by hand so a process
	// without sealing writes the same bytes.
	changed, err := sealedfile.Seal([]byte("changed live"), vault.fileKey, vault.context)
	if err != nil {
		t.Fatal(err)
	}
	write("jobs/a.txt", changed)
	if mode == "seed" || mode == "create" {
		return
	}

	// Archives that do not belong to this encrypted Home are refused before
	// anything is extracted, and the live Home is untouched.
	write("backups/plain.zip", rewriteZIP(t, archiveRaw, func(name string, content []byte) ([]byte, bool) {
		switch name {
		case VaultSectionName, MACName:
			return nil, false
		case ManifestName:
			// A plain archive comes from a plain Home: both formats are 2.
			return bytes.ReplaceAll(content, []byte(`format_version":3`), []byte(`format_version":2`)), true
		}
		return content, true
	}))
	write("backups/tampered.zip", rewriteZIP(t, archiveRaw, func(name string, content []byte) ([]byte, bool) {
		if name == MACName {
			// Stay lowercase hex, so only the MAC check can refuse it.
			content = bytes.Clone(content)
			if content[0] == '0' {
				content[0] = '1'
			} else {
				content[0] = '0'
			}
		}
		return content, true
	}))
	for archive, code := range map[string]string{"backups/plain.zip": "BACKUP_ENCRYPTION_REQUIRED", "backups/tampered.zip": "BACKUP_AUTHENTICATION_FAILED"} {
		_, p := restore(archive, vault, restoreOperations{newID: newBackupID})
		wantProblem(t, p, code)
	}
	// An encrypted Home is never restored without its vault.
	_, p = restore(encryptedArchive, nil, restoreOperations{newID: newBackupID})
	wantProblem(t, p, "BACKUP_VAULT_REQUIRED")
	if unsealed("jobs/a.txt") != "changed live" {
		t.Fatal("refused restore changed the live Home")
	}

	result, p := restore(encryptedArchive, vault, restoreOperations{newID: newBackupID})
	if p != nil || !result.Finish.Complete {
		t.Fatal("encrypted restore failed", result, p)
	}
	if got := unsealed("jobs/a.txt"); got != "synthetic job" {
		t.Fatalf("restored file %q", got)
	}
	if got := unsealed("resume_versions/a.txt"); got != "synthetic resume" {
		t.Fatalf("restored file %q", got)
	}
	if mode == "roundtrip-large" {
		want := strings.Repeat("synthetic library resume", runtimepaths.MaxBackupReadChunk/len("synthetic library resume")+1)
		if got := unsealed(encryptedLibraryFile); got != want {
			t.Fatalf("restored large resume has %d bytes, want %d", len(got), len(want))
		}
	}
	if got := unsealed(result.RecoveryRelativePath + "/jobs/a.txt"); got != "changed live" {
		t.Fatalf("retained original %q", got)
	}
	if databaseValue() != "committed encrypted value" {
		t.Fatal("restored database")
	}
	if _, p := datahome.Inspect(dir, nil); p != nil {
		t.Fatal("restored Home refused startup", p)
	}
}

func readZIPMembers(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[file.Name] = content
	}
	return out
}

// rewriteZIP copies an archive's members in order through change.
func rewriteZIP(t *testing.T, raw []byte, change func(name string, content []byte) ([]byte, bool)) []byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	members := readZIPMembers(t, raw)
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, file := range z.File {
		content, keep := change(file.Name, members[file.Name])
		if !keep {
			continue
		}
		entry, err := w.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func seedEncryptedHome(t *testing.T, ctx context.Context, dir, mode string, root *runtimepaths.Root, vault *Vault, write func(string, []byte)) {
	t.Helper()
	marker, markerProblem := datahome.MarkerBytesFor("stable", testHomeID, datahome.EncryptedFormatVersion)
	if markerProblem != nil {
		t.Fatal(markerProblem)
	}
	write(datahome.MarkerPath, marker)
	write(runtimepaths.VaultKeyStateFile, vault.keyState)
	library := "synthetic library resume"
	document := "synthetic encrypted document"
	if mode == "roundtrip-large" {
		library = strings.Repeat(library, runtimepaths.MaxBackupReadChunk/len(library)+1)
		document = strings.Repeat(document, runtimepaths.MaxBackupReadChunk/len(document)+1)
	}
	for name, content := range map[string]string{"jobs/a.txt": "synthetic job", "resume_versions/a.txt": "synthetic resume", encryptedLibraryFile: library} {
		if _, e := root.EnsureDirectory(filepath.ToSlash(filepath.Dir(name))); e != nil {
			t.Fatal(e)
		}
		if _, e := root.CreateFile(name, []byte(content)); e != nil {
			t.Fatal(name, e)
		}
	}
	writeRestoreValidationDocumentContent(t, write, []byte(document))
	write(databasePath, nil)
	db, err := sqlitestore.OpenReadWriteExistingEncrypted(ctx, filepath.Join(dir, filepath.FromSlash(databasePath)), vault.databaseKey())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	journal := "DELETE"
	if mode == "seed-wal" {
		journal = "WAL"
	}
	if _, err = db.ExecContext(ctx, "PRAGMA journal_mode="+journal+"; PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1; CREATE TABLE fixture(value TEXT); INSERT INTO fixture VALUES ('committed encrypted value'); "+
		// The library records the plaintext size and digest of a sealed file.
		"CREATE TABLE resume_library(relative_path TEXT, sha256 TEXT, size_bytes INTEGER);"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO resume_library VALUES (?, ?, ?)", encryptedLibraryFile, testFile("", library).SHA256, len(library)); err != nil {
		t.Fatal(err)
	}
	if mode == "seed-wal" {
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(databasePath+"-wal"))); err != nil || info.Size() == 0 {
			t.Fatal("missing live WAL fixture", err)
		}
		os.Exit(86)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if mode == "not-sealed" {
		write("jobs/plain.txt", []byte("written around the sealing layer"))
	}
	if mode == "foreign-database" {
		write("jobs/private.sqlite3", []byte("unmanaged plaintext database"))
	}
	if mode == "seal-invalid" {
		foreign, err := sealedfile.Seal([]byte("sealed under another key"), bytes.Repeat([]byte{0x55}, sealedfile.KeyBytes), vault.context)
		if err != nil {
			t.Fatal(err)
		}
		write("jobs/foreign.txt", foreign)
	}

}
