package runtimepaths

import (
	"io/fs"
	"os"
	"strings"
)

// ReplaceSQLiteDatabase renames the database file staged in the same folder
// over relative. Both are SQLite databases (*.sqlite3) in the plain set and
// ordinary single-link files. It moves no journal: the caller has already
// checkpointed and closed the database so that no -wal or -journal remains,
// and checked the staged copy with SQLite. A true committed result must not be
// retried as an uncommitted failure.
func (r *Root) ReplaceSQLiteDatabase(relative, staged string) (committed bool, problem *Error) {
	if r == nil {
		return false, failure("ROOT_CLOSED")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false, failure("ROOT_CLOSED")
	}
	target, e := relativeComponents(relative)
	if e != nil {
		return false, e
	}
	source, e := relativeComponents(staged)
	if e != nil {
		return false, e
	}
	if len(target) != len(source) || strings.Join(target[:len(target)-1], "/") != strings.Join(source[:len(source)-1], "/") ||
		target[len(target)-1] == source[len(source)-1] {
		return false, failure("PATH_INVALID")
	}
	for _, parts := range [][]string{target, source} {
		if !strings.HasSuffix(parts[len(parts)-1], ".sqlite3") || sealedPath(append(append([]string{}, r.sealPrefix...), parts...)) {
			return false, failure("PATH_INVALID")
		}
	}
	checked, problem := r.walk(relative)
	if checked != nil {
		defer func() {
			if e := checked.close(); e != nil && problem == nil {
				problem = e
			}
		}()
	}
	if problem != nil {
		return false, problem
	}
	stage, problem := r.walk(staged)
	if stage != nil {
		defer func() {
			if e := stage.close(); e != nil && problem == nil {
				problem = e
			}
		}()
	}
	if problem != nil {
		return false, problem
	}
	if !checked.present || !stage.present {
		return false, failure("FILE_MISSING")
	}
	if n := len(checked.bindings); n != len(stage.bindings) || (n > 0 && !os.SameFile(checked.bindings[n-1].identity, stage.bindings[n-1].identity)) {
		return false, failure("PATH_CHANGED")
	}
	for _, path := range []*checkedPath{checked, stage} {
		if problem = singleLinkLeaf(path); problem != nil {
			return false, problem
		}
	}
	if problem = checkBindings(appendBindings(r.bindings, checked.bindings)); problem != nil {
		return false, problem
	}
	// Rename within the target's own folder handle, after proving the staged
	// name there is still the checked file.
	if now, err := checked.parent.Lstat(stage.name); err != nil || !os.SameFile(now, stage.info) {
		return false, failure("PATH_CHANGED")
	}
	if err := checked.parent.Rename(stage.name, checked.name); err != nil {
		if now, statErr := checked.parent.Lstat(checked.name); statErr == nil && os.SameFile(stage.info, now) {
			committed = true
		}
		return committed, failure("FILE_RENAME")
	}
	if now, err := checked.parent.Lstat(checked.name); err != nil || !os.SameFile(stage.info, now) {
		return true, failure("PATH_CHANGED")
	}
	return true, nil
}

// singleLinkLeaf checks that path names an ordinary single-link file that is
// still the one the walk found.
func singleLinkLeaf(path *checkedPath) (problem *Error) {
	file, err := path.parent.OpenFile(path.name, readOnlyFlags(), 0)
	if err != nil {
		return failure("FILE_OPEN")
	}
	defer func() {
		if err := file.Close(); err != nil && problem == nil {
			problem = failure("FILE_CLOSE")
		}
	}()
	var info fs.FileInfo
	if info, err = file.Stat(); err != nil {
		return failure("FILE_STAT")
	}
	if isLinkLike(info) || !info.Mode().IsRegular() {
		return failure("PATH_NOT_REGULAR")
	}
	if !os.SameFile(path.info, info) {
		return failure("PATH_CHANGED")
	}
	if problem = replacementLinkCheck(file, info); problem != nil {
		return problem
	}
	return path.recheckLeaf(info)
}
