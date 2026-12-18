//go:build windows

package runtimepaths

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"careerhub.local/backend/internal/storage/sealedfile"
)

// sealedHome enables sealing for a fresh Data Home for the rest of the test.
// Sealing is process-wide, so these tests must not run in parallel.
func sealedHome(t *testing.T, mode SealingMode) string {
	t.Helper()
	home := t.TempDir()
	disable, e := EnableSealing(home, testSealKey, testSealContext, mode)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(disable)
	return home
}

func openRoot(t *testing.T, path string) *Root {
	t.Helper()
	root, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func create(t *testing.T, root *Root, relative, content string) {
	t.Helper()
	if _, e := root.CreateFile(relative, []byte(content)); e != nil {
		t.Fatalf("create %s: %v", relative, e)
	}
}

func onDisk(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func wantSealed(t *testing.T, path, plaintext string) {
	t.Helper()
	raw := onDisk(t, path)
	if !sealedfile.IsSealed(raw) || len(raw) != len(plaintext)+sealedfile.Overhead {
		t.Fatalf("%s is not sealed (%d bytes)", path, len(raw))
	}
	if len(plaintext) >= 16 && bytes.Contains(raw, []byte(plaintext)) {
		t.Fatalf("%s holds its plaintext", path)
	}
	plain, err := sealedfile.Open(raw, testSealKey, testSealContext)
	if err != nil || string(plain) != plaintext {
		t.Fatalf("%s: %q %v", path, plain, err)
	}
}

func wantPlain(t *testing.T, path, plaintext string) {
	t.Helper()
	if raw := onDisk(t, path); string(raw) != plaintext {
		t.Fatalf("%s changed on disk: %q", path, raw)
	}
}

func wantCode(t *testing.T, e *Error, code string) {
	t.Helper()
	if e == nil || e.Code != code {
		t.Fatalf("want %s, got %v", code, e)
	}
}

func TestSealingSealsHomeFilesAndKeepsThePlainSet(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	root := openRoot(t, home)
	for _, dir := range []string{"documents", "database", "career_vault/notes"} {
		if _, e := root.EnsureDirectory(dir); e != nil {
			t.Fatal(e)
		}
	}
	create(t, root, "profile.yaml", "name: private\n")
	create(t, root, "career_vault/notes/a.md", "career note")
	create(t, root, "empty.yaml", "")
	create(t, root, MarkerFile, `{"marker":1}`)
	create(t, root, VaultKeyStateFile, `{"version":1}`)
	create(t, root, "documents/ledger.chdoc", "already encrypted")
	create(t, root, "documents/blob", "unmanaged document content")
	create(t, root, "database/career_hub.sqlite3-journal", "journal")
	wantSealed(t, filepath.Join(home, "profile.yaml"), "name: private\n")
	wantSealed(t, filepath.Join(home, "career_vault", "notes", "a.md"), "career note")
	wantSealed(t, filepath.Join(home, "empty.yaml"), "")
	wantPlain(t, filepath.Join(home, MarkerFile), `{"marker":1}`)
	wantPlain(t, filepath.Join(home, VaultKeyStateFile), `{"version":1}`)
	wantPlain(t, filepath.Join(home, "documents", "ledger.chdoc"), "already encrypted")
	wantSealed(t, filepath.Join(home, "documents", "blob"), "unmanaged document content")
	wantPlain(t, filepath.Join(home, "database", "career_hub.sqlite3-journal"), "journal")

	for relative, want := range map[string]string{"profile.yaml": "name: private\n", "career_vault/notes/a.md": "career note", "empty.yaml": "", MarkerFile: `{"marker":1}`} {
		got, present, e := root.ReadFile(relative, 64)
		if e != nil || !present || string(got) != want {
			t.Fatalf("read %s: %q %v %v", relative, got, present, e)
		}
	}
	got, _, e := root.ReadSingleLinkFile("profile.yaml", 64)
	if e != nil || string(got) != "name: private\n" {
		t.Fatalf("single-link read %q %v", got, e)
	}
	// The caller's limit applies to the plaintext.
	if got, _, e := root.ReadFile("profile.yaml", int64(len("name: private\n"))); e != nil || len(got) != len("name: private\n") {
		t.Fatalf("exact limit %v", e)
	}
	_, _, e = root.ReadFile("profile.yaml", int64(len("name: private\n"))-1)
	wantCode(t, e, "FILE_SIZE_LIMIT")
}

func TestSealingFollowsSubRootsInsideTheHomeOnly(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	for _, dir := range []string{"documents", "areas/intake"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	create(t, openRoot(t, filepath.Join(home, "areas", "intake")), "run.yaml", "inside")
	wantSealed(t, filepath.Join(home, "areas", "intake", "run.yaml"), "inside")
	documents := openRoot(t, filepath.Join(home, "documents"))
	create(t, documents, "ledger.chdoc", "document envelope")
	wantPlain(t, filepath.Join(home, "documents", "ledger.chdoc"), "document envelope")
	create(t, documents, "blob", "unmanaged document content")
	wantSealed(t, filepath.Join(home, "documents", "blob"), "unmanaged document content")
	// A same-named marker below the Home root is ordinary content.
	create(t, openRoot(t, filepath.Join(home, "areas")), MarkerFile, "nested")
	wantSealed(t, filepath.Join(home, "areas", MarkerFile), "nested")
	outside := t.TempDir()
	create(t, openRoot(t, outside), "profile.yaml", "outside")
	wantPlain(t, filepath.Join(outside, "profile.yaml"), "outside")
}

func TestSealingReplaceAndRemoveCompareThePlaintext(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	root := openRoot(t, home)
	create(t, root, "profile.yaml", "v1")
	path := filepath.Join(home, "profile.yaml")
	before := onDisk(t, path)
	committed, e := root.ReplaceFile("profile.yaml", []byte("other"), []byte("v2"))
	if committed {
		t.Fatal("conflicting replace committed")
	}
	wantCode(t, e, "FILE_CONFLICT")
	if !bytes.Equal(onDisk(t, path), before) {
		t.Fatal("refused replace changed the file")
	}
	if _, e = root.ReplaceFile("profile.yaml", before, []byte("v2")); e == nil {
		t.Fatal("expected bytes compared against the sealed form")
	}
	if committed, e = root.ReplaceFile("profile.yaml", []byte("v1"), []byte("v2")); !committed || e != nil {
		t.Fatalf("replace %v %v", committed, e)
	}
	wantSealed(t, path, "v2")
	if removed, e := root.RemoveFile("profile.yaml", []byte("v1")); removed || e == nil || e.Code != "FILE_CONFLICT" {
		t.Fatalf("stale remove %v %v", removed, e)
	}
	if removed, e := root.RemoveFile("profile.yaml", []byte("v2")); !removed || e != nil {
		t.Fatalf("remove %v %v", removed, e)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file remains")
	}
}

func TestSealingFailsClosed(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	root := openRoot(t, home)
	if err := os.WriteFile(filepath.Join(home, "plain.yaml"), []byte("plaintext"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, e := root.ReadFile("plain.yaml", 64)
	wantCode(t, e, "FILE_NOT_SEALED")
	_, e = root.ReplaceFile("plain.yaml", []byte("plaintext"), []byte("x"))
	wantCode(t, e, "FILE_NOT_SEALED")
	wantPlain(t, filepath.Join(home, "plain.yaml"), "plaintext")

	create(t, root, "profile.yaml", "sealed content")
	path := filepath.Join(home, "profile.yaml")
	raw := onDisk(t, path)
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, e = root.ReadFile("profile.yaml", 64)
	wantCode(t, e, "FILE_SEAL_INVALID")

	other := testSealContext
	other.DataHomeID = "dh_ffeeddccbbaa99887766554433221100"
	foreign, err := sealedfile.Seal([]byte("other home"), testSealKey, other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "foreign.yaml"), foreign, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, e = root.ReadFile("foreign.yaml", 64)
	wantCode(t, e, "FILE_SEAL_INVALID")
}

func TestSealingAcceptModeReadsPlaintextAndSealsWrites(t *testing.T) {
	home := sealedHome(t, SealingAcceptPlaintext)
	root := openRoot(t, home)
	legacy := string(bytes.Repeat([]byte("legacy line\n"), 20)) // longer than the overhead
	if err := os.WriteFile(filepath.Join(home, "legacy.yaml"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	got, _, e := root.ReadFile("legacy.yaml", MaxReadBytes)
	if e != nil || string(got) != legacy {
		t.Fatalf("legacy read %v", e)
	}
	metadata, e := root.ListFileMetadata()
	if e != nil || len(metadata) != 1 || metadata[0].Size != int64(len(legacy)) {
		t.Fatalf("legacy size %+v %v", metadata, e)
	}
	if window, size, _, e := root.ReadSingleLinkWindow("legacy.yaml", 12, 6); e != nil || string(window) != "legacy" || size != int64(len(legacy)) {
		t.Fatalf("legacy window %q %d %v", window, size, e)
	}
	// A plaintext file keeps the caller's ceiling; the sealing overhead is not
	// added to it.
	_, _, _, e = root.readSingleLinkWindowWithMax("legacy.yaml", 0, 8, int64(len(legacy))-1, windowOperations{})
	wantCode(t, e, "FILE_SIZE_LIMIT")
	if committed, e := root.ReplaceFile("legacy.yaml", []byte(legacy), []byte("migrated")); !committed || e != nil {
		t.Fatalf("migrate %v %v", committed, e)
	}
	wantSealed(t, filepath.Join(home, "legacy.yaml"), "migrated")
	if got, _, e = root.ReadFile("legacy.yaml", 64); e != nil || string(got) != "migrated" {
		t.Fatalf("migrated read %q %v", got, e)
	}
}

func TestSealingWindowsAndSizesUsePlaintext(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	root := openRoot(t, home)
	if _, e := root.EnsureDirectory("logs"); e != nil {
		t.Fatal(e)
	}
	create(t, root, "logs/events.jsonl", "alpha\nbeta\n")
	for _, tc := range []struct {
		offset, limit int64
		want          string
	}{{0, 3, "alp"}, {3, 6, "ha\nbet"}, {9, 8, "a\n"}, {11, 8, ""}} {
		got, size, present, e := root.ReadSingleLinkWindow("logs/events.jsonl", tc.offset, tc.limit)
		if e != nil || !present || size != 11 || string(got) != tc.want {
			t.Fatalf("window %d/%d: %q %d %v", tc.offset, tc.limit, got, size, e)
		}
	}
	_, _, _, e := root.ReadSingleLinkWindow("logs/events.jsonl", 12, 8)
	wantCode(t, e, "READ_OFFSET_INVALID")
	if got, size, _, e := root.ReadSingleLinkLegacyLogWindow("logs/events.jsonl", 6, 8); e != nil || size != 11 || string(got) != "beta\n" {
		t.Fatalf("legacy window %q %d %v", got, size, e)
	}

	entries, e := openRoot(t, filepath.Join(home, "logs")).ListFileMetadata()
	if e != nil || len(entries) != 1 || entries[0].Name != "events.jsonl" || entries[0].Size != 11 {
		t.Fatalf("sub-root metadata %+v %v", entries, e)
	}
	nested, present, e := root.ListDirectoryFileMetadata("logs")
	if e != nil || !present || len(nested) != 1 || nested[0].Size != 11 {
		t.Fatalf("nested metadata %+v %v", nested, e)
	}
}

func TestSealingCoversObservedRunReports(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	if err := os.MkdirAll(filepath.Join(home, "intake_runs", "run"), 0700); err != nil {
		t.Fatal(err)
	}
	runs := openRoot(t, filepath.Join(home, "intake_runs"))
	create(t, runs, "run/extracted.yaml", "title: role\n")
	wantSealed(t, filepath.Join(home, "intake_runs", "run", "extracted.yaml"), "title: role\n")
	observed, e := runs.ObserveRunDirectories()
	if e != nil {
		t.Fatal(e)
	}
	metadata, e := observed.ChildMetadata("run", "extracted.yaml")
	if e != nil || !metadata.Present || metadata.Size != int64(len("title: role\n")) {
		t.Fatalf("metadata %+v %v", metadata, e)
	}
	file, e := observed.ReadChildFile("run", "extracted.yaml", int64(len("title: role\n")))
	if e != nil || !file.Present || string(file.Content) != "title: role\n" {
		t.Fatalf("read %+v %v", file, e)
	}
	_, e = observed.ReadChildFile("run", "extracted.yaml", 3)
	wantCode(t, e, "FILE_SIZE_LIMIT")
	if e := observed.Recheck(); e != nil {
		t.Fatal(e)
	}
}

func TestSealingDisableClearsTheKey(t *testing.T) {
	home := t.TempDir()
	disable, e := EnableSealing(home, testSealKey, testSealContext, SealingRequireSealed)
	if e != nil {
		t.Fatal(e)
	}
	defer disable()
	if again, e := EnableSealing(t.TempDir(), testSealKey, testSealContext, SealingRequireSealed); e == nil || e.Code != "SEALING_ACTIVE" {
		if again != nil {
			again()
		}
		t.Fatalf("second Home sealed: %v", e)
	}
	root := openRoot(t, home)
	create(t, root, "profile.yaml", "private")
	disable()
	_, _, e = root.ReadFile("profile.yaml", 64)
	wantCode(t, e, "SEALING_KEY_UNAVAILABLE")
	_, e = root.CreateFile("other.yaml", []byte("x"))
	wantCode(t, e, "SEALING_KEY_UNAVAILABLE")
	if _, err := os.Stat(filepath.Join(home, "other.yaml")); !os.IsNotExist(err) {
		t.Fatal("write went ahead without the key")
	}
	// A Root opened after disable is not sealed; sealed bytes stay sealed.
	raw, _, e := openRoot(t, home).ReadFile("profile.yaml", 1024)
	if e != nil || !sealedfile.IsSealed(raw) {
		t.Fatalf("post-disable read %v", e)
	}
	// Sealing can be enabled again for another Home.
	next, e := EnableSealing(t.TempDir(), testSealKey, testSealContext, SealingRequireSealed)
	if e != nil {
		t.Fatal(e)
	}
	next()
}
