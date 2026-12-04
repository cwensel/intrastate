package cli

// The usage log's CLI half: Execute opens one record per process, the
// covered verbs fill it, and the line is written after the terminal
// result is already on stdout. The record, format and switch live in
// internal/cli/usagelog; this file decides which fields come from where.
//
// Only the binary entry point writes. ExecuteAndEmit — the path every
// in-process test drives — carries no record, so a test run never writes
// to a developer's live log.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cwensel/intrastate/internal/accessor"
	"github.com/cwensel/intrastate/internal/cli/clierr"
	"github.com/cwensel/intrastate/internal/cli/respond"
	"github.com/cwensel/intrastate/internal/cli/usagelog"
	"github.com/cwensel/intrastate/internal/version"
	"github.com/spf13/cobra"
)

// The two advisories the log can raise. Neither changes the verb's
// result or exit code.
const (
	codeUsageLogInvalid    = "usage-log-invalid"
	codeUsageLogUnwritable = "usage-log-unwritable"
	usageLogOffValues      = "unset, 0, false, off or no"
)

// usageClock is the log's clock, for both `ts` and `elapsed_ms`; tests
// pin it. Nothing outside the log reads a clock.
var usageClock = time.Now

// usageDeadline bounds the append (usagelog.Append).
var usageDeadline = time.Second

// executeLogged runs root over args exactly as ExecuteAndEmit does, then
// writes the usage line when a covered verb ran and the switch is on.
func executeLogged(root *cobra.Command, args []string) error {
	rec := usagelog.New()
	ctx := root.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	root.SetContext(usagelog.With(ctx, rec))

	start := usageClock()
	err := ExecuteAndEmit(root, args)
	writeUsage(root, rec, err, usageClock().Sub(start))
	return err
}

// writeUsage completes rec from the verb's result and appends it. A
// record no covered verb began writes nothing and warns about nothing:
// `version`, `graph` and the read-only flow verbs never consult the
// switch.
func writeUsage(root *cobra.Command, rec *usagelog.Record, err error, elapsed time.Duration) {
	if rec.Verb() == "" {
		return
	}
	raw := os.Getenv(usagelog.EnvLog)
	path, valid := usagelog.Path(raw)
	if !valid {
		respond.Warn(root, respond.Warning{
			Code: codeUsageLogInvalid,
			Message: usagelog.EnvLog + " is neither off nor an absolute path; " +
				"no usage line was written",
			Hint: "set it to an absolute file path, or to " + usageLogOffValues,
		})
		return
	}
	if path == "" {
		return
	}

	rec.Set("exit", clierr.ExitCodeFor(err))
	rec.Set("elapsed_ms", elapsed.Milliseconds())
	rec.Set("version", version.Get().Version)
	rec.Set("caller", os.Getenv(usagelog.EnvCaller))
	if ce, ok := errors.AsType[*clierr.CLIError](err); ok {
		rec.Set("code", ce.Code)
		noteFindings(rec, ce.Findings)
	}

	line, lerr := rec.Line(usageClock())
	if lerr == nil {
		lerr = usagelog.Append(path, line, usageDeadline)
	}
	if lerr != nil {
		respond.Warn(root, respond.Warning{
			Code:    codeUsageLogUnwritable,
			Message: "the usage line could not be written: " + lerr.Error(),
		})
	}
}

// usageOf returns the record cmd's context carries, or nil.
func usageOf(cmd *cobra.Command) *usagelog.Record {
	return usagelog.From(cmd.Context())
}

// beginUsage marks cmd as a covered verb, named without the root.
func beginUsage(cmd *cobra.Command) {
	usageOf(cmd).Begin(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" "))
}

// noteModel records the model reference as supplied and the hash of the
// bytes actually read, so two runs of one path over different contents
// are told apart.
func noteModel(cmd *cobra.Command, path string, src []byte) {
	rec := usageOf(cmd)
	rec.Set("model", path)
	if src != nil {
		sum := sha256.Sum256(src)
		rec.Set("model_sha256", hex.EncodeToString(sum[:]))
	}
}

// noteAccessorRefusal records the accessor whose refusal ends the verb:
// its id and refusal class, never its output.
func noteAccessorRefusal(ctx context.Context, refusal accessor.Refusal) {
	rec := usagelog.From(ctx)
	rec.Set("accessor", refusal.Accessor)
	rec.Set("accessor_class", string(refusal.Class))
}

// noteIndeterminateGate records the gate that could not decide when the
// row's verdict is indeterminate: an indeterminate gate is an accessor
// refusal of class gate_indeterminate, which runGates folds into a result
// rather than returning. A deny outranks it (gateVerdictFailure) and is a
// decision, not a failing accessor, so a denied row records none.
func noteIndeterminateGate(rec *usagelog.Record, ce *clierr.CLIError, gates []gateResult) {
	if ce.Code != codeGateIndeterminate {
		return
	}
	for _, g := range gates {
		if accessor.Verdict(g.Result) == accessor.VerdictIndeterminate {
			rec.Set("accessor", g.ID)
			rec.Set("accessor_class", string(accessor.ClassGateIndeterminate))
			return
		}
	}
}

// noteFindings records each finding's code, rule and key — its identity,
// never its message, detail, hint or literal.
func noteFindings(rec *usagelog.Record, findings []clierr.Finding) {
	if len(findings) == 0 {
		return
	}
	counts := map[string]int{}
	rules := make([]string, 0, len(findings))
	keys := make([]string, 0, len(findings))
	for _, f := range findings {
		counts[f.Code]++
		rules = append(rules, f.Rule)
		keys = append(keys, f.Key)
	}
	rec.Set("finding_counts", counts)
	rec.Set("finding_rules", usagelog.SortedUnique(rules))
	rec.Set("finding_keys", usagelog.SortedUnique(keys))
}

// usageKeys returns m's keys in byte order.
func usageKeys(m map[string]string) []string {
	return slices.Sorted(maps(m))
}
