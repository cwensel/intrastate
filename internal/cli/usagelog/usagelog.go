// Package usagelog is intrastate's opt-in record of what it was asked,
// what it decided, and what it refused or failed at: one NDJSON line per
// `flow resolve`, `flow set-state`, `flow init-state` and `lint`.
//
// Without it every result lives only in the caller's transcript, so
// refusal and failure rates per model, rule and accessor cannot be
// measured, dead rules cannot be told from rare ones, and a changed model
// cannot be replayed against the inputs it will meet. The log is the
// tool's own record; it never changes an answer.
//
// # Switch
//
// One environment variable, read by the binary entry point only:
//
//	INTRASTATE_USAGE_LOG   unset, 0, false, off, no   off: nothing written
//	                       an absolute path           append there
//	                       anything else              off, plus one warning
//
// There is no bare-truthy form: intrastate has no storage of its own to
// default a location into, so `on` names no file. A relative path is
// refused because it would land wherever the caller's cwd happened to be.
//
// INTRASTATE_USAGE_CALLER is copied verbatim into `caller`: the binding
// that invokes intrastate names its session or run there. intrastate
// reads no other variable to find one.
//
// # Format
//
// One JSON object per line, keys sorted (a map marshals that way, so the
// byte order is stable and the log diffs), snake_case, HTML escaping off
// so a value reads as the CLI emitted it. The field set is APPEND-ONLY:
// a key may join, none changes meaning or is removed, and a reader must
// tolerate keys it does not know. Optional keys are omitted when empty.
//
//	ts              RFC3339 with offset. The one clock in intrastate's
//	                output, confined to this log.
//	verb            `flow resolve`, `flow set-state`, `flow init-state`, `lint`
//	version         intrastate's version
//	exit            intrastate's own exit code
//	elapsed_ms      wall time of the verb
//	caller          INTRASTATE_USAGE_CALLER, verbatim
//	model           the --model path as supplied
//	model_sha256    hex sha256 of the model bytes read
//	code            the refusal or failure code; absent on success
//	outcome         resolve's --outcome, as supplied
//	tags            the --tag values as supplied (canonicalized)
//	rule            resolve's selected rule, the authored id
//	escaped         true when an escape row produced the plan
//	escape_class    on an escaped plan, the class the row rescued; on a
//	                kernel refusal, the class an escape row would need
//	dispositions    resolve's emit key -> disposition token
//	write_keys      resolve: the planned keys; set-state and init-state:
//	clear_keys      the requested keys, applied when exit is 0
//	accessor        the accessor whose refusal ended the verb
//	accessor_class  that refusal's class (timeout, execution_failure, …)
//	finding_counts  finding code -> count, over every finding emitted
//	finding_rules   the rule ids those findings name, sorted, unique
//	finding_keys    the tag keys those findings name, sorted, unique
//
// # No content
//
// No artifact body, accessor output, emit value, message, detail or hint
// is ever logged: keys, codes, the values the caller supplied on argv,
// and counts. A log that outlives the work must not carry the work.
//
// # Never fails the verb
//
// A write error is reported as a warning and ignored; stdout and the exit
// code are unchanged. The write is bounded (Append's deadline) and a line
// over LineHardMaxBytes is dropped rather than written.
package usagelog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// EnvLog names the log file, or switches it off.
	EnvLog = "INTRASTATE_USAGE_LOG"
	// EnvCaller is the caller-supplied correlation id, copied verbatim.
	EnvCaller = "INTRASTATE_USAGE_CALLER"
)

// LineHardMaxBytes caps one line. A line this long means a field carries
// something it should not; it is dropped, because a log that can wedge a
// reader is worse than a log with a gap.
const LineHardMaxBytes = 1 << 20

// ErrLineTooLong and ErrDeadline are the two refusals Append mints itself;
// every other error is the filesystem's.
var (
	ErrLineTooLong = errors.New("usage log line exceeds the size ceiling")
	ErrDeadline    = errors.New("usage log write did not finish before its deadline")
)

// Path decides where a line goes. valid is false when v is neither an off
// word nor an absolute path; the caller warns and writes nothing. path is
// "" when the log is off.
func Path(v string) (path string, valid bool) {
	t := strings.TrimSpace(v)
	switch strings.ToLower(t) {
	case "", "0", "false", "off", "no":
		return "", true
	}
	if filepath.IsAbs(t) {
		return t, true
	}
	return "", false
}

// Record accumulates one invocation's fields. Every method is nil-safe, so
// a verb run without a record (a test driving the command tree directly)
// records nothing and needs no guard.
type Record struct {
	mu     sync.Mutex
	verb   string
	fields map[string]any
}

// New returns an empty record.
func New() *Record { return &Record{fields: map[string]any{}} }

type ctxKey struct{}

// With returns ctx carrying r.
func With(ctx context.Context, r *Record) context.Context {
	return context.WithValue(ctx, ctxKey{}, r)
}

// From returns the record ctx carries, or nil.
func From(ctx context.Context) *Record {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(ctxKey{}).(*Record)
	return r
}

// Begin marks the invocation as one the log covers. A record never begun
// writes no line, whatever else was set on it.
func (r *Record) Begin(verb string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.verb = verb
}

// Verb returns the begun verb, or "".
func (r *Record) Verb() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.verb
}

// Set records one field, replacing any earlier value. An empty string,
// false, or an empty slice or map is dropped (the key is omitted); an
// integer is always kept, because zero is a real exit code and duration.
func (r *Record) Set(key string, value any) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if empty(value) {
		delete(r.fields, key)
		return
	}
	r.fields[key] = value
}

func empty(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String, reflect.Slice, reflect.Map:
		return rv.Len() == 0
	case reflect.Bool:
		return !rv.Bool()
	case reflect.Pointer, reflect.Interface:
		return rv.IsNil()
	}
	return false
}

// Line renders the record as one `\n`-terminated line stamped ts.
func (r *Record) Line(ts time.Time) ([]byte, error) {
	if r == nil {
		return nil, errors.New("usage log: no record")
	}
	r.mu.Lock()
	m := make(map[string]any, len(r.fields)+2)
	maps.Copy(m, r.fields)
	verb := r.verb
	r.mu.Unlock()

	m["ts"] = ts.Format(time.RFC3339)
	m["verb"] = verb

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, fmt.Errorf("usage log: %w", err)
	}
	return buf.Bytes(), nil
}

// SortedUnique returns the non-empty members of in, sorted, duplicates
// removed.
func SortedUnique(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Append writes line to path, bounded by deadline. A single write of a
// line well under the pipe-buffer size is atomic on POSIX, so concurrent
// invocations interleave whole lines; the size ceiling is checked before
// the write for that reason. On a stalled volume an open blocks with no
// deadline of its own, so a stalled write is abandoned to process exit
// rather than holding the caller.
//
// The file is created 0600 (tag values are the caller's) and no directory
// is created: a path into a missing directory is a write error, reported
// like any other.
func Append(path string, line []byte, deadline time.Duration) error {
	if len(line) > LineHardMaxBytes {
		return ErrLineTooLong
	}
	done := make(chan error, 1)
	go func() { done <- appendLine(path, line) }()
	select {
	case err := <-done:
		return err
	case <-time.After(deadline):
		return ErrDeadline
	}
}

func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
