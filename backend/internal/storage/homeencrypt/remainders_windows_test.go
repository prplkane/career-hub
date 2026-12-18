//go:build windows

package homeencrypt

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"careerhub.local/backend/internal/storage/datahome"
	"careerhub.local/backend/internal/storage/homebackup"
	"careerhub.local/backend/internal/storage/homevault"
	"careerhub.local/backend/internal/storage/vaultkey"
)

const (
	encryptedArchive = "backups/after-encryption.zip"
	// foreignArchive claims encryption this Home's vault cannot authenticate.
	foreignArchive = "backups/foreign.zip"
	plainArchive   = "backups/plain.zip"
)

// Fixture remainders as the owner is shown them, by kind.
var fixtureRemainderItems = map[string]string{
	"backups/old.zip":                                   RemainderUnrecognisedArchive,
	"backups/restore-recovery/restore_0123":             RemainderRestoreCopy,
	".career_hub_staging/backups/0123":                  RemainderStaging,
	".career_hub_staging/restores/orphan":               RemainderStaging,
	"backups/document-encryption-migration/sec240_0123": RemainderDocumentCopy,
}

func TestRemaindersAreRemovedOnlyAsConfirmed(t *testing.T) {
	home, slots := newFixture(t, "seed")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "migrate")
	runHelper(t, home, slots, "remainders-before-backup")
	runHelper(t, home, slots, "backup-roundtrip")
	runHelper(t, home, slots, "remainders-damaged-backup")
	runHelper(t, home, slots, "remainders-remove")
}

// A restore made before encryption, through the backup code itself, leaves a
// folder that is listed and removed whole.
func TestRemaindersIncludeAPlainRestore(t *testing.T) {
	home, slots := newFixture(t, "seed")
	runHelper(t, home, slots, "plain-restore")
	runHelper(t, home, slots, "prepare")
	runHelper(t, home, slots, "migrate-only")
	runHelper(t, home, slots, "backup-roundtrip")
	runHelper(t, home, slots, "remainders-plain-restore")
}

// plainRestore backs up the plain Home and restores it, as the owner may have
// done before encryption.
func plainRestore(t *testing.T, ctx context.Context, home string) {
	t.Helper()
	if _, q := homebackup.CreateOwned(ctx, homebackup.CreateRequest{DataRoot: home, Channel: "stable", ArchiveRelativePath: plainArchive, ConfirmWritersStopped: true}, documentKeys{t}); q != nil {
		t.Fatal("plain backup", q)
	}
	if _, q := homebackup.RestoreOwned(ctx, homebackup.RestoreRequest{DataRoot: home, Channel: "stable", ArchiveRelativePath: plainArchive, ConfirmWritersStopped: true}, documentKeys{t}); q != nil {
		t.Fatal("plain restore", q)
	}
}

// remainderStep runs one remainder step in the helper process, with the Home
// unlocked as the maintenance process would have it.
func remainderStep(t *testing.T, ctx context.Context, home string, slots fileSlots, request Request, mode string) {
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
	if _, p := ListRemainders(ctx, request, nil); p == nil || p.Code != "ENCRYPTION_VAULT_UNAVAILABLE" {
		t.Fatal("listed without the vault", p)
	}
	switch mode {
	case "remainders-before-backup":
		// A partial encrypted export is not the fresh full backup the owner
		// is promised before anything is deleted.
		if _, q := homebackup.CreateOwned(ctx, homebackup.CreateRequest{DataRoot: home, Channel: "stable", ArchiveRelativePath: "backups/jobs-only.zip", IncludeRoots: []string{"jobs"}, ConfirmWritersStopped: true, Vault: vault}, documentKeys{t}); q != nil {
			t.Fatal("partial encrypted export", q)
		}
		listing := wantListing(t, ctx, request, vault, false, nil)
		if len(listing.EncryptedBackups) != 0 {
			t.Fatal("a partial export counted as a full backup", listing.EncryptedBackups)
		}
		wantNoRemoval(t, ctx, home, request, vault, listing)
	case "remainders-damaged-backup":
		// The only full encrypted backup still authenticates, but one of its
		// files was damaged: it does not count.
		original := onDisk(t, home, encryptedArchive)
		rewriteArchive(t, home, encryptedArchive, encryptedArchive, func(name string, content []byte) []byte {
			if name == "jobs/a.txt" {
				content[len(content)-1] ^= 1
			}
			return content
		})
		listing := wantListing(t, ctx, request, vault, false, nil)
		if !slices.Equal(listing.EncryptedBackups, []string{encryptedArchive}) {
			t.Fatal("damaged backup no longer authenticates", listing.EncryptedBackups)
		}
		wantNoRemoval(t, ctx, home, request, vault, listing)
		writeRaw(t, home, encryptedArchive, original)
	case "remainders-remove":
		rewriteArchive(t, home, encryptedArchive, foreignArchive, func(name string, content []byte) []byte {
			if name == homebackup.MACName {
				content[0] = map[bool]byte{true: '1', false: '0'}[content[0] == '0']
			}
			return content
		})
		listing := wantListing(t, ctx, request, vault, false, map[string]string{foreignArchive: RemainderUnrecognisedArchive})
		if !slices.Equal(listing.EncryptedBackups, []string{encryptedArchive}) {
			t.Fatal("encrypted backups", listing.EncryptedBackups)
		}
		// The restore made after encryption kept ciphertext: it is not listed.
		wantRestoreFolders(t, home, 2)
		remove := removals(listing.Remainders)
		stale, unknown := "", strings.Repeat("0", 64)
		for _, item := range listing.Remainders {
			if item.Path == "backups/old.zip" {
				stale = item.Fingerprint
			}
		}
		if stale == "" {
			t.Fatal("old.zip not listed", listing.Remainders)
		}
		for _, bad := range [][]Removal{{{Fingerprint: "backups/old.zip"}}, {{Fingerprint: stale}, {Fingerprint: stale}}, {}} {
			if _, p := RemoveRemainders(ctx, RemoveRequest{Request: request, Remove: bad}, vault); p == nil || p.Code != "ENCRYPTION_REQUEST_INVALID" {
				t.Fatal("malformed removal", bad, p)
			}
		}
		// Replacing old.zip with different bytes of the same size must
		// invalidate the confirmation even when modification time is preserved.
		oldPath := filepath.Join(home, "backups", "old.zip")
		info, err := os.Stat(oldPath)
		if err != nil {
			t.Fatal(err)
		}
		changed := onDisk(t, home, "backups/old.zip")
		changed[0] ^= 1
		writeRaw(t, home, "backups/old.zip", changed)
		if err := os.Chtimes(oldPath, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		remove = append(remove, Removal{Fingerprint: unknown})
		result, p := RemoveRemainders(ctx, RemoveRequest{Request: request, Remove: remove}, vault)
		if p != nil {
			t.Fatal("remove", p)
		}
		if len(result.Outcomes) != len(remove) {
			t.Fatal("outcomes", result.Outcomes)
		}
		for i, outcome := range result.Outcomes {
			want, path := "", listing.Remainders[min(i, len(listing.Remainders)-1)].Path
			switch outcome.Fingerprint {
			case stale, unknown:
				want, path = "REMAINDER_NOT_OFFERED", ""
			}
			if outcome.Fingerprint != remove[i].Fingerprint || outcome.Code != want || outcome.Path != path {
				t.Fatalf("%s: %q at %q, want %q at %q", outcome.Fingerprint, outcome.Code, outcome.Path, want, path)
			}
		}
		if len(result.Remaining.Remainders) != 1 || result.Remaining.Remainders[0].Path != "backups/old.zip" {
			t.Fatal("remaining", result.Remaining.Remainders)
		}
		for name := range fixtureRemainders {
			if name == "backups/old.zip" {
				wantFile(t, home, name)
			} else {
				wantNoFile(t, home, name)
			}
		}
		for item := range fixtureRemainderItems {
			if item != "backups/old.zip" {
				if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(item))); !os.IsNotExist(err) {
					t.Fatal("folder kept", item, err)
				}
			}
		}
		wantNoFile(t, home, foreignArchive)
		if backups, _ := filepath.Glob(filepath.Join(home, "backups", "pre-encryption-*.zip")); len(backups) != 0 {
			t.Fatal("pre-migration backup kept", backups)
		}
		wantRestoreFolders(t, home, 1)
		wantFile(t, home, "backups/jobs-only.zip")
		wantUsable(t, ctx, home, vault)
	case "remainders-plain-restore":
		restores := wantRestoreFolders(t, home, 3)
		listing, p := ListRemainders(ctx, request, vault)
		if p != nil {
			t.Fatal("list", p)
		}
		kinds := map[string]string{}
		for _, item := range listing.Remainders {
			kinds[item.Path] = item.Kind
		}
		if kinds[plainArchive] != RemainderArchive || len(kinds) != len(fixtureRemainderItems)+3 {
			t.Fatal("listing", listing.Remainders)
		}
		listed := 0
		for _, folder := range restores {
			if kinds[folder] == RemainderRestoreCopy {
				listed++
			}
		}
		// The fixture's folder and the real plain restore's, not the
		// encrypted restore's.
		if listed != 2 {
			t.Fatal("restore folders listed", restores, listing.Remainders)
		}
		result, p := RemoveRemainders(ctx, RemoveRequest{Request: request, Remove: removals(listing.Remainders)}, vault)
		if p != nil {
			t.Fatal("remove", p)
		}
		for _, outcome := range result.Outcomes {
			if outcome.Code != "" {
				t.Fatal("not removed", outcome)
			}
		}
		if len(result.Remaining.Remainders) != 0 {
			t.Fatal("remaining", result.Remaining.Remainders)
		}
		wantRestoreFolders(t, home, 1)
		wantUsable(t, ctx, home, vault)
	case "remainders-older-log":
		wantListing(t, ctx, request, vault, true, nil)
	default:
		t.Fatal("unknown remainder mode", mode)
	}
}

// wantListing lists the Home and checks the migration fixture's remainders,
// plus extra ones by kind.
func wantListing(t *testing.T, ctx context.Context, request Request, vault *homebackup.Vault, olderLog bool, extra map[string]string) Listing {
	t.Helper()
	listing, p := ListRemainders(ctx, request, vault)
	if p != nil {
		t.Fatal("list", p)
	}
	want := map[string]string{}
	for path, kind := range fixtureRemainderItems {
		want[path] = kind
	}
	for path, kind := range extra {
		want[path] = kind
	}
	archives := 0
	for _, item := range listing.Remainders {
		if item.Files == 0 || item.Bytes == 0 || len(item.Fingerprint) != 64 {
			t.Fatal("remainder facts", item)
		}
		if strings.HasPrefix(item.Path, "backups/pre-encryption-") {
			archives++
			if item.Kind != RemainderArchive || item.OlderLogLines != olderLog {
				t.Fatal("pre-migration backup", item)
			}
			continue
		}
		if want[item.Path] != item.Kind {
			t.Fatalf("%s listed as %q", item.Path, item.Kind)
		}
	}
	if archives != 1 || len(listing.Remainders) != len(want)+1 {
		t.Fatal("listing", listing.Remainders)
	}
	return listing
}

// wantNoRemoval checks that nothing is deleted without a verified full
// encrypted backup.
func wantNoRemoval(t *testing.T, ctx context.Context, home string, request Request, vault *homebackup.Vault, listing Listing) {
	t.Helper()
	result, p := RemoveRemainders(ctx, RemoveRequest{Request: request, Remove: removals(listing.Remainders)}, vault)
	if p == nil || p.Code != "ENCRYPTION_NO_ENCRYPTED_BACKUP" || len(result.Outcomes) != 0 {
		t.Fatal("removed without a verified encrypted backup", result, p)
	}
	for name := range fixtureRemainders {
		wantFile(t, home, name)
	}
}

// wantUsable checks that the Home is still admitted and restores from its
// encrypted backup.
func wantUsable(t *testing.T, ctx context.Context, home string, vault *homebackup.Vault) {
	t.Helper()
	if info, p := datahome.Inspect(home, nil); p != nil || info.FormatVersion != datahome.EncryptedFormatVersion {
		t.Fatal("Home after removal", p)
	}
	if _, q := homebackup.RestoreOwned(ctx, homebackup.RestoreRequest{DataRoot: home, Channel: "stable", ArchiveRelativePath: encryptedArchive, ConfirmWritersStopped: true, Vault: vault}, documentKeys{t}); q != nil {
		t.Fatal("restore after removal", q)
	}
}

func wantRestoreFolders(t *testing.T, home string, count int) []string {
	t.Helper()
	folders, err := filepath.Glob(filepath.Join(home, "backups", "restore-recovery", "restore_*"))
	if err != nil || len(folders) != count {
		t.Fatal("restore folders", folders, err)
	}
	out := []string{}
	for _, folder := range folders {
		out = append(out, "backups/restore-recovery/"+filepath.Base(folder))
	}
	return out
}

// rewriteArchive writes a copy of the archive at from to to, every entry's
// content passed through change. The ZIP itself stays well formed.
func rewriteArchive(t *testing.T, home, from, to string, change func(name string, content []byte) []byte) {
	t.Helper()
	raw := onDisk(t, home, from)
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, file := range reader.File {
		entry, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(entry)
		if err != nil || entry.Close() != nil {
			t.Fatal(err)
		}
		header := file.FileHeader
		target, err := writer.CreateHeader(&header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := target.Write(change(file.Name, content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	writeRaw(t, home, to, out.Bytes())
}

func removals(items []Remainder) []Removal {
	out := []Removal{}
	for _, item := range items {
		out = append(out, Removal{Fingerprint: item.Fingerprint})
	}
	return out
}
