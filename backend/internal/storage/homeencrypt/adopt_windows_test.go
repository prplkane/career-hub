//go:build windows

package homeencrypt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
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

// The new-PC restore is proved between two simulated PCs. PC1 is the fixture
// Home, encrypted and backed up; it keeps its own credential store. PC2 is a
// freshly bootstrapped Home with empty stores of its own. After the three
// steps, everything is read back on PC2 with PC2's stores alone.

const (
	movedArchive     = "backups/moving.zip"
	otherHomeArchive = "backups/foreign.zip"
)

// pc is one simulated PC: a Data Home, its Windows vault slots and its
// document key store, each in its own directory.
type pc struct{ home, slots, documents string }

func newPC(t *testing.T) pc {
	return pc{t.TempDir(), t.TempDir(), t.TempDir()}
}

// runAdoptHelper runs one step on p in a fresh process. A crash step exits 87.
func runAdoptHelper(t *testing.T, p pc, mode string, extra ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAdoptHelper$")
	cmd.Env = append(os.Environ(), "CH_ADOPT_HOME="+p.home, "CH_ADOPT_SLOTS="+p.slots, "CH_ADOPT_DOCUMENTS="+p.documents, "CH_ADOPT_MODE="+mode)
	cmd.Env = append(cmd.Env, extra...)
	out, err := cmd.CombinedOutput()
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

// movedBackup encrypts the fixture Home on PC1, backs it up and returns PC1,
// the archive bytes and the recovery key text.
func movedBackup(t *testing.T) (pc, []byte, string) {
	t.Helper()
	first := newPC(t)
	runHelper(t, first.home, first.slots, "seed")
	keyFile := filepath.Join(t.TempDir(), "recovery.txt")
	runAdoptHelper(t, first, "pc1-encrypt-and-back-up", "CH_ADOPT_KEYFILE="+keyFile)
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	return first, onDiskT(t, first.home, movedArchive), string(key)
}

// freshPC bootstraps a new PC's Home and places the archive in its backups.
func freshPC(t *testing.T, archive []byte, channel string) pc {
	t.Helper()
	second := newPC(t)
	runAdoptHelper(t, second, "bootstrap-"+channel)
	if err := os.WriteFile(filepath.Join(second.home, filepath.FromSlash(movedArchive)), archive, 0600); err != nil {
		t.Fatal(err)
	}
	return second
}

func TestAdoptRestoresAnEncryptedBackupOnANewPC(t *testing.T) {
	_, archive, key := movedBackup(t)
	_, foreign, _ := movedBackup(t)
	second := freshPC(t, archive, "stable")
	runAdoptHelper(t, second, "adopt", "CH_ADOPT_KEY="+key)
	if err := os.WriteFile(filepath.Join(second.home, filepath.FromSlash(otherHomeArchive)), foreign, 0600); err != nil {
		t.Fatal(err)
	}
	runAdoptHelper(t, second, "import-foreign")
	runAdoptHelper(t, second, "import-and-restore")
	runAdoptHelper(t, second, "check-moved")
}

func TestAdoptedHomeNeedsTheDocumentKeys(t *testing.T) {
	_, archive, key := movedBackup(t)
	second := freshPC(t, archive, "stable")
	runAdoptHelper(t, second, "adopt", "CH_ADOPT_KEY="+key)
	runAdoptHelper(t, second, "restore-without-import", "CH_ADOPT_WANT=BACKUP_DOCUMENT_KEY_UNAVAILABLE")
}

func TestAdoptAfterAbandonedPreparation(t *testing.T) {
	_, archive, key := movedBackup(t)
	second := freshPC(t, archive, "stable")
	runAdoptHelper(t, second, "prepare-unused")
	before := snapshotPC(t, second)
	runAdoptHelper(t, second, "refuse-stable", "CH_ADOPT_KEY=AAAA", "CH_ADOPT_WANT=ENCRYPTION_RECOVERY_KEY_MALFORMED")
	if after := snapshotPC(t, second); !maps.Equal(before, after) {
		t.Fatal("refused recovery changed the prepared Home")
	}
	runAdoptHelper(t, second, "adopt", "CH_ADOPT_KEY="+key)
	runAdoptHelper(t, second, "import-and-restore")
	runAdoptHelper(t, second, "check-moved")
}

func TestAdoptFinishesAfterEveryCrash(t *testing.T) {
	_, archive, key := movedBackup(t)
	for _, stage := range []string{"after_adopt_slot", "after_adopt_marker", "after_adopt", "after_journal", "after_marker"} {
		t.Run(stage, func(t *testing.T) {
			second := freshPC(t, archive, "stable")
			runAdoptHelper(t, second, "crash-"+stage, "CH_ADOPT_KEY="+key)
			if stage == "after_journal" || stage == "after_marker" {
				// The migration is under way: startup recovery finishes it
				// through PC2's own slot, without the recovery key.
				runAdoptHelper(t, second, "recover")
			} else {
				runAdoptHelper(t, second, "adopt", "CH_ADOPT_KEY="+key)
			}
			runAdoptHelper(t, second, "import-and-restore")
			runAdoptHelper(t, second, "check-moved")
		})
	}
}

func TestAdoptRefusesBeforeChangingAnything(t *testing.T) {
	first, archive, key := movedBackup(t)
	other := newPC(t)
	runHelper(t, other.home, other.slots, "seed")
	otherKeyFile := filepath.Join(t.TempDir(), "other.txt")
	runAdoptHelper(t, other, "pc1-encrypt-and-back-up", "CH_ADOPT_KEYFILE="+otherKeyFile)
	otherKey, err := os.ReadFile(otherKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	plainBackups, err := filepath.Glob(filepath.Join(first.home, "backups", "pre-encryption-*.zip"))
	if err != nil || len(plainBackups) != 1 {
		t.Fatal(plainBackups, err)
	}
	plainArchive := onDiskT(t, first.home, "backups/"+filepath.Base(plainBackups[0]))
	malformed := strings.Repeat("AAAA-", 8) + "AAAA"
	cases := []struct {
		name, channel, code, key string
		archive                  []byte
		prepare                  string
	}{
		{"malformed-key", "stable", "ENCRYPTION_RECOVERY_KEY_MALFORMED", malformed, archive, ""},
		{"incorrect-key", "stable", "ENCRYPTION_RECOVERY_KEY_INCORRECT", string(otherKey), archive, ""},
		{"plain-archive", "stable", "ENCRYPTION_ARCHIVE_PLAIN", key, plainArchive, ""},
		{"other-channel", "dev", "ENCRYPTION_ADOPT_CHANNEL_MISMATCH", key, archive, ""},
		{"home-with-documents", "stable", "ENCRYPTION_ADOPT_HOME_NOT_FRESH", key, archive, "add-documents"},
		{"home-with-own-key", "stable", "ENCRYPTION_ADOPT_HOME_NOT_FRESH", key, archive, "add-own-key"},
		{"home-with-sealed-data", "stable", "ENCRYPTION_FILE_ALREADY_SEALED", key, archive, "prepare-with-sealed-data"},
		{"conflicting-slot", "stable", "ENCRYPTION_CREDENTIAL_CONFLICT", key, archive, "add-conflicting-slot"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			second := freshPC(t, c.archive, c.channel)
			if c.prepare != "" {
				runAdoptHelper(t, second, c.prepare)
			}
			before := snapshotPC(t, second)
			runAdoptHelper(t, second, "refuse-"+c.channel, "CH_ADOPT_KEY="+c.key, "CH_ADOPT_WANT="+c.code)
			if after := snapshotPC(t, second); !maps.Equal(before, after) {
				t.Fatalf("a refused adoption changed PC2:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func TestAdoptHelper(t *testing.T) {
	home, mode := os.Getenv("CH_ADOPT_HOME"), os.Getenv("CH_ADOPT_MODE")
	if home == "" || mode == "" {
		return
	}
	ctx := context.Background()
	slots, documents := fileSlots{os.Getenv("CH_ADOPT_SLOTS")}, fileSlots{os.Getenv("CH_ADOPT_DOCUMENTS")}
	channel := "stable"
	if strings.HasSuffix(mode, "-dev") {
		channel = "dev"
	}
	switch {
	case strings.HasPrefix(mode, "bootstrap-"):
		if _, p := datahome.Bootstrap(ctx, home, channel); p != nil {
			t.Fatal("bootstrap", p.Code, p.CauseCode)
		}
		// Startup also prepares an empty database schema.
		writeRaw(t, home, databasePath, nil)
		db, err := sqlitestore.OpenReadWriteExisting(ctx, filepath.Join(home, filepath.FromSlash(databasePath)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, "PRAGMA user_version=1; CREATE TABLE fixture(value TEXT)"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return
	case mode == "add-documents":
		writeRaw(t, home, documentKeyStatePath, []byte("{}"))
		return
	case mode == "add-own-key":
		writeRaw(t, home, runtimepaths.VaultKeyStateFile, []byte("{}"))
		return
	}
	if stage, ok := strings.CutPrefix(mode, "crash-"); ok {
		checkpoint = func(at string) {
			if at == stage {
				os.Exit(87)
			}
		}
		mode = "adopt"
	}
	root, e := runtimepaths.Open(home)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e := root.ClaimForProcess(); e != nil {
		t.Fatal(e)
	}
	request := Request{DataRoot: home, Channel: channel, ConfirmWritersStopped: true}
	manager, err := vaultkey.NewManager(channel, slots, nil)
	if err != nil {
		t.Fatal(err)
	}
	adopt := func() (Result, *Error) {
		return Adopt(ctx, AdoptRequest{Request: request, ArchiveRelativePath: movedArchive, RecoveryKey: os.Getenv("CH_ADOPT_KEY")}, manager, documents)
	}
	switch mode {
	case "prepare-unused", "prepare-with-sealed-data":
		prepared, p := Prepare(ctx, request, manager)
		if p != nil {
			t.Fatal("prepare", p)
		}
		prepared.RecoveryKey.Forget()
		if mode == "prepare-with-sealed-data" {
			info, p := plainHome(root, channel)
			if p != nil {
				t.Fatal(p)
			}
			state, _, p := readState(root, info)
			if p != nil {
				t.Fatal(p)
			}
			vault, err := manager.Unlock(state)
			if err != nil {
				t.Fatal(err)
			}
			defer vault.Forget()
			key, err := vault.Subkey(vaultkey.PurposeFiles)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(key)
			raw, err := sealedfile.Seal([]byte("synthetic existing data"), key, sealedfile.Context{DataHomeID: state.DataHomeID, KeyID: state.KeyID})
			if err != nil {
				t.Fatal(err)
			}
			writeRaw(t, home, "jobs/protected.txt", raw)
		}
	case "pc1-encrypt-and-back-up":
		prepared, p := Prepare(ctx, request, manager)
		if p != nil {
			t.Fatal("prepare", p)
		}
		text := prepared.RecoveryKey.Text()
		prepared.RecoveryKey.Forget()
		if err := os.WriteFile(os.Getenv("CH_ADOPT_KEYFILE"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, p := Migrate(ctx, MigrateRequest{Request: request, RecoveryKeySavedFor: prepared.KeyID}, manager.Unlock, documentKeys{t}); p != nil {
			t.Fatal("migrate", p)
		}
		unlocked, q := homevault.Unlock(home, channel, func() (vaultkey.Backend, error) { return slots, nil })
		if q != nil {
			t.Fatal(q)
		}
		defer unlocked.Lock()
		vault, r := homebackup.NewVault(unlocked.Vault())
		if r != nil {
			t.Fatal(r)
		}
		defer vault.Forget()
		if _, r := homebackup.CreateOwned(ctx, homebackup.CreateRequest{DataRoot: home, Channel: channel, ArchiveRelativePath: movedArchive, ConfirmWritersStopped: true, Vault: vault}, documentKeys{t}); r != nil {
			t.Fatal("backup", r)
		}
	case "add-conflicting-slot":
		state := archiveKeyState(t, ctx, root)
		if err := slots.Write(slotTarget(state), bytes.Repeat([]byte{9}, 32)); err != nil {
			t.Fatal(err)
		}
	case "adopt":
		if _, p := adopt(); p != nil {
			t.Fatal("adopt", p)
		}
	case "refuse-stable", "refuse-dev":
		if _, p := adopt(); p == nil || p.Code != os.Getenv("CH_ADOPT_WANT") {
			t.Fatalf("want %s, got %v", os.Getenv("CH_ADOPT_WANT"), p)
		}
	case "recover":
		if _, p := recoverPendingWith(t, ctx, home, request, manager, slots); p != nil {
			t.Fatal("recover", p)
		}
	case "import-and-restore":
		// The maintenance process unlocks the Home before every command.
		unlocked, q := homevault.Unlock(home, channel, func() (vaultkey.Backend, error) { return slots, nil })
		if q != nil {
			t.Fatal(q)
		}
		defer unlocked.Lock()
		vault, r := homebackup.NewVault(unlocked.Vault())
		if r != nil {
			t.Fatal(r)
		}
		defer vault.Forget()
		imported, p := ImportDocumentKeys(ctx, ImportRequest{Request: request, ArchiveRelativePath: movedArchive}, vault, documents)
		if p != nil || imported != 1 {
			t.Fatal("import", imported, p)
		}
		// Importing again stores nothing and changes nothing.
		if again, p := ImportDocumentKeys(ctx, ImportRequest{Request: request, ArchiveRelativePath: movedArchive}, vault, documents); p != nil || again != 0 {
			t.Fatal("import again", again, p)
		}
		if _, r := homebackup.RestoreOwned(ctx, homebackup.RestoreRequest{DataRoot: home, Channel: channel, ArchiveRelativePath: movedArchive, ConfirmWritersStopped: true, Vault: vault}, documents); r != nil {
			t.Fatal("restore", r)
		}
	case "restore-without-import", "import-foreign":
		unlocked, q := homevault.Unlock(home, channel, func() (vaultkey.Backend, error) { return slots, nil })
		if q != nil {
			t.Fatal(q)
		}
		defer unlocked.Lock()
		vault, r := homebackup.NewVault(unlocked.Vault())
		if r != nil {
			t.Fatal(r)
		}
		defer vault.Forget()
		if mode == "import-foreign" {
			// A backup of another Home does not authenticate under this one.
			if _, p := ImportDocumentKeys(ctx, ImportRequest{Request: request, ArchiveRelativePath: otherHomeArchive}, vault, documents); p == nil || p.Code != "ENCRYPTION_ARCHIVE_MISMATCH" {
				t.Fatal("foreign backup imported", p)
			}
			return
		}
		// Without the document keys the restore cannot open documents/.
		if _, r := homebackup.RestoreOwned(ctx, homebackup.RestoreRequest{DataRoot: home, Channel: channel, ArchiveRelativePath: movedArchive, ConfirmWritersStopped: true, Vault: vault}, documents); r == nil || r.Code != os.Getenv("CH_ADOPT_WANT") {
			t.Fatalf("restore without the document keys: %v", r)
		}
	case "check-moved":
		checkMoved(t, ctx, home, slots, documents)
	default:
		t.Fatal("unknown mode", mode)
	}
}

// archiveKeyState reads the moved archive's key state as a new PC would.
func archiveKeyState(t *testing.T, ctx context.Context, root *runtimepaths.Root) vaultkey.State {
	t.Helper()
	archived, q := homebackup.ReadEncryptedArchive(ctx, root, movedArchive)
	if q != nil {
		t.Fatal(q)
	}
	return archived.KeyState
}

func recoverPendingWith(t *testing.T, ctx context.Context, home string, request Request, manager *vaultkey.Manager, slots fileSlots) (Result, *Error) {
	t.Helper()
	info, p := datahome.ParseMarker(onDiskT(t, home, datahome.MarkerPath))
	if p != nil {
		t.Fatal(p)
	}
	if info.FormatVersion != datahome.EncryptedFormatVersion {
		return Recover(ctx, RecoverRequest{Request: request}, manager.Unlock)
	}
	unlocked, q := homevault.Unlock(home, request.Channel, func() (vaultkey.Backend, error) { return slots, nil })
	if q != nil {
		t.Fatal(q)
	}
	defer unlocked.Lock()
	return Recover(ctx, RecoverRequest{Request: request}, nil)
}

// checkMoved reads PC1's whole Home back on PC2, with PC2's stores alone.
func checkMoved(t *testing.T, ctx context.Context, home string, slots, documents fileSlots) {
	t.Helper()
	info, p := datahome.ParseMarker(onDiskT(t, home, datahome.MarkerPath))
	if p != nil || info.DataHomeID != testHomeID || info.FormatVersion != datahome.EncryptedFormatVersion {
		t.Fatal("PC2 is not PC1's Home, encrypted", info, p)
	}
	unlocked, q := homevault.Unlock(home, "stable", func() (vaultkey.Backend, error) { return slots, nil })
	if q != nil || unlocked == nil {
		t.Fatal("unlock on PC2", q)
	}
	defer unlocked.Lock()
	root, e := runtimepaths.Open(home)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	for name, content := range fixtureSealed {
		if strings.HasPrefix(name, "session/") {
			// Backups do not carry session state.
			continue
		}
		if raw := onDiskT(t, home, name); !sealedfile.IsSealed(raw) || bytes.Contains(raw, []byte(content)) {
			t.Fatalf("%s is not sealed on PC2's disk", name)
		}
		plain, _, e := root.ReadObjectFile(name, runtimepaths.MaxObjectReadBytes)
		if e != nil || string(plain) != content {
			t.Fatalf("%s on PC2: %q %v", name, plain, e)
		}
	}
	if raw := onDiskT(t, home, databasePath); bytes.HasPrefix(raw, []byte(plainHeader)) || bytes.Contains(raw, []byte("synthetic database row")) {
		t.Fatal("database is plain on PC2's disk")
	}
	db, err := sqlitestore.OpenReadOnly(ctx, filepath.Join(home, filepath.FromSlash(databasePath)))
	if err != nil {
		t.Fatal(err)
	}
	var row string
	err = db.QueryRowContext(ctx, "SELECT value FROM fixture").Scan(&row)
	if closeErr := db.Close(); err != nil || closeErr != nil || row != "synthetic database row" {
		t.Fatal("database on PC2", row, err, closeErr)
	}
	manager, err := keys.NewManager("stable", documents, nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := manager.LoadKey(testHomeID, documentKeyID)
	if err != nil || !bytes.Equal(key, documentKey) {
		t.Fatal("document key not on PC2", err)
	}
	blob := onDiskT(t, home, "documents/files/"+documentID+".chdoc")
	opened, err := envelope.Decrypt(blob, key, envelope.Context{DataHomeID: testHomeID, KeyID: documentKeyID, Purpose: "blob", ObjectID: documentID})
	if err != nil || string(opened.Plaintext) != documentPlain {
		t.Fatal("stored document on PC2", err)
	}
}

// snapshotPC records every file of a PC's Home and stores, by digest.
func snapshotPC(t *testing.T, p pc) map[string]string {
	t.Helper()
	out := map[string]string{}
	for label, dir := range map[string]string{"home": p.home, "slots": p.slots, "documents": p.documents} {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			relative, _ := filepath.Rel(dir, path)
			sum := sha256.Sum256(raw)
			out[label+"/"+filepath.ToSlash(relative)] = hex.EncodeToString(sum[:8])
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func onDiskT(t *testing.T, home, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
