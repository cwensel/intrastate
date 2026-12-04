package usagelog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPath(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "usage.jsonl")
	for _, tc := range []struct {
		in        string
		wantPath  string
		wantValid bool
	}{
		{"", "", true},
		{"0", "", true},
		{"false", "", true},
		{"off", "", true},
		{"OFF", "", true},
		{" no ", "", true},
		{abs, abs, true},
		{"on", "", false},
		{"1", "", false},
		{"true", "", false},
		{"usage.jsonl", "", false},
		{"./logs/usage.jsonl", "", false},
	} {
		path, valid := Path(tc.in)
		if path != tc.wantPath || valid != tc.wantValid {
			t.Errorf("Path(%q) = (%q, %v); want (%q, %v)",
				tc.in, path, valid, tc.wantPath, tc.wantValid)
		}
	}
}

func TestLine_SortedKeysEmptyOmitted(t *testing.T) {
	r := New()
	r.Begin("flow resolve")
	r.Set("rule", "r1")
	r.Set("exit", 0)
	r.Set("caller", "")
	r.Set("escaped", false)
	r.Set("clear_keys", []string{})
	r.Set("dispositions", map[string]string{})
	r.Set("tags", map[string]string{"b": "x&y", "a": "a<b"})

	ts := time.Date(2026, 12, 4, 10, 0, 0, 0, time.FixedZone("", -5*3600))
	line, err := r.Line(ts)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"exit":0,"rule":"r1","tags":{"a":"a<b","b":"x&y"},` +
		`"ts":"2026-12-04T10:00:00-05:00","verb":"flow resolve"}` + "\n"
	if string(line) != want {
		t.Errorf("line:\n got  %s want %s", line, want)
	}
}

func TestRecord_NilSafeAndContext(t *testing.T) {
	var r *Record
	r.Begin("lint")
	r.Set("k", "v")
	if r.Verb() != "" {
		t.Error("a nil record reported a verb")
	}
	if From(context.Background()) != nil {
		t.Error("a bare context carried a record")
	}
	rec := New()
	if From(With(context.Background(), rec)) != rec {
		t.Error("With/From did not round-trip the record")
	}
}

func TestAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	for _, l := range []string{"{\"a\":1}\n", "{\"a\":2}\n"} {
		if err := Append(path, []byte(l), time.Second); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "{\"a\":1}\n{\"a\":2}\n" {
		t.Errorf("appended content = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("log mode = %o; want 600", perm)
	}

	long := []byte(strings.Repeat("x", LineHardMaxBytes+1))
	if err := Append(path, long, time.Second); !errors.Is(err, ErrLineTooLong) {
		t.Errorf("an over-ceiling line returned %v; want ErrLineTooLong", err)
	}

	missing := filepath.Join(t.TempDir(), "no-such-dir", "usage.jsonl")
	if err := Append(missing, []byte("{}\n"), time.Second); err == nil {
		t.Error("a path into a missing directory was written; no directory is created")
	}
}
