//go:build unix

package flowbind

// `0004:C15` — every accessor invocation is bounded by its declared timeout,
// and 0004's triage F3 fixes the mechanism: a COOPERATIVE binding under
// `context.WithTimeout`, never an executor that abandons the call
// (`0004:C14`). A path-backed binding reads a CALLER-supplied artifact path,
// and `open(2)` on a FIFO with no writer blocks before any read, so an
// unguarded read hangs past the timeout with nothing to stop it. The
// binding refuses a non-regular artifact before opening it instead.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cwensel/intrastate/internal/accessor"
	"github.com/cwensel/intrastate/internal/resolve"
	"github.com/cwensel/intrastate/internal/table"
)

// fifoBound is how long a refusal may take. The refusal is a stat, so the
// bound is generous; a hang never meets it.
const fifoBound = time.Second

// mkfifo makes a FIFO with no writer in a fresh temp dir.
func mkfifo(t *testing.T) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), "artifact.fifo")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	return p
}

// within runs fn and fails the test if it does not return inside the bound.
// On a hang it opens the FIFO read-write, which releases a reader blocked in
// open(2), so the stray goroutine finishes rather than outliving the test.
func within(t *testing.T, fifo string, fn func() error) error {
	t.Helper()

	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(fifoBound):
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			_ = f.Close()
		}
		<-done
		t.Fatalf("the call did not return within %s on a FIFO artifact; "+
			"a caller-supplied FIFO must refuse, not hang past the "+
			"declared timeout (0004:C15)", fifoBound)
		return nil
	}
}

func requireNotRegular(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("a non-regular artifact was accepted; it must refuse " +
			"before any I/O")
	}
	if !errors.Is(err, errNotRegular) {
		t.Errorf("err = %v; want the not-a-regular-file refusal", err)
	}
}

func TestFIFOArtifact_ReaderRefusesWithinTheBound(t *testing.T) {
	fifo := mkfifo(t)
	err := within(t, fifo, func() error {
		_, _, err := Reader{Path: "flow.state"}.Read(context.Background(),
			accessor.Artifact{Role: "state", Path: fifo}, []string{"status"})
		return err
	})
	requireNotRegular(t, err)
}

func TestFIFOArtifact_WriterRefusesBeforeMutation(t *testing.T) {
	fifo := mkfifo(t)
	w := &Writer{Path: "flow.state"}
	err := within(t, fifo, func() error {
		return w.Apply(context.Background(), accessor.Artifact{Role: "state", Path: fifo},
			[]resolve.Tag{{Key: "status", Value: "final"}})
	})
	requireNotRegular(t, err)
	if got := w.Invocations(); got != 1 {
		t.Errorf("Invocations() = %d; want 1 (no retry, 0004:C14)", got)
	}
	fi, err := os.Lstat(fifo)
	if err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the FIFO was replaced or removed (%v); a refused write "+
			"must leave the artifact untouched", err)
	}
}

func TestFIFOArtifact_EditWriterRefusesBeforeMutation(t *testing.T) {
	fifo := mkfifo(t)
	acc := table.Accessor{
		Role:     "doc",
		Keys:     []string{"status"},
		Timeout:  "2s",
		ReadBack: true,
		Edit: map[string]table.EditRule{
			"status": {Anchor: `^Status: .*$`, Replace: `Status: {status}`},
		},
	}
	w := NewEditWriter(acc, "doc-writer").(*EditWriter)
	err := within(t, fifo, func() error {
		return w.Apply(context.Background(), accessor.Artifact{Role: "doc", Path: fifo},
			[]resolve.Tag{{Key: "status", Value: "Final"}})
	})
	requireNotRegular(t, err)
	if _, ok := errors.AsType[*accessor.ExecError](err); !ok {
		t.Errorf("err = %T; want the *accessor.ExecError every edit "+
			"read failure carries, so the refusal names the cause", err)
	}
	fi, serr := os.Lstat(fifo)
	if serr != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the FIFO was replaced or removed (%v)", serr)
	}
}

func TestFIFOArtifact_StoreKeysRefusesWithinTheBound(t *testing.T) {
	fifo := mkfifo(t)
	err := within(t, fifo, func() error {
		_, err := StoreKeys(fifo)
		return err
	})
	requireNotRegular(t, err)
}

// The executor-level oracle: a short declared timeout and a FIFO artifact
// give `execution_failure` within the bound, and the write is not applied.
func TestFIFOArtifact_ExecutorRefusesWithinTheDeclaredTimeout(t *testing.T) {
	fifo := mkfifo(t)
	const flow = "fifo"
	decl := table.Accessor{Role: "state", Path: "flow.state", Keys: []string{"status"},
		Timeout: "200ms", ReadBack: true}
	reg := accessor.Registry{
		Flow:      flow,
		OwnedTags: []string{"status"},
		Definitions: []accessor.Definition{
			{
				Identity: accessor.Identity{Flow: flow, Name: "r", Capability: accessor.CapRead},
				Accessor: decl,
				Binding:  Reader{Path: decl.Path},
			},
			{
				Identity: accessor.Identity{Flow: flow, Name: "w", Capability: accessor.CapWrite},
				Accessor: decl,
				Binding:  &Writer{Path: decl.Path},
			},
		},
	}
	ex := accessor.NewExecutor(reg, accessor.Artifacts{"state": {Role: "state", Path: fifo}})

	var read accessor.ReadResult
	_ = within(t, fifo, func() error {
		read = ex.Read(context.Background(), "r")
		return nil
	})
	if read.Refusal == nil || read.Refusal.Class != accessor.ClassExecutionFailure {
		t.Errorf("read refusal = %+v; want %q", read.Refusal, accessor.ClassExecutionFailure)
	}

	var write accessor.WriteResult
	_ = within(t, fifo, func() error {
		write = ex.Write(context.Background(), "w",
			resolve.Plan{Writes: []resolve.Tag{{Key: "status", Value: "final"}}})
		return nil
	})
	if write.Refusal == nil || write.Refusal.Class != accessor.ClassExecutionFailure {
		t.Fatalf("write refusal = %+v; want %q", write.Refusal, accessor.ClassExecutionFailure)
	}
	if write.Refusal.Applied() {
		t.Error("Applied() = true; a refusal before any I/O did not write")
	}
}

// The guard narrows nothing a regular artifact relied on.
func TestNonRegularGuard_KeepsTheRegularArtifactContract(t *testing.T) {
	dir := t.TempDir()

	missing := filepath.Join(dir, "missing.json")
	if s, err := load(missing); err != nil || len(s) != 0 {
		t.Errorf("load(missing) = %v, %v; a missing artifact is an EMPTY store", s, err)
	}

	regular := filepath.Join(dir, "regular.json")
	if err := save(regular, store{"status": "draft"}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	if s, err := load(link); err != nil || s["status"] != "draft" {
		t.Errorf("load(symlink) = %v, %v; a link to a regular file must still read", s, err)
	}

	if _, err := load(dir); !errors.Is(err, errNotRegular) {
		t.Errorf("load(dir) = %v; want the not-a-regular-file refusal", err)
	}
	if _, err := load(os.DevNull); !errors.Is(err, errNotRegular) {
		t.Errorf("load(%s) = %v; want the not-a-regular-file refusal", os.DevNull, err)
	}
}
