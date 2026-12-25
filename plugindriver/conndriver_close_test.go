package plugindriver_test

// Regression tests for defect 6: CloseConn used to send the fynequery name
// "close" first, which kernel-style plugins (consoleplugin, viva-sqlplugin)
// answer with os.Exit(0) — closing ONE connection killed every other
// connection on the shared child process. The wire's own record of what the
// host actually sent (FAKE_METHOD_LOG, written by the plugin's reply loop)
// is what each test reads back: no assertion rests on the caller's intent.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore/plugindriver"
)

// readMethodLog returns the lines the plugin saw, in order. Each line is
// "method" or "method connId".
func readMethodLog(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read method log: %v", err)
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// sentWith reports whether the plugin saw exactly method (a line starting
// with method + " " or equal to method).
func sentWith(lines []string, method string) bool {
	for _, line := range lines {
		if line == method || strings.HasPrefix(line, method+" ") {
			return true
		}
	}
	return false
}

// TestCloseConnSendsKernelNameFirst closes one connection on a two-connection
// process and reads back the wire: "closeConn" went out, "close" never did,
// and the sibling connection still answers — the property the kernel-killing
// write side of this defect destroyed.
func TestCloseConnSendsKernelNameFirst(t *testing.T) {
	binary := buildFakePlugin(t)
	marker := filepath.Join(t.TempDir(), "methods.log")
	t.Setenv("FAKE_METHOD_LOG", marker)

	ctx := context.Background()
	host, err := plugindriver.StartConn(ctx, binary, nil)
	if err != nil {
		t.Fatalf("start conn: %v", err)
	}
	defer host.Close()

	firstID, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "first"})
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	secondID, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "second"})
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	// Truncate the setup traffic so the log holds only the close exchange.
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}

	if err := host.CloseConn(ctx, firstID); err != nil {
		t.Fatalf("close first: %v", err)
	}

	sent := readMethodLog(t, marker)
	if !sentWith(sent, "closeConn") {
		t.Fatalf("CloseConn never sent closeConn; wire saw %q", sent)
	}
	// The call carried the right connection id, read back from the plugin's log.
	var gotConnID bool
	for _, line := range sent {
		if strings.HasPrefix(line, "closeConn ") && strings.TrimPrefix(line, "closeConn ") == firstID {
			gotConnID = true
		}
	}
	if !gotConnID {
		t.Fatalf("closeConn did not carry %q; wire saw %q", firstID, sent)
	}
	if sentWith(sent, "close") {
		t.Fatalf("CloseConn sent the process-killing name close; wire saw %q", sent)
	}

	// The process survived and the sibling connection still answers: a close
	// that degraded to "close" would have exited the child, and every call
	// below would then fail.
	if ids := host.ConnIDs(); !containsID(ids, secondID) {
		t.Fatalf("ConnIDs = %v, want %q kept", ids, secondID)
	}
	if _, err := host.Bind(secondID, "second").Execute(ctx, "SELECT 1"); err != nil {
		t.Fatalf("sibling connection after close: %v", err)
	}
	if containsID(host.ConnIDs(), firstID) {
		t.Fatalf("the closed connection is still tracked: %v", host.ConnIDs())
	}
}

// TestCloseConnFallsBackOnUnknownMethod pins the compatibility leg: a
// fynequery-era plugin that never learned closeConn answers "unknown method",
// and only then does the host retry under "close" — which that plugin routes
// per CloseParams.ConnID.
func TestCloseConnFallsBackOnUnknownMethod(t *testing.T) {
	binary := buildFakePlugin(t)
	marker := filepath.Join(t.TempDir(), "methods.log")
	t.Setenv("FAKE_METHOD_LOG", marker)
	t.Setenv("FAKE_NO_CLOSECONN", "1")

	ctx := context.Background()
	host, err := plugindriver.StartConn(ctx, binary, nil)
	if err != nil {
		t.Fatalf("start conn: %v", err)
	}
	defer host.Close()

	id, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "legacy"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}

	if err := host.CloseConn(ctx, id); err != nil {
		t.Fatalf("close on a plugin without closeConn must still succeed: %v", err)
	}
	sent := readMethodLog(t, marker)
	if !strings.Contains(strings.Join(sent, "\n"), "closeConn "+id) {
		t.Fatalf("want closeConn %s first, wire saw %q", id, sent)
	}
	if !strings.Contains(strings.Join(sent, "\n"), "close "+id) {
		t.Fatalf("want the close %s fallback after unknown-method, wire saw %q", id, sent)
	}
	if containsID(host.ConnIDs(), id) {
		t.Fatalf("the closed connection is still tracked: %v", host.ConnIDs())
	}
}

// TestCloseConnNoFallbackOnRealError pins the safety boundary: an error that
// is NOT a vocabulary gap must surface as-is. Retrying "close" in response
// would hand a kernel-style plugin the process-killing name over an error
// path — the exact escalation this fix exists to prevent.
func TestCloseConnNoFallbackOnRealError(t *testing.T) {
	binary := buildFakePlugin(t)
	marker := filepath.Join(t.TempDir(), "methods.log")
	t.Setenv("FAKE_METHOD_LOG", marker)
	t.Setenv("FAKE_CLOSECONN_FAIL", "1")

	ctx := context.Background()
	host, err := plugindriver.StartConn(ctx, binary, nil)
	if err != nil {
		t.Fatalf("start conn: %v", err)
	}
	defer host.Close()

	id, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "doomed"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}

	err = host.CloseConn(ctx, id)
	if err == nil {
		t.Fatal("the close must surface the plugin's real error")
	}
	if !strings.Contains(err.Error(), "write-ahead log") {
		t.Fatalf("err = %v, want the plugin's own message", err)
	}
	if sentWith(readMethodLog(t, marker), "close") {
		t.Fatalf("a real error escalated into the kill-name retry")
	}
	if !containsID(host.ConnIDs(), id) {
		t.Fatalf("a failed close must not untrack the connection: %v", host.ConnIDs())
	}
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
