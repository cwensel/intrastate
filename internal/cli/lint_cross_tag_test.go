package cli

// Cross-tag load-time sugar (`{ from = "<tag>" }`, `eq_tag`, `ne_tag`), end
// to end through `lint`: the sugar expands at load into literal rows, so lint
// over it must say exactly what lint over its hand-unrolled twin says.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// xtcHeader is a state machine whose owned `status` is mirrored into
// `mirror`, whose domain is status's plus two members of its own.
const xtcHeader = `outcomes = ["sync"]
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

[tags.status]
provenance = "owned"
kind = "enum"
domain = ["a", "b", "c"]
single_valued = true
required = true

[tags.mirror]
provenance = "owned"
kind = "enum"
domain = ["a", "b", "c", "unindexed", "none"]
single_valued = true
required = true

[read.state]
role = "state"
path = "flow.state"
keys = ["status", "mirror"]
timeout = "2s"

[write.state]
role = "state"
path = "flow.state"
keys = ["status", "mirror"]
timeout = "2s"
read_back = true

[context.done.match.status]
eq = "c"
`

// xtcSugar is the mirror group in the cross-tag forms: agree, flip, add.
const xtcSugar = `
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

// xtcUnrolled is xtcSugar written out by hand, one rule per status member.
func xtcUnrolled() string {
	var b strings.Builder
	for _, x := range []string{"a", "b", "c"} {
		var rest []string
		for _, m := range []string{"a", "b", "c", "unindexed", "none"} {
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

func TestLintCrossTag_SugarLintsAsItsUnrolledTwin(t *testing.T) {
	sugar := c30LintSrc(t, xtcHeader+xtcSugar)
	twin := c30LintSrc(t, xtcHeader+xtcUnrolled())
	c30Loaded(t, "the cross-tag sugar", sugar)
	c30Loaded(t, "the unrolled twin", twin)

	if sugar.failed != twin.failed || sugar.code != twin.code {
		t.Errorf("lint verdicts differ: sugar failed=%v code=%q, twin failed=%v code=%q",
			sugar.failed, sugar.code, twin.failed, twin.code)
	}
	if got, want := c30ProjSet(sugar.findings), c30ProjSet(twin.findings); !slices.Equal(got, want) {
		t.Errorf("lint findings differ:\n  sugar %v\n  twin  %v", got, want)
	}
	if len(sugar.findings) != len(twin.findings) {
		t.Errorf("sugar reports %d findings and its twin %d", len(sugar.findings), len(twin.findings))
	}
}
