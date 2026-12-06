package vaultkey

import (
	"errors"
	"sync"
)

const testHome = "dh_00112233445566778899aabbccddeeff"

// countingRandom returns bytes 0x00, 0x01, 0x02, ... across calls, so every
// draw Create makes is fixed and the known-answer values are reproducible.
func countingRandom() RandomBytes {
	var next byte
	return func(size int) ([]byte, error) {
		out := make([]byte, size)
		for i := range out {
			out[i] = next
			next++
		}
		return out, nil
	}
}

type fakeBackend struct {
	mu       sync.Mutex
	entries  map[string][]byte
	writeErr error
	readErr  error
	writes   []string
}

func newFakeBackend() *fakeBackend { return &fakeBackend{entries: map[string][]byte{}} }

func (f *fakeBackend) Write(target string, secret []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, target)
	if f.writeErr != nil {
		return f.writeErr
	}
	f.entries[target] = append([]byte(nil), secret...)
	return nil
}

func (f *fakeBackend) Read(target string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return nil, false, f.readErr
	}
	v, ok := f.entries[target]
	return append([]byte(nil), v...), ok, nil
}

func (f *fakeBackend) Delete(target string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.entries[target]
	delete(f.entries, target)
	return ok, nil
}

var errInjected = errors.New("injected backend failure")
