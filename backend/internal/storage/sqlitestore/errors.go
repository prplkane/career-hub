package sqlitestore

import (
	"errors"

	"github.com/ncruces/go-sqlite3"
)

// PrimaryCode returns SQLite's primary result code (0-255) carried by err.
// The driver may return *sqlite3.Error or a bare (extended) result code.
func PrimaryCode(err error) (int, bool) {
	var e *sqlite3.Error
	if errors.As(err, &e) {
		return int(e.Code()), true
	}
	var x sqlite3.ExtendedErrorCode
	if errors.As(err, &x) {
		return int(x) & 0xff, true
	}
	var c sqlite3.ErrorCode
	if errors.As(err, &c) {
		return int(c), true
	}
	return 0, false
}
