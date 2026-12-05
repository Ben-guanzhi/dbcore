// Package driverdispatch is the v4 #4 protocol-dispatch core.
//
// It is deliberately ADDITIVE: the 11 in-tree factories (plus the oracledsn
// helper) are untouched. This package only adds a routing decision in front of
// dbcore.Open so a new engine can arrive as a sidecar plugin without a kernel
// rebuild. Products see only DatabaseKind + capability interfaces (rule 5);
// the dispatch table is the first place where "in-tree vs out-of-process" lives,
// and it is a transport detail, not a UI/product concept.
//
// Layer: L1 (dbcore) — pure dispatch, no IO beyond the injected openers, no UI.
package driverdispatch

import (
	"context"
	"fmt"
	"sync"

	"github.com/Ben-guanzhi/dbcore"
)

// errInvalidArgument mirrors the L0 PROTOCOL error code; dbcore's root package
// has no such constant, so the dispatch core keeps the wire spelling locally.
const errInvalidArgument = "ERR_INVALID_ARGUMENT"

// Source tells a caller where a driver was actually resolved from. It is
// informational (diagnostics / telemetry) and never part of a capability
// decision: capabilities are probed through dbcore interfaces either way.
type Source string

const (
	SourceInTree  Source = "in-tree"
	SourceSidecar Source = "sidecar"
)

// SidecarOpener starts a sidecar driver for spec and returns a dbcore.Driver.
// The L2 driver host supplies the real implementation; dbcore defines only the
// seam so L1 never imports L2 (five-layer rule).
type SidecarOpener func(ctx context.Context, spec dbcore.ConnSpec, pool dbcore.PoolConfig) (dbcore.Driver, error)

// Dispatcher resolves a DatabaseKind to a driver, preferring in-tree engines
// (the stability base) and falling back to a registered sidecar opener.
type Dispatcher struct {
	mu       sync.RWMutex
	sidecars map[dbcore.DatabaseKind]SidecarOpener
	// openInTree is a seam for tests; production path is dbcore.Open.
	openInTree func(context.Context, dbcore.ConnSpec, dbcore.PoolConfig) (dbcore.Driver, error)
}

// New returns an empty dispatcher. No sidecar is registered by default, so an
// unconfigured dispatcher behaves exactly like dbcore.Open.
func New() *Dispatcher {
	return &Dispatcher{
		sidecars:   map[dbcore.DatabaseKind]SidecarOpener{},
		openInTree: dbcore.Open,
	}
}

// RegisterSidecar installs a sidecar opener for kind. Registering one for a
// kind that already has an in-tree factory does NOT replace the factory: the
// in-tree path stays preferred (v4 "首方 12 驱动零迁移"). A sidecar is only used
// when dbcore reports no in-tree factory for the kind.
func (d *Dispatcher) RegisterSidecar(kind dbcore.DatabaseKind, opener SidecarOpener) error {
	if opener == nil {
		return &dbcore.Error{Code: errInvalidArgument, Message: "dispatch: nil sidecar opener"}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, dup := d.sidecars[kind]; dup {
		return &dbcore.Error{Code: errInvalidArgument, Message: "dispatch: sidecar already registered for " + string(kind)}
	}
	d.sidecars[kind] = opener
	return nil
}

// HasSidecar reports whether a sidecar opener is registered for kind.
func (d *Dispatcher) HasSidecar(kind dbcore.DatabaseKind) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, ok := d.sidecars[kind]
	return ok
}

// Resolve opens a driver for spec and reports which source served it.
//
// Rules:
//  1. empty kind    -> ERR_NOT_SUPPORTED (same as dbcore.Open);
//  2. in-tree factory present -> use it, source=in-tree (sidecar ignored);
//  3. otherwise a registered sidecar -> use it, source=sidecar;
//  4. neither -> ERR_NOT_SUPPORTED with a hint to register a sidecar.
func (d *Dispatcher) Resolve(ctx context.Context, spec dbcore.ConnSpec, pool dbcore.PoolConfig) (dbcore.Driver, Source, error) {
	if string(spec.Kind) == "" {
		return nil, "", &dbcore.Error{Code: dbcore.ErrCodeNotSupported, Message: "dispatch: empty DatabaseKind"}
	}
	if dbcore.HasFactory(spec.Kind) {
		drv, err := d.openInTree(ctx, spec, pool)
		if err != nil {
			return nil, "", err
		}
		return drv, SourceInTree, nil
	}
	d.mu.RLock()
	opener, ok := d.sidecars[spec.Kind]
	d.mu.RUnlock()
	if !ok {
		return nil, "", &dbcore.Error{Code: dbcore.ErrCodeNotSupported,
			Message: fmt.Sprintf("dispatch: no in-tree factory or sidecar for %q", spec.Kind)}
	}
	drv, err := opener(ctx, spec, pool)
	if err != nil {
		return nil, "", err
	}
	return drv, SourceSidecar, nil
}

// String renders a source for logs/telemetry.
func (s Source) String() string { return string(s) }
