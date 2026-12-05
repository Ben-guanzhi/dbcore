package driverdispatch

import (
	"context"
	"errors"
	"testing"

	"github.com/Ben-guanzhi/dbcore"
	_ "github.com/Ben-guanzhi/dbcore/sqlite" // in-tree factory registration
)

// fakeDriver is the smallest dbcore.Driver; it only needs to prove which
// opener was called, so unsupported capability methods return the sentinel.
type fakeDriver struct{ kind dbcore.DatabaseKind }

func (f *fakeDriver) Kind() dbcore.DatabaseKind       { return f.kind }
func (f *fakeDriver) Ping(context.Context) error      { return nil }
func (f *fakeDriver) Close() error                    { return nil }
func (f *fakeDriver) AsSQL() (dbcore.SQLDriver, bool) { return nil, false }
func (f *fakeDriver) AsKV() (dbcore.KVDriver, bool)   { return nil, false }

func TestResolvePrefersInTree(t *testing.T) {
	d := New()
	// sqlite is registered in-tree; even with a sidecar installed the factory
	// must win (v4: 首方驱动零迁移、零行为变化).
	called := false
	if err := d.RegisterSidecar(dbcore.KindSQLite, func(context.Context, dbcore.ConnSpec, dbcore.PoolConfig) (dbcore.Driver, error) {
		called = true
		return &fakeDriver{kind: dbcore.KindSQLite}, nil
	}); err != nil {
		t.Fatal(err)
	}
	drv, src, err := d.Resolve(context.Background(), dbcore.ConnSpec{Kind: dbcore.KindSQLite, File: ":memory:"}, dbcore.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer drv.Close()
	if src != SourceInTree {
		t.Fatalf("source = %s, want in-tree", src)
	}
	if called {
		t.Fatal("sidecar opener was called despite an in-tree factory")
	}
}

func TestResolveSidecarForUnknownKind(t *testing.T) {
	d := New()
	const newKind dbcore.DatabaseKind = "newengine-x"
	called := false
	if err := d.RegisterSidecar(newKind, func(_ context.Context, spec dbcore.ConnSpec, _ dbcore.PoolConfig) (dbcore.Driver, error) {
		called = true
		if spec.Kind != newKind {
			t.Fatalf("opener saw kind %s, want %s", spec.Kind, newKind)
		}
		return &fakeDriver{kind: newKind}, nil
	}); err != nil {
		t.Fatal(err)
	}
	drv, src, err := d.Resolve(context.Background(), dbcore.ConnSpec{Kind: newKind}, dbcore.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer drv.Close()
	if src != SourceSidecar || !called {
		t.Fatalf("source = %s, sidecar called = %v; want sidecar,true", src, called)
	}
}

func TestResolveUnsupported(t *testing.T) {
	d := New()
	const unknown dbcore.DatabaseKind = "not-installed"
	_, _, err := d.Resolve(context.Background(), dbcore.ConnSpec{Kind: unknown}, dbcore.PoolConfig{})
	if !errors.Is(err, dbcore.ErrNotSupported) {
		t.Fatalf("want ERR_NOT_SUPPORTED, got %v", err)
	}
	_, _, err = d.Resolve(context.Background(), dbcore.ConnSpec{}, dbcore.PoolConfig{})
	if !errors.Is(err, dbcore.ErrNotSupported) {
		t.Fatalf("empty kind: want ERR_NOT_SUPPORTED, got %v", err)
	}
}

func TestRegisterSidecarValidation(t *testing.T) {
	d := New()
	const k dbcore.DatabaseKind = "dup-engine"
	if err := d.RegisterSidecar(k, nil); err == nil {
		t.Fatal("nil opener must be rejected")
	}
	opener := func(context.Context, dbcore.ConnSpec, dbcore.PoolConfig) (dbcore.Driver, error) {
		return &fakeDriver{kind: k}, nil
	}
	if err := d.RegisterSidecar(k, opener); err != nil {
		t.Fatal(err)
	}
	if err := d.RegisterSidecar(k, opener); err == nil {
		t.Fatal("duplicate registration must be rejected")
	}
	if !d.HasSidecar(k) {
		t.Fatal("HasSidecar false after registration")
	}
}
