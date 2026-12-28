package daily

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	"careerhub.local/backend/internal/storage/operationgate"
	"careerhub.local/backend/internal/storage/runtimepaths"
)

const path = "career_vault/daily_applications.json"

type stateFile interface {
	load(context.Context) (State, []byte, error)
	replace(context.Context, []byte, []byte) error
}
type homeFile struct {
	root     string
	admitted func() error
}

// Take the normal Home lease for each compare-and-swap, never for a network
// call or another owner's transaction. Root transparently seals encrypted Homes.
func (h homeFile) access(ctx context.Context, call func(*runtimepaths.Root) error) (err error) {
	release, e := operationgate.Acquire(ctx)
	if e != nil {
		return ErrUnavailable
	}
	defer release()
	if ctx.Err() != nil || h.admitted() != nil {
		return ErrUnavailable
	}
	root, p := runtimepaths.Open(h.root)
	if p != nil {
		return ErrUnavailable
	}
	defer func() {
		if root.Close() != nil || h.admitted() != nil {
			err = ErrUnavailable
		}
	}()
	return call(root)
}
func (h homeFile) load(ctx context.Context) (State, []byte, error) {
	var raw []byte
	var exists bool
	e := h.access(ctx, func(r *runtimepaths.Root) error {
		var p *runtimepaths.Error
		raw, exists, p = r.ReadSingleLinkFile(path, maxState)
		if p != nil {
			return ErrUnavailable
		}
		return nil
	})
	if e != nil {
		return State{}, nil, e
	}
	if !exists {
		return initial(), nil, nil
	}
	var s State
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&s) != nil || decoder.Decode(new(any)) != io.EOF || s.validate() != nil {
		return State{}, nil, ErrUnavailable
	}
	return s, raw, nil
}
func (h homeFile) replace(ctx context.Context, previous, raw []byte) error {
	return h.access(ctx, func(r *runtimepaths.Root) error {
		var ok bool
		var p *runtimepaths.Error
		if previous == nil {
			ok, p = r.CreateFile(path, raw)
		} else {
			ok, p = r.ReplaceFile(path, previous, raw)
		}
		if p != nil || !ok {
			return ErrUnavailable
		}
		current, present, p := r.ReadSingleLinkFile(path, maxState)
		if p != nil || !present || !bytes.Equal(raw, current) {
			return ErrUnavailable
		}
		return nil
	})
}

type run struct {
	State
	original []byte
	service  *Service
}

func (r *run) save(ctx context.Context) error {
	r.Revision++
	if r.validate() != nil {
		return ErrUnavailable
	}
	raw, err := encode(&r.State)
	if err != nil {
		return err
	}
	// Keep room for the transient summary, authorization display and receipts.
	if len(raw) > maxState-(64<<10) && len(raw) > len(r.original) {
		return ErrCapacity
	}
	if e := r.service.store.replace(ctx, r.original, raw); e != nil {
		return e
	}
	r.original = raw
	return nil
}
