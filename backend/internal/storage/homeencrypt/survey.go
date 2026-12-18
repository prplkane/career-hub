package homeencrypt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"

	"careerhub.local/backend/internal/storage/runtimepaths"
	"careerhub.local/backend/internal/storage/sealedfile"
)

const maxSurveyFiles = 1 << 20

type homeFile struct {
	path     string
	size     int64 // stored bytes
	readOnly bool
	digest   string // populated when a remainder is offered for deletion
}

// survey is one walk of the Home, every file classified by classify.
type survey struct {
	sealed     []homeFile
	database   *homeFile
	companions []homeFile
	foreign    []string
	remainders []homeFile
}

// surveyHome walks the Home, including unmanaged files under documents/.
// Sizes are stored sizes.
func surveyHome(ctx context.Context, root *runtimepaths.Root) (*survey, *Error) {
	s := &survey{}
	count := 0
	var visit func(relative string, entries []runtimepaths.DirectoryEntry) *Error
	visit = func(relative string, entries []runtimepaths.DirectoryEntry) *Error {
		for _, entry := range entries {
			if ctx.Err() != nil {
				return failure("ENCRYPTION_CANCELED")
			}
			if count++; count > maxSurveyFiles {
				return failure("ENCRYPTION_HOME_TOO_LARGE")
			}
			name := entry.Name
			if relative != "" {
				name = relative + "/" + entry.Name
			}
			if entry.IsDirectory {
				children, present, e := root.ListDirectoryEntries(name)
				if e != nil || !present {
					return failure("ENCRYPTION_HOME_UNAVAILABLE")
				}
				if p := visit(name, children); p != nil {
					return p
				}
				continue
			}
			kind, p := classify(name)
			if p != nil {
				return p
			}
			file := homeFile{path: name, size: entry.Size, readOnly: entry.ReadOnly}
			switch kind {
			case classSealed:
				s.sealed = append(s.sealed, file)
			case classDatabase:
				s.database = &file
			case classCompanion:
				s.companions = append(s.companions, file)
			case classForeign:
				s.foreign = append(s.foreign, name)
			case classRemainder:
				s.remainders = append(s.remainders, file)
			}
		}
		return nil
	}
	entries, e := root.ListRootEntries()
	if e != nil {
		return nil, failure("ENCRYPTION_HOME_UNAVAILABLE")
	}
	if p := visit("", entries); p != nil {
		return nil, p
	}
	return s, nil
}

// stageLeftover reports whether relative is a temporary file a replace or
// create left when its process stopped. It holds nothing anyone reads.
func stageLeftover(relative string) bool {
	name := path.Base(relative)
	for _, prefix := range []string{".careerhub-replace-", ".careerhub-create-"} {
		if token, ok := strings.CutPrefix(name, prefix); ok {
			token, ok = strings.CutSuffix(token, ".tmp")
			return ok && len(token) >= 26 && !strings.ContainsFunc(token, func(c rune) bool {
				return !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7')
			})
		}
	}
	return false
}

// readStored reads up to n stored bytes of relative from offset through the
// backup read port, which requires an ordinary single-link file and keeps it
// from changing while it is read.
func readStored(ctx context.Context, root *runtimepaths.Root, relative string, offset, n int64) ([]byte, int64, *Error) {
	read, e := root.OpenBackupRead(ctx, relative, runtimepaths.MaxBackupReadBytes)
	if e != nil {
		return nil, 0, failure("ENCRYPTION_FILE_UNAVAILABLE")
	}
	size := read.Size()
	if offset < 0 || offset > size {
		_ = read.Close()
		return nil, 0, failure("ENCRYPTION_FILE_CHANGED")
	}
	buffer := make([]byte, min(n, size-offset))
	for done := 0; done < len(buffer); {
		if ctx.Err() != nil {
			_ = read.Close()
			return nil, 0, failure("ENCRYPTION_CANCELED")
		}
		got, _ := read.ReadAt(buffer[done:min(len(buffer), done+runtimepaths.MaxBackupReadChunk)], offset+int64(done))
		if got == 0 {
			_ = read.Close()
			return nil, 0, failure("ENCRYPTION_FILE_UNAVAILABLE")
		}
		done += got
	}
	if read.Check() != nil || read.Close() != nil {
		return nil, 0, failure("ENCRYPTION_FILE_UNAVAILABLE")
	}
	return buffer, size, nil
}

// digestStored returns the size and SHA-256 of relative's stored bytes.
func digestStored(ctx context.Context, root *runtimepaths.Root, relative string) (int64, string, *Error) {
	read, e := root.OpenBackupRead(ctx, relative, runtimepaths.MaxBackupReadBytes)
	if e != nil {
		return 0, "", failure("ENCRYPTION_FILE_UNAVAILABLE")
	}
	size, digest := read.Size(), sha256.New()
	buffer := make([]byte, runtimepaths.MaxBackupReadChunk)
	for offset := int64(0); offset < size; {
		if ctx.Err() != nil {
			_ = read.Close()
			return 0, "", failure("ENCRYPTION_CANCELED")
		}
		got, err := read.ReadAt(buffer[:min(int64(len(buffer)), size-offset)], offset)
		if got == 0 && err != nil {
			_ = read.Close()
			return 0, "", failure("ENCRYPTION_FILE_UNAVAILABLE")
		}
		digest.Write(buffer[:got])
		offset += int64(got)
	}
	if read.Check() != nil || read.Close() != nil {
		return 0, "", failure("ENCRYPTION_FILE_UNAVAILABLE")
	}
	return size, hex.EncodeToString(digest.Sum(nil)), nil
}

// removeStored removes relative as it is now, whatever its size.
func removeStored(ctx context.Context, root *runtimepaths.Root, relative string) *Error {
	size, digest, p := digestStored(ctx, root, relative)
	if p != nil {
		return p
	}
	outcome, e := root.RemoveBackupFile(ctx, relative, size, digest)
	if e != nil || outcome != runtimepaths.BackupRemoved {
		return failure("ENCRYPTION_CLEANUP_FAILED")
	}
	return nil
}

// isSealed reports whether relative's stored bytes start like a sealed file.
func isSealed(ctx context.Context, root *runtimepaths.Root, relative string) (bool, *Error) {
	head, _, p := readStored(ctx, root, relative, 0, 8)
	if p != nil {
		return false, p
	}
	return sealedfile.IsSealed(head), nil
}

// keepFrom returns the offset of the first whole line among the newest
// MaxObjectReadBytes stored bytes of the legacy log, whose size is size.
func keepFrom(ctx context.Context, root *runtimepaths.Root, size int64) (int64, *Error) {
	start := size - runtimepaths.MaxObjectReadBytes
	// Read one byte before the window: a newline there means the window
	// already starts a line.
	window, observed, p := readStored(ctx, root, legacyLogPath, start-1, runtimepaths.MaxObjectReadBytes+1)
	if p != nil {
		return 0, p
	}
	if observed != size {
		return 0, failure("ENCRYPTION_FILE_CHANGED")
	}
	index := bytes.IndexByte(window, '\n')
	if index < 0 {
		return size, nil // one line longer than the window: nothing whole fits
	}
	return start - 1 + int64(index) + 1, nil
}
