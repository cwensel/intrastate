package cli

// The opt-in usage log (usage.go, internal/cli/usagelog): one NDJSON line
// per covered verb, written only by the binary entry point. These tests
// drive executeLogged — Execute's body without the os.Exit — so each
// exercises the production write path against a temp log file.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cwensel/intrastate/internal/cli/clierr"
	"github.com/cwensel/intrastate/internal/cli/usagelog"
	"github.com/cwensel/intrastate/internal/version"
)

var usageTestTS = time.Date(2026, 12, 4, 10, 0, 0, 0, time.FixedZone("", -5*3600))

// runLogged drives executeLogged with a pinned clock, so `ts` is fixed and
// `elapsed_ms` is 0.
func runLogged(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	prev := usageClock
	usageClock = func() time.Time { return usageTestTS }
	t.Cleanup(func() { usageClock = prev })

	cmd := NewRootCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	err = executeLogged(cmd, args)
	return out.String(), errBuf.String(), err
}

// usageLogTo switches the log on at a fresh temp path and returns it.
func usageLogTo(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	t.Setenv(usagelog.EnvLog, path)
	t.Setenv(usagelog.EnvCaller, "")
	return path
}

// usageLines returns the log's raw lines; an absent file is zero lines.
func usageLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimSuffix(string(raw), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// oneUsageRecord requires exactly one line and decodes it.
func oneUsageRecord(t *testing.T, path string) (map[string]any, string) {
	t.Helper()
	lines := usageLines(t, path)
	if len(lines) != 1 {
		t.Fatalf("usage log holds %d lines; want exactly 1:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("usage line is not one JSON object: %v\n%s", err, lines[0])
	}
	return rec, lines[0]
}

func requireUsageField(t *testing.T, rec map[string]any, key string, want any) {
	t.Helper()
	gotJSON, _ := json.Marshal(rec[key])
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("usage field %q = %s; want %s", key, gotJSON, wantJSON)
	}
}

func requireUsageAbsent(t *testing.T, rec map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if v, held := rec[k]; held {
			t.Errorf("usage field %q is present (%v); want it omitted", k, v)
		}
	}
}

func modelHash(t *testing.T, path string) string {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(src)
	return hex.EncodeToString(sum[:])
}

func TestUsageLog_ResolveWritesGoldenLine(t *testing.T) {
	logPath := usageLogTo(t)
	t.Setenv(usagelog.EnvCaller, "run-7")
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft")

	if _, _, err := runLogged(t, "flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--tag", "profile=mid", "--outcome", "hold", "--as=json"); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	modelJSON, _ := json.Marshal(model)
	versionJSON, _ := json.Marshal(version.Get().Version)
	want := `{"caller":"run-7","elapsed_ms":0,"exit":0,` +
		`"model":` + string(modelJSON) + `,` +
		`"model_sha256":"` + modelHash(t, model) + `",` +
		`"outcome":"hold","rule":"hold-draft","tags":{"profile":"mid"},` +
		`"ts":"2026-12-04T10:00:00-05:00","verb":"flow resolve",` +
		`"version":` + string(versionJSON) + `,"write_keys":["status"]}`

	lines := usageLines(t, logPath)
	if len(lines) != 1 || lines[0] != want {
		t.Errorf("usage log:\n got  %q\n want %q", lines, want)
	}
}

func TestUsageLog_ResolveRefusal(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowAmbiguousModel)
	art := seedArtifact(t, model, "status=draft")

	_, _, err := runLogged(t, "flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--outcome", "advance", "--as=json")
	if clierr.ErrorCode(err) != "flow-ambiguous-match" {
		t.Fatalf("want flow-ambiguous-match; got %v", err)
	}
	ce, _ := err.(*clierr.CLIError)

	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "exit", 2)
	requireUsageField(t, rec, "code", "flow-ambiguous-match")
	requireUsageField(t, rec, "escape_class", "ambiguous_match")
	requireUsageField(t, rec, "finding_counts",
		map[string]int{"flow-ambiguous-match": len(ce.Findings)})
	var rules []string
	for _, f := range ce.Findings {
		rules = append(rules, f.Rule)
	}
	requireUsageField(t, rec, "finding_rules", usagelog.SortedUnique(rules))
	requireUsageAbsent(t, rec, "rule", "escaped", "write_keys")
	if len(rules) < 2 {
		t.Fatalf("an ambiguous match named %d rules; the fixture needs two", len(rules))
	}
}

func TestUsageLog_ResolveEscape(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowEscapeModel)
	art := seedArtifact(t, model, "status=draft")

	if _, _, err := runLogged(t, "flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--outcome", "bail", "--as=json"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "rule", "bail-escape")
	requireUsageField(t, rec, "escaped", true)
	requireUsageField(t, rec, "escape_class", "no_match")
	requireUsageAbsent(t, rec, "code")
}

func TestUsageLog_ResolveAccessorTimeout(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowExpiredTimeoutModel)
	art := newFlowArtifact(t, "expired.artifact")

	_, _, err := runLogged(t, "flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--outcome", "hold", "--as=json")
	if clierr.ErrorCode(err) != "flow-accessor-timeout" {
		t.Fatalf("want flow-accessor-timeout; got %v", err)
	}
	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "exit", 3)
	requireUsageField(t, rec, "code", "flow-accessor-timeout")
	requireUsageField(t, rec, "accessor", "state")
	requireUsageField(t, rec, "accessor_class", "timeout")
}

func TestUsageLog_SetState(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowMVVModel)
	art := newFlowArtifact(t, "state.artifact")

	if _, _, err := runLogged(t, "flow", "set-state", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--write", "status=final", "--clear", "stale", "--as=json"); err != nil {
		t.Fatalf("set-state: %v", err)
	}
	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "verb", "flow set-state")
	requireUsageField(t, rec, "exit", 0)
	requireUsageField(t, rec, "model_sha256", modelHash(t, model))
	requireUsageField(t, rec, "write_keys", []string{"status"})
	requireUsageField(t, rec, "clear_keys", []string{"stale"})
}

func TestUsageLog_InitState(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowMVVModel)
	art := newFlowArtifact(t, "state.artifact")

	if _, _, err := runLogged(t, "flow", "init-state", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art), "--as=json"); err != nil {
		t.Fatalf("init-state: %v", err)
	}
	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "verb", "flow init-state")
	requireUsageField(t, rec, "exit", 0)
	requireUsageField(t, rec, "write_keys", []string{"status"})
}

func TestUsageLog_LintFindingCounts(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowAmbiguousModel)

	stdout, _, err := runLogged(t, "lint", "--model", model, "--as=json")

	var env struct {
		Code     string           `json:"code"`
		Findings []clierr.Finding `json:"findings"`
		Data     struct {
			Findings []clierr.Finding `json:"findings"`
		} `json:"data"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &env); jerr != nil {
		t.Fatalf("lint stdout is not one JSON object: %v\n%s", jerr, stdout)
	}
	findings := append(env.Findings, env.Data.Findings...)
	if len(findings) == 0 {
		t.Fatal("the lint fixture produced no findings; the count oracle would be vacuous")
	}
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Code]++
	}

	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "verb", "lint")
	requireUsageField(t, rec, "exit", clierr.ExitCodeFor(err))
	requireUsageField(t, rec, "model_sha256", modelHash(t, model))
	requireUsageField(t, rec, "finding_counts", counts)
}

func TestUsageLog_OffWritesNothing(t *testing.T) {
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft")
	dir := t.TempDir()
	t.Chdir(dir)

	for _, v := range []string{"", "0", "false", "off", "OFF", "no"} {
		t.Run("value="+v, func(t *testing.T) {
			t.Setenv(usagelog.EnvLog, v)
			_, stderr, err := runLogged(t, "flow", "resolve", "--model", model,
				"--artifact", artifactBinding(flowStateRole, art),
				"--outcome", "hold", "--as=json")
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if stderr != "" {
				t.Errorf("an off switch wrote to stderr: %q", stderr)
			}
		})
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("an off switch created files: %v", entries)
	}
}

// warningCodes returns the codes of the JSON-mode warnings on stderr.
func warningCodes(t *testing.T, stderr string) []string {
	t.Helper()
	var codes []string
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if line == "" {
			continue
		}
		var w struct {
			Level string `json:"level"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal([]byte(line), &w); err != nil {
			t.Fatalf("stderr line is not JSON: %q", line)
		}
		if w.Level == "warning" {
			codes = append(codes, w.Code)
		}
	}
	return codes
}

func TestUsageLog_InvalidSwitchWarnsAndWritesNothing(t *testing.T) {
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft")
	dir := t.TempDir()
	t.Chdir(dir)

	for _, v := range []string{"on", "1", "usage.jsonl", "./usage.jsonl"} {
		t.Run("value="+v, func(t *testing.T) {
			t.Setenv(usagelog.EnvLog, v)
			_, stderr, err := runLogged(t, "flow", "resolve", "--model", model,
				"--artifact", artifactBinding(flowStateRole, art),
				"--outcome", "hold", "--as=json")
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			codes := warningCodes(t, stderr)
			if len(codes) != 1 || codes[0] != codeUsageLogInvalid {
				t.Errorf("warnings = %v; want exactly [%s]", codes, codeUsageLogInvalid)
			}
		})
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("an invalid switch created files: %v", entries)
	}
}

func TestUsageLog_UnwritablePathKeepsResult(t *testing.T) {
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft")
	args := []string{"flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--outcome", "hold", "--as=json"}

	t.Setenv(usagelog.EnvLog, "off")
	offOut, offErr, offRunErr := runLogged(t, args...)

	t.Setenv(usagelog.EnvLog, filepath.Join(t.TempDir(), "missing", "usage.jsonl"))
	out, stderr, err := runLogged(t, args...)

	if out != offOut {
		t.Errorf("an unwritable log changed stdout:\n got  %q\n want %q", out, offOut)
	}
	if clierr.ExitCodeFor(err) != clierr.ExitCodeFor(offRunErr) {
		t.Errorf("an unwritable log changed the exit: %d; want %d",
			clierr.ExitCodeFor(err), clierr.ExitCodeFor(offRunErr))
	}
	if offErr != "" {
		t.Fatalf("baseline stderr is not empty: %q", offErr)
	}
	codes := warningCodes(t, stderr)
	if len(codes) != 1 || codes[0] != codeUsageLogUnwritable {
		t.Errorf("warnings = %v; want exactly [%s]", codes, codeUsageLogUnwritable)
	}
}

func TestUsageLog_ExecuteAndEmitNeverWrites(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft")

	if _, _, err := runCmd(t, "flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--outcome", "hold", "--as=json"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if lines := usageLines(t, logPath); len(lines) != 0 {
		t.Errorf("ExecuteAndEmit wrote %d usage lines; only Execute writes", len(lines))
	}
}

func TestUsageLog_UncoveredVerbsWriteNothing(t *testing.T) {
	logPath := usageLogTo(t)
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft")
	stateBind := artifactBinding(flowStateRole, art)

	for _, args := range [][]string{
		{"flow", "next", "--model", model, "--artifact", stateBind},
		{"flow", "read-state", "--model", model, "--artifact", stateBind,
			"--artifact", artifactBinding(flowOrphanRole, art)},
		{"graph", "--model", model},
		{"version"},
	} {
		if _, _, err := runLogged(t, append(args, "--as=json")...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if lines := usageLines(t, logPath); len(lines) != 0 {
		t.Errorf("uncovered verbs wrote usage lines:\n%s", strings.Join(lines, "\n"))
	}
}

func TestUsageLog_CarriesNoContent(t *testing.T) {
	logPath := usageLogTo(t)

	// An emit value: decision-table answer text.
	dt := writeFlowModel(t, dtModel0010)
	if _, _, err := runLogged(t, "flow", "resolve", "--model", dt,
		"--tag", "a=x", "--tag", "b=p", "--outcome", "decide", "--as=json"); err != nil {
		t.Fatalf("decision-table resolve: %v", err)
	}

	// Artifact content: owned values the readers assembled.
	model := writeFlowModel(t, flowMVVModel)
	art := seedArtifact(t, model, "status=draft", `labels=["a<b","x&y"]`)
	if _, _, err := runLogged(t, "flow", "resolve", "--model", model,
		"--artifact", artifactBinding(flowStateRole, art),
		"--outcome", "hold", "--as=json"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	body, err := os.ReadFile(art)
	if err != nil {
		t.Fatal(err)
	}

	lines := usageLines(t, logPath)
	if len(lines) != 2 {
		t.Fatalf("usage log holds %d lines; want 2", len(lines))
	}
	all := strings.Join(lines, "\n")
	for _, leak := range []string{"alpha", "a<b", "x&y", strings.TrimSpace(string(body))} {
		if strings.Contains(all, leak) {
			t.Errorf("the usage log carries content %q:\n%s", leak, all)
		}
	}
	if !strings.Contains(lines[0], `"rule":"cell-xp"`) {
		t.Errorf("the decision-table line does not name its rule:\n%s", lines[0])
	}
}

// A write that fails after the mutation (here, its read-back) may have
// applied, so the line must still name the keys it was asked to change:
// they are recorded before any writer runs, not after every one succeeds.
func TestUsageLog_FailedWritesKeepRequestedKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"set-state", []string{"flow", "set-state", "--write", "status=final"}},
		{"init-state", []string{"flow", "init-state"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logPath := usageLogTo(t)
			model := writeFlowModel(t, flowReadBackFailModel)
			art := newFlowArtifact(t, "state.artifact")

			args := append(tc.args, "--model", model,
				"--artifact", artifactBinding(flowStateRole, art), "--as=json")
			_, _, err := runLogged(t, args...)
			if clierr.ExitCodeFor(err) != 3 {
				t.Fatalf("want a post-mutation exit-3 refusal; got %v", err)
			}
			rec, _ := oneUsageRecord(t, logPath)
			requireUsageField(t, rec, "exit", 3)
			requireUsageField(t, rec, "write_keys", []string{"status"})
		})
	}
}

// A request refused before the model loads still carries the outcome it
// supplied, so it is told apart from one that supplied none.
func TestUsageLog_ResolveModelFailureKeepsOutcome(t *testing.T) {
	logPath := usageLogTo(t)
	missing := filepath.Join(t.TempDir(), "missing.toml")

	_, _, err := runLogged(t, "flow", "resolve", "--model", missing,
		"--outcome", "hold", "--as=json")
	if err == nil {
		t.Fatal("a missing model resolved")
	}
	rec, _ := oneUsageRecord(t, logPath)
	requireUsageField(t, rec, "outcome", "hold")
	requireUsageField(t, rec, "code", clierr.ErrorCode(err))
}

// An indeterminate gate is an accessor refusal folded into a gate result;
// the line names it. A deny is a decision and names no accessor.
func TestUsageLog_ResolveGateIndeterminateNamesTheGate(t *testing.T) {
	for _, tc := range []struct {
		outcome, code string
		accessor      any
	}{
		{"indeterminate-path", "flow-gate-indeterminate", "indeterminate"},
		{"deny-path", "flow-gate-denied", nil},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			logPath := usageLogTo(t)
			model := writeFlowModel(t, flowGateDenyModel)
			art := seedArtifact(t, model, "status=draft")

			_, _, err := runLogged(t, "flow", "resolve", "--model", model,
				"--artifact", artifactBinding(flowStateRole, art),
				"--outcome", tc.outcome, "--as=json")
			if clierr.ErrorCode(err) != tc.code {
				t.Fatalf("want %s; got %v", tc.code, err)
			}
			rec, _ := oneUsageRecord(t, logPath)
			if tc.accessor == nil {
				requireUsageAbsent(t, rec, "accessor", "accessor_class")
				return
			}
			requireUsageField(t, rec, "accessor", tc.accessor)
			requireUsageField(t, rec, "accessor_class", "gate_indeterminate")
		})
	}
}
