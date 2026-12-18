//go:build windows

package runtimepaths

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func digestOf(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func TestReplaceObjectFileGoesAboveTheReadCeiling(t *testing.T) {
	dir := testHome(t)
	large := strings.Repeat("a", int(MaxReadBytes)+1)
	put(t, dir, "catalog/large.txt", large)
	root := opened(t, dir)
	if _, e := root.ReplaceFile("catalog/large.txt", []byte(large), []byte("b")); e == nil || e.Code != "WRITE_LIMIT_INVALID" {
		t.Fatal("ReplaceFile passed its ceiling", e)
	}
	replacement := []byte(strings.Repeat("c", int(MaxReadBytes)+2))
	if committed, e := root.ReplaceObjectFile("catalog/large.txt", []byte(large), replacement); !committed || e != nil {
		t.Fatal(committed, e)
	}
	if !bytes.Equal(onDisk(t, filepath.Join(dir, "catalog", "large.txt")), replacement) {
		t.Fatal("object replacement not written")
	}
	if _, e := root.ReplaceObjectFile("catalog/large.txt", replacement, make([]byte, MaxObjectReadBytes+1)); e == nil || e.Code != "WRITE_LIMIT_INVALID" {
		t.Fatal("ReplaceObjectFile passed its ceiling", e)
	}
}

func TestReplaceLargeFileComparesSizeAndDigest(t *testing.T) {
	dir := testHome(t)
	original := []byte(strings.Repeat("line\n", 1000))
	put(t, dir, "logs/intake.jsonl", string(original))
	root := opened(t, dir)
	digest := digestOf(original)
	for _, tc := range []struct {
		name   string
		size   int64
		digest string
		code   string
	}{
		{"wrong digest", int64(len(original)), digestOf([]byte("other")), "FILE_CONFLICT"},
		{"wrong size", int64(len(original)) - 1, digest, "FILE_CONFLICT"},
		{"uppercase digest", int64(len(original)), strings.ToUpper(digest), "WRITE_LIMIT_INVALID"},
		{"short digest", int64(len(original)), digest[:10], "WRITE_LIMIT_INVALID"},
		{"negative size", -1, digest, "WRITE_LIMIT_INVALID"},
		{"oversized", MaxLegacyLogBytes + 1, digest, "WRITE_LIMIT_INVALID"},
	} {
		if committed, e := root.ReplaceLargeFile("logs/intake.jsonl", tc.size, tc.digest, []byte("tail\n")); committed || e == nil || e.Code != tc.code {
			t.Fatalf("%s: %v %v", tc.name, committed, e)
		}
	}
	if _, e := root.ReplaceLargeFile("logs/intake.jsonl", int64(len(original)), digest, make([]byte, MaxObjectReadBytes+1)); e == nil || e.Code != "WRITE_LIMIT_INVALID" {
		t.Fatal("oversized replacement accepted", e)
	}
	wantPlain(t, filepath.Join(dir, "logs", "intake.jsonl"), string(original))
	if committed, e := root.ReplaceLargeFile("logs/intake.jsonl", int64(len(original)), digest, []byte("tail\n")); !committed || e != nil {
		t.Fatal(committed, e)
	}
	wantPlain(t, filepath.Join(dir, "logs", "intake.jsonl"), "tail\n")
	if entries, _ := os.ReadDir(filepath.Join(dir, "logs")); len(entries) != 1 {
		t.Fatal("replacement left a stage")
	}
}

func TestMigrationReplacementsSealPlaintextInPlace(t *testing.T) {
	home := sealedHome(t, SealingAcceptPlaintext)
	put(t, home, "career_vault/profile.yaml", "name: plain")
	log := []byte(strings.Repeat("event\n", 100))
	put(t, home, "career_vault/logs/intake.jsonl", string(log))
	root := openRoot(t, home)
	if committed, e := root.ReplaceObjectFile("career_vault/profile.yaml", []byte("name: plain"), []byte("name: plain")); !committed || e != nil {
		t.Fatal(committed, e)
	}
	wantSealed(t, filepath.Join(home, "career_vault", "profile.yaml"), "name: plain")
	// The log is compared by its stored bytes and replaced sealed.
	if committed, e := root.ReplaceLargeFile("career_vault/logs/intake.jsonl", int64(len(log)), digestOf(log), log[len(log)-12:]); !committed || e != nil {
		t.Fatal(committed, e)
	}
	wantSealed(t, filepath.Join(home, "career_vault", "logs", "intake.jsonl"), string(log[len(log)-12:]))
	// Sealed now, the old digest no longer matches.
	if committed, e := root.ReplaceLargeFile("career_vault/logs/intake.jsonl", int64(len(log)), digestOf(log), []byte("x")); committed || e == nil || e.Code != "FILE_CONFLICT" {
		t.Fatal("stale digest accepted", committed, e)
	}
}

func TestReplaceSQLiteDatabaseRenamesWithinTheFolder(t *testing.T) {
	dir := testHome(t)
	put(t, dir, "applications/career_hub.sqlite3", "plain database")
	put(t, dir, "applications/.career_hub_encrypting.sqlite3", "encrypted copy")
	put(t, dir, "applications/notes.txt", "not a database")
	put(t, dir, "other/copy.sqlite3", "elsewhere")
	put(t, dir, "a.sqlite3", "root a")
	put(t, dir, "b.sqlite3", "root b")
	root := opened(t, dir)
	for _, tc := range []struct{ target, staged, code string }{
		{"applications/career_hub.sqlite3", "other/copy.sqlite3", "PATH_INVALID"},
		{"applications/career_hub.sqlite3", "applications/notes.txt", "PATH_INVALID"},
		{"applications/notes.txt", "applications/.career_hub_encrypting.sqlite3", "PATH_INVALID"},
		{"applications/career_hub.sqlite3", "applications/career_hub.sqlite3", "PATH_INVALID"},
		{"applications/career_hub.sqlite3", "applications/missing.sqlite3", "FILE_MISSING"},
		{"applications/missing.sqlite3", "applications/.career_hub_encrypting.sqlite3", "FILE_MISSING"},
		{"applications/career_hub.sqlite3", "../escape.sqlite3", "PATH_INVALID_COMPONENT"},
	} {
		if committed, e := root.ReplaceSQLiteDatabase(tc.target, tc.staged); committed || e == nil || e.Code != tc.code {
			t.Fatalf("%s <- %s: %v %v", tc.target, tc.staged, committed, e)
		}
	}
	wantPlain(t, filepath.Join(dir, "applications", "career_hub.sqlite3"), "plain database")

	// A hard-linked staged copy could be changed through its other name.
	link := filepath.Join(dir, "linked.sqlite3")
	if err := os.Link(filepath.Join(dir, "applications", ".career_hub_encrypting.sqlite3"), link); err != nil {
		t.Fatal(err)
	}
	if committed, e := root.ReplaceSQLiteDatabase("applications/career_hub.sqlite3", "applications/.career_hub_encrypting.sqlite3"); committed || e == nil || e.Code != "PATH_HARDLINK" {
		t.Fatal("hard-linked stage published", committed, e)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	if committed, e := root.ReplaceSQLiteDatabase("applications/career_hub.sqlite3", "applications/.career_hub_encrypting.sqlite3"); !committed || e != nil {
		t.Fatal(committed, e)
	}
	wantPlain(t, filepath.Join(dir, "applications", "career_hub.sqlite3"), "encrypted copy")
	if _, err := os.Stat(filepath.Join(dir, "applications", ".career_hub_encrypting.sqlite3")); !os.IsNotExist(err) {
		t.Fatal("staged name kept", err)
	}
	if committed, e := root.ReplaceSQLiteDatabase("a.sqlite3", "b.sqlite3"); !committed || e != nil {
		t.Fatal("root-level rename", committed, e)
	}
	wantPlain(t, filepath.Join(dir, "a.sqlite3"), "root b")
}

func TestReplaceSQLiteDatabaseWorksInASealedHome(t *testing.T) {
	home := sealedHome(t, SealingRequireSealed)
	put(t, home, "applications/career_hub.sqlite3", "database")
	put(t, home, "applications/stage.sqlite3", "copy")
	root := openRoot(t, home)
	// Databases are plain-class, so sealing does not touch the rename.
	if committed, e := root.ReplaceSQLiteDatabase("applications/career_hub.sqlite3", "applications/stage.sqlite3"); !committed || e != nil {
		t.Fatal(committed, e)
	}
	wantPlain(t, filepath.Join(home, "applications", "career_hub.sqlite3"), "copy")
}

func TestListRootEntriesListsTheHomeFolder(t *testing.T) {
	dir := testHome(t)
	put(t, dir, "marker.json", "m")
	put(t, dir, "jobs/a.txt", "a")
	root := opened(t, dir)
	entries, e := root.ListRootEntries()
	if e != nil || len(entries) != 2 || entries[0].Name != "jobs" || !entries[0].IsDirectory || entries[1].Name != "marker.json" || entries[1].Size != 1 {
		t.Fatal(entries, e)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if _, e := root.ListRootEntries(); e == nil || e.Code != "ROOT_CLOSED" {
		t.Fatal("closed root listed", e)
	}
}
