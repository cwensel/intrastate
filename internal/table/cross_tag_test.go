package table_test

// Cross-tag load-time sugar: the copy write `{ from = "<tag>" }` and the
// two-tag guards `eq_tag` / `ne_tag`. Both expand at load into literal rows
// over RDR 0003's closed operator set, so every assertion here is against
// `table.Load`: the sugar must load to the same rows (modulo the expansion
// suffix) as its hand-unrolled twin, and every use outside the fence must
// refuse.

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cwensel/intrastate/internal/table"
)

// xtStatus is the mirrored source's domain.
var xtStatus = []string{"a", "b", "c"}

// xtMirror is the mirror's domain: the source's plus two of its own.
var xtMirror = []string{"a", "b", "c", "unindexed", "none"}

// xtOpts shapes one cross-tag model.
type xtOpts struct {
	// status and mirror replace the default declarations when non-empty.
	status string
	mirror string
	// decls are extra `[tags.*]` blocks; keys are extra OWNED keys the state
	// accessors serve.
	decls string
	keys  []string
	rules string
}

func xtEnum(key string, domain []string) string {
	quoted := make([]string, len(domain))
	for i, m := range domain {
		quoted[i] = `"` + m + `"`
	}
	return "[tags." + key + "]\nprovenance = \"owned\"\nkind = \"enum\"\ndomain = [" +
		strings.Join(quoted, ", ") + "]\nsingle_valued = true\nrequired = true\n"
}

func xtInt(key string, lo, hi int) string {
	return fmt.Sprintf("[tags.%s]\nprovenance = \"owned\"\nkind = \"int\"\nmin = %d\nmax = %d\n"+
		"single_valued = true\nrequired = true\n", key, lo, hi)
}

// xtSrc renders a state machine whose owned `status` is mirrored into
// `mirror`. Its id is `m`, so a row identity reads `m.<rule>#<suffix…>`.
func xtSrc(o xtOpts) string {
	status, mirror := o.status, o.mirror
	if status == "" {
		status = xtEnum("status", xtStatus)
	}
	if mirror == "" {
		mirror = xtEnum("mirror", xtMirror)
	}
	keys := append([]string{"status", "mirror"}, o.keys...)
	quoted := make([]string, len(keys))
	for i, k := range keys {
		quoted[i] = `"` + k + `"`
	}
	list := "[" + strings.Join(quoted, ", ") + "]"
	return `outcomes = ["sync"]
terminal = ["done"]

[model]
id = "m"
version = 1

[initial]
status = "a"
mirror = "none"

[tags.recognized]
provenance = "recognized"
kind = "enum"
single_valued = true
required = true

` + status + "\n" + mirror + "\n" + o.decls + `
[read.state]
role = "state"
path = "flow.state"
keys = ` + list + `
timeout = "2s"

[write.state]
role = "state"
path = "flow.state"
keys = ` + list + `
timeout = "2s"
read_back = true

[context.done.match.status]
eq = "c"

` + o.rules
}

// xtSugarRules is the mirror group written with the cross-tag forms: four
// rules — the agreeing rows, the flip, and the add — where the unrolled
// table needs one row per source member for each.
const xtSugarRules = `
[[rule]]
id = "agree"
advance = false
[rule.match.recognized]
eq = "sync"
[rule.guard.all.mirror]
eq_tag = "status"
[rule.emit]
op = "none"

[[rule]]
id = "flip"
[rule.match.recognized]
eq = "sync"
[rule.guard.all.mirror]
ne_tag = "status"
[rule.guard.unless.mirror]
in = ["unindexed", "none"]
[rule.write]
mirror = { from = "status" }

[[rule]]
id = "add"
[rule.match.recognized]
eq = "sync"
[rule.guard.all.mirror]
in = ["unindexed", "none"]
[rule.write]
mirror = { from = "status" }
`

// xtUnrolledRules is xtSugarRules' hand-unrolled twin: one literal rule per
// source member, named `<rule>-<member>`.
func xtUnrolledRules() string {
	var b strings.Builder
	for _, x := range xtStatus {
		var rest []string
		for _, m := range xtMirror {
			if m != x {
				rest = append(rest, `"`+m+`"`)
			}
		}
		fmt.Fprintf(&b, `
[[rule]]
id = "agree-%[1]s"
advance = false
[rule.match.recognized]
eq = "sync"
[rule.guard.all.status]
eq = "%[1]s"
[rule.guard.all.mirror]
eq = "%[1]s"
[rule.emit]
op = "none"

[[rule]]
id = "flip-%[1]s"
[rule.match.recognized]
eq = "sync"
[rule.guard.all.status]
eq = "%[1]s"
[rule.guard.all.mirror]
in = [%[2]s]
[rule.guard.unless.mirror]
in = ["unindexed", "none"]
[rule.write]
mirror = "%[1]s"

[[rule]]
id = "add-%[1]s"
[rule.match.recognized]
eq = "sync"
[rule.guard.all.status]
eq = "%[1]s"
[rule.guard.all.mirror]
in = ["unindexed", "none"]
[rule.write]
mirror = "%[1]s"
`, x, strings.Join(rest, ", "))
	}
	return b.String()
}

func xtLoad(t *testing.T, what, src string) *table.Model {
	t.Helper()

	m, err := table.Load([]byte(src), "inline-cross-tag.toml")
	if err != nil {
		t.Fatalf("%s must LOAD; the loader refused: %v\n--- source ---\n%s", what, err, src)
	}
	return m
}

func xtRefusal(t *testing.T, what, src string, want table.Category, needles ...string) {
	t.Helper()

	f := s30Refusal(t, what, src)
	s30RequireCategory(t, what, f, want)
	s30Contains(t, what, f.Detail, needles...)
}

// xtRowKey names a row by its authored content, its rule id and suffix
// folded into the unrolled twin's `<rule>-<member>` spelling.
func xtRowKey(r table.Row) string {
	return strings.Join(append([]string{r.RuleID}, r.Suffix...), "-")
}

// xtRowBody renders everything a row carries other than its identity.
func xtRowBody(r table.Row) string {
	return fmt.Sprintf("outcome=%s atoms=%v writes=%v next=%v owned=%v emit=%v gate=%v escape=%v",
		r.Outcome, r.Atoms, r.Writes, r.NextTags, r.RequiresOwned, r.Emit, r.Gate, r.Escape)
}

func xtRows(m *table.Model) map[string]string {
	out := map[string]string{}
	for _, r := range m.Rows {
		out[xtRowKey(r)] = xtRowBody(r)
	}
	return out
}

// The sugar loads to the same literal rows as its hand-unrolled twin, modulo
// the expansion suffix, which is the source cell.
func TestCrossTag_SugarLoadsToItsUnrolledTwin(t *testing.T) {
	sugar := xtLoad(t, "the cross-tag sugar", xtSrc(xtOpts{rules: xtSugarRules}))
	twin := xtLoad(t, "the unrolled twin", xtSrc(xtOpts{rules: xtUnrolledRules()}))

	got, want := xtRows(sugar), xtRows(twin)
	if len(got) != 9 || len(got) != len(want) {
		t.Fatalf("the sugar expands to %d rows and its twin to %d; want 9 each\nsugar: %v",
			len(got), len(want), slices.Sorted(mapKeys(got)))
	}
	for key, body := range want {
		if got[key] != body {
			t.Errorf("row %s:\n  sugar %s\n  twin  %s", key, got[key], body)
		}
	}

	// The suffix is the source cell, one element per row.
	for _, r := range sugar.Rows {
		if len(r.Suffix) != 1 || !slices.Contains(xtStatus, r.Suffix[0]) {
			t.Errorf("row %s carries suffix %v; want one source cell", r.Identity(), r.Suffix)
		}
	}
}

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// The cells are the source members the row's positive atoms admit; `unless`
// is not consulted, and a match `in` on the source narrows the cells and is
// rewritten per row to `match eq`, as a step's is.
func TestCrossTag_CellsAreTheAdmittedSourceMembers(t *testing.T) {
	src := xtSrc(xtOpts{rules: `
[[rule]]
id = "copy"
[rule.match.recognized]
eq = "sync"
[rule.match.status]
in = ["a", "b"]
[rule.guard.unless.status]
eq = "a"
[rule.write]
mirror = { from = "status" }
`})
	m := xtLoad(t, "a copy narrowed by a match in", src)
	if got, want := s30RowIDs(m, "copy"), []string{"m.copy#a", "m.copy#b"}; !slices.Equal(got, want) {
		t.Fatalf("the copy expands to %v; want %v", got, want)
	}
	row := s30Row(t, m, "m.copy#b")
	if got := s30Value(t, "copy#b write", row.Writes, "mirror"); got != "b" {
		t.Errorf("copy#b writes mirror = %q; want b", got)
	}
	want := table.Atom{Key: "status", Block: table.BlockMatch, Operator: "eq", Literal: []string{"b"}}
	if !slices.ContainsFunc(row.Atoms, func(a table.Atom) bool { return fmt.Sprint(a) == fmt.Sprint(want) }) {
		t.Errorf("copy#b atoms %v; want the rewritten %v", row.Atoms, want)
	}
	for _, a := range row.Atoms {
		if a.Key == "status" && a.Operator == "in" {
			t.Errorf("copy#b still carries the subsumed match in: %v", a)
		}
	}
}

// Both tags may be two-bound ints; `ne_tag` renders the complement as an `in`
// over the target's remaining members.
func TestCrossTag_BoundedIntOperands(t *testing.T) {
	src := xtSrc(xtOpts{
		decls: xtInt("level", 0, 2) + "\n" + xtInt("shadow", 0, 3),
		keys:  []string{"level", "shadow"},
		rules: `
[[rule]]
id = "lift"
[rule.match.recognized]
eq = "sync"
[rule.guard.all.shadow]
ne_tag = "level"
[rule.write]
shadow = { from = "level" }
`,
	})
	m := xtLoad(t, "an int copy", src)
	if got, want := s30RowIDs(m, "lift"), []string{"m.lift#0", "m.lift#1", "m.lift#2"}; !slices.Equal(got, want) {
		t.Fatalf("the int copy expands to %v; want %v", got, want)
	}
	row := s30Row(t, m, "m.lift#1")
	if got := s30Value(t, "lift#1 write", row.Writes, "shadow"); got != "1" {
		t.Errorf("lift#1 writes shadow = %q; want 1", got)
	}
	want := fmt.Sprint(table.Atom{Key: "shadow", Block: table.BlockAll, Operator: "in", Literal: []string{"0", "2", "3"}})
	if !slices.ContainsFunc(row.Atoms, func(a table.Atom) bool { return fmt.Sprint(a) == want }) {
		t.Errorf("lift#1 atoms %v; want %s", row.Atoms, want)
	}
}

// Every use outside the fence refuses at load.
func TestCrossTag_OutOfFenceUsesRefuse(t *testing.T) {
	rule := func(body string) string {
		return "\n[[rule]]\nid = \"r\"\n[rule.match.recognized]\neq = \"sync\"\n" + body
	}
	set := "[tags.labels]\nprovenance = \"owned\"\nkind = \"set\"\nelements = [\"a\", \"b\"]\n"
	open := "[tags.count]\nprovenance = \"owned\"\nkind = \"int\"\nmin = 0\nsingle_valued = true\n"
	// decide renders a non-advancing rule, so a guard needs no write block.
	decide := func(body string) string {
		return "\n[[rule]]\nid = \"r\"\nadvance = false\n[rule.match.recognized]\neq = \"sync\"\n" +
			body + "[rule.emit]\nop = \"none\"\n"
	}

	for _, tc := range []struct {
		name    string
		opts    xtOpts
		want    table.Category
		needles []string
	}{
		{"eq_tag under match", xtOpts{rules: rule("[rule.match.mirror]\neq_tag = \"status\"\n" +
			"[rule.write]\nstatus = \"a\"\n")}, table.CatMalformedPredicateAtom, []string{"eq_tag", "guard.all"}},
		{"eq_tag under guard.unless", xtOpts{rules: rule("[rule.guard.unless.mirror]\neq_tag = \"status\"\n" +
			"[rule.write]\nstatus = \"a\"\n")}, table.CatMalformedPredicateAtom, []string{"eq_tag", "guard.all"}},
		{"ne_tag under guard.unless", xtOpts{rules: rule("[rule.guard.unless.mirror]\nne_tag = \"status\"\n" +
			"[rule.write]\nstatus = \"a\"\n")}, table.CatMalformedPredicateAtom, []string{"ne_tag", "guard.all"}},
		{"lt_tag", xtOpts{rules: rule("[rule.guard.all.mirror]\nlt_tag = \"status\"\n" +
			"[rule.write]\nstatus = \"a\"\n")}, table.CatMalformedPredicateAtom, []string{"unknown operator"}},
		{"in_tag", xtOpts{rules: rule("[rule.guard.all.mirror]\nin_tag = \"status\"\n" +
			"[rule.write]\nstatus = \"a\"\n")}, table.CatMalformedPredicateAtom, []string{"unknown operator"}},
		{"source domain not a subset", xtOpts{rules: rule("[rule.write]\nstatus = { from = \"mirror\" }\n")},
			table.CatMalformedTagDeclaration, []string{"unindexed", "domain"}},
		{"int source bound not within", xtOpts{decls: xtInt("level", 0, 5) + "\n" + xtInt("shadow", 0, 3),
			keys: []string{"level", "shadow"}, rules: rule("[rule.write]\nshadow = { from = \"level\" }\n")},
			table.CatMalformedTagDeclaration, []string{"{0..5}", "{0..3}"}},
		{"<clear> as a from source", xtOpts{rules: rule("[rule.write]\nmirror = { from = \"<clear>\" }\n")},
			table.CatReservedTagValue, []string{"<clear>"}},
		{"<clear> as an eq_tag operand", xtOpts{rules: decide("[rule.guard.all.mirror]\neq_tag = \"<clear>\"\n")},
			table.CatReservedTagValue, []string{"<clear>"}},
		{"set-valued from source", xtOpts{decls: set, keys: []string{"labels"},
			rules: rule("[rule.write]\nmirror = { from = \"labels\" }\n")},
			table.CatMalformedTagDeclaration, []string{"int", "enum"}},
		{"set-valued eq_tag operand", xtOpts{decls: set, keys: []string{"labels"},
			rules: decide("[rule.guard.all.mirror]\neq_tag = \"labels\"\n")},
			table.CatMalformedPredicateAtom, []string{"int", "enum"}},
		{"unbounded int from source", xtOpts{decls: open + "\n" + xtInt("shadow", 0, 3), keys: []string{"count", "shadow"},
			rules: rule("[rule.write]\nshadow = { from = \"count\" }\n")},
			table.CatMalformedTagDeclaration, []string{"min", "max"}},
		{"unbounded int ne_tag operand", xtOpts{decls: open + "\n" + xtInt("shadow", 0, 3), keys: []string{"count", "shadow"},
			rules: decide("[rule.guard.all.shadow]\nne_tag = \"count\"\n")},
			table.CatMalformedPredicateAtom, []string{"min", "max"}},
		{"undeclared from source", xtOpts{rules: rule("[rule.write]\nmirror = { from = \"ghost\" }\n")},
			table.CatUnknownTag, []string{"ghost"}},
		{"undeclared eq_tag operand", xtOpts{rules: decide("[rule.guard.all.mirror]\neq_tag = \"ghost\"\n")},
			table.CatUnknownTag, []string{"ghost"}},
		{"recognized as an operand", xtOpts{rules: decide("[rule.guard.all.mirror]\neq_tag = \"recognized\"\n")},
			table.CatMalformedPredicateAtom, []string{"recognized"}},
		{"a tag compared with itself", xtOpts{rules: decide("[rule.guard.all.mirror]\nne_tag = \"mirror\"\n")},
			table.CatMalformedPredicateAtom, []string{"itself"}},
		{"a tag copied from itself", xtOpts{rules: rule("[rule.write]\nmirror = { from = \"mirror\" }\n")},
			table.CatMalformedTagDeclaration, []string{"itself"}},
		{"mixed kinds", xtOpts{decls: xtInt("shadow", 0, 3), keys: []string{"shadow"},
			rules: rule("[rule.write]\nshadow = { from = \"status\" }\n")},
			table.CatMalformedTagDeclaration, []string{"kind"}},
		{"an operand that is not a tag key", xtOpts{rules: decide("[rule.guard.all.mirror]\neq_tag = 1\n")},
			table.CatMalformedPredicateAtom, []string{"tag key"}},
		{"from beside a second key", xtOpts{rules: rule("[rule.write]\nmirror = { from = \"status\", step = 1 }\n")},
			table.CatMalformedTagDeclaration, []string{"from", "step"}},
		{"from that is not a string", xtOpts{rules: rule("[rule.write]\nmirror = { from = 1 }\n")},
			table.CatMalformedTagDeclaration, []string{"from"}},
		{"a key both copied and cleared", xtOpts{rules: "\n[[rule]]\nid = \"r\"\nclear = [\"mirror\"]\n" +
			"[rule.match.recognized]\neq = \"sync\"\n[rule.write]\nmirror = { from = \"status\" }\n"},
			table.CatMalformedTagDeclaration, []string{"clear"}},
		{"a source the rule also steps", xtOpts{rules: rule("[rule.guard.all.status]\neq = \"a\"\n" +
			"[rule.write]\nstatus = { step = 1 }\nmirror = { from = \"status\" }\n")},
			table.CatMalformedTagDeclaration, []string{"step"}},
		{"an admitted cell outside the eq_tag target", xtOpts{mirror: xtEnum("mirror", []string{"a", "b", "none"}),
			rules: decide("[rule.guard.all.mirror]\neq_tag = \"status\"\n")},
			table.CatMalformedPredicateAtom, []string{`"c"`, "guard.all"}},
		{"a copy admitting no cell", xtOpts{rules: rule("[rule.match.status]\neq = \"b\"\n" +
			"[rule.guard.all.status]\nin = [\"a\"]\n[rule.write]\nmirror = { from = \"status\" }\n")},
			table.CatMalformedTagDeclaration, []string{"no cell"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			xtRefusal(t, tc.name, xtSrc(tc.opts), tc.want, tc.needles...)
		})
	}

	// The admitted twin every refusal above differs from.
	xtLoad(t, "the cross-tag sugar", xtSrc(xtOpts{rules: xtSugarRules}))
}
