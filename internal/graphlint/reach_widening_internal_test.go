package graphlint

// The in-place widening arm of `reach` is unreachable, and this file is the
// home of that property (RDR 0021 A2, RDR 0022 A1).
//
// `indexOf` returns a node only when `subsumes` holds: the same key set,
// and value sets covering the newcomer's. A join over such a pair unions
// nothing new, so `merged.key() == nodes[j].key()` holds and the guard
// skips the `nodes[j] = merged` re-queue every time. Every node is therefore
// expanded at its final width, which is why `ReachGraph` can recover the
// edges by re-walking the settled nodes and name exactly the edges the
// traversal took. Relax `indexOf` to anything that does not cover (a
// presence-footprint match, say) and the arm goes live: a node widens after
// its successors were computed, and the post-fixpoint recovery becomes an
// over-approximation of the traversal.

import (
	"slices"
	"testing"

	"github.com/cwensel/intrastate/internal/table"
)

// wideningConsequence is what a failure here costs, named in every message.
const wideningConsequence = "the in-place widening arm of reach is live, so " +
	"ReachGraph's post-fixpoint edge recovery over-approximates the " +
	"traversal; RDR 0021 A2 (and the RDR 0022 A1 precedent) must be " +
	"re-verified"

// subsets returns every subset of universe in mask order, the empty one
// included.
func subsets(universe []string) [][]string {
	var out [][]string
	for mask := 0; mask < 1<<len(universe); mask++ {
		var s []string
		for i, v := range universe {
			if mask&(1<<i) != 0 {
				s = append(s, v)
			}
		}
		out = append(out, s)
	}
	return out
}

// nodeUniverse is every canonical node over the keys {a,b,c}, each held key
// carrying its own non-empty value set drawn from {x,y,OpaqueValue}.
func nodeUniverse() []Node {
	var valueSets [][]string
	for _, s := range subsets([]string{"x", "y", OpaqueValue}) {
		if len(s) > 0 {
			valueSets = append(valueSets, canonicalValues(s))
		}
	}
	var out []Node
	for _, keys := range subsets([]string{"a", "b", "c"}) {
		// Assign a value set to each key independently: an odometer over
		// len(keys) digits in base len(valueSets).
		digits := make([]int, len(keys))
		for {
			n := Node{Values: map[string][]string{}}
			for i, k := range keys {
				n.Values[k] = slices.Clone(valueSets[digits[i]])
			}
			out = append(out, n)
			i := 0
			for ; i < len(digits); i++ {
				digits[i]++
				if digits[i] < len(valueSets) {
					break
				}
				digits[i] = 0
			}
			if i == len(digits) {
				break
			}
		}
	}
	return out
}

func sameKeySet(a, b Node) bool {
	if len(a.Values) != len(b.Values) {
		return false
	}
	for k := range a.Values {
		if _, ok := b.Values[k]; !ok {
			return false
		}
	}
	return true
}

// matcher is `indexOf`'s shape: the position of the node a successor folds
// into, or -1 when it folds into none.
type matcher func(nodes []Node, want Node) int

// widensOnFold reports whether want folds, under match, into the one-node
// list {n}, and whether that fold's join changes n's key: the condition
// under which `reach` would run its in-place widening arm.
func widensOnFold(match matcher, n, want Node) (folds, widens bool) {
	if match([]Node{n}, want) != 0 {
		return false, false
	}
	return true, joinNodes(n, want).key() != n.key()
}

// byFootprint is the relaxation the property forbids: a match on presence
// footprint alone, ignoring value coverage.
func byFootprint(nodes []Node, want Node) int {
	for i, n := range nodes {
		if presenceKey(n) == presenceKey(want) {
			return i
		}
	}
	return -1
}

// TestReachWideningArm_AFoldNeverWidensTheNodeItFoldsInto is the lemma, over
// every pair of canonical nodes: whenever `indexOf` folds want into n, the
// join `joinNodes(n, want)` keeps n's key, so the arm's key-equal guard
// skips. It holds because `indexOf` folds only where `subsumes` does. The
// sweep includes mismatched key sets, none of which may fold.
func TestReachWideningArm_AFoldNeverWidensTheNodeItFoldsInto(t *testing.T) {
	universe := nodeUniverse()
	var folding, mismatched int
	for _, n := range universe {
		for _, want := range universe {
			folds, widens := widensOnFold(indexOf, n, want)
			if !sameKeySet(n, want) {
				mismatched++
				if folds {
					t.Fatalf("indexOf folds %q into %q across different key sets; "+
						"a node holding another key set is a different owned-state",
						want.key(), n.key())
				}
				continue
			}
			if !folds {
				continue
			}
			folding++
			if widens {
				t.Fatalf("indexOf folds %q into %q and the join widens it to %q: %s",
					want.key(), n.key(), joinNodes(n, want).key(), wideningConsequence)
			}
		}
	}
	if folding == 0 || mismatched == 0 {
		t.Fatalf("the sweep is vacuous: %d folding pairs, %d mismatched key-set pairs",
			folding, mismatched)
	}
}

// TestReachWideningArm_NodesAreNeverWidenedAfterTheyAreAppended runs `reach`
// over fixtures that force subsumption folds and cycles, and requires the
// settled node set to be append-only: the root is the declared initial
// assignment, and every later node is, key for key, a successor of an
// earlier node as `successorsOf` produced it. A node the arm widened would be
// a join no single expansion produces. Replaying `successorsOf` over the
// settled nodes, every successor then folds key-equal into a settled node.
func TestReachWideningArm_NodesAreNeverWidenedAfterTheyAreAppended(t *testing.T) {
	var folds int
	for _, f := range wideningFixtures() {
		t.Run(f.name, func(t *testing.T) {
			nodes, complete := reach(f.model)
			if !complete {
				t.Fatal("the fixture must settle under the node ceiling")
			}

			root := Node{Values: map[string][]string{}}
			for _, tv := range f.model.Initial {
				root.Values[tv.Key] = heldValues(f.model, tv.Key, tv.Value)
			}
			if nodes[0].key() != root.key() {
				t.Fatalf("the root settled as %q, not its initial %q: %s",
					nodes[0].key(), root.key(), wideningConsequence)
			}
			for i := 1; i < len(nodes); i++ {
				minted := false
				for p := 0; p < i && !minted; p++ {
					for _, next := range successorsOf(f.model, nodes[p]) {
						if next.key() == nodes[i].key() {
							minted = true
							break
						}
					}
				}
				if !minted {
					t.Fatalf("settled node %q is no earlier node's successor, so it "+
						"was widened after it was appended: %s",
						nodes[i].key(), wideningConsequence)
				}
			}

			for _, src := range nodes {
				for _, next := range successorsOf(f.model, src) {
					j := indexOf(nodes, next)
					if j < 0 {
						t.Fatalf("successor %q of settled node %q folds into no settled node",
							next.key(), src.key())
					}
					folds++
					if got := joinNodes(nodes[j], next).key(); got != nodes[j].key() {
						t.Fatalf("successor %q of %q folds into %q and widens it to %q: %s",
							next.key(), src.key(), nodes[j].key(), got, wideningConsequence)
					}
				}
			}
		})
	}
	if folds == 0 {
		t.Fatal("no successor folded into a settled node; the replay is vacuous")
	}
}

// TestReachWideningArm_AFootprintMatcherWouldWiden is the red control: both
// checks above see a live arm. Matching on presence footprint alone folds a
// successor into a node that does not cover it, so the pairwise sweep and a
// replay over the cycle fixture's settled nodes each find a key-changing
// join.
func TestReachWideningArm_AFootprintMatcherWouldWiden(t *testing.T) {
	t.Run("pairwise sweep", func(t *testing.T) {
		universe := nodeUniverse()
		for _, n := range universe {
			for _, want := range universe {
				if _, widens := widensOnFold(byFootprint, n, want); widens {
					return
				}
			}
		}
		t.Fatal("a footprint matcher widened no node in the sweep, so the sweep " +
			"cannot tell a live widening arm from a dead one")
	})

	t.Run("cycle replay", func(t *testing.T) {
		m := cycleFixture()
		nodes, complete := reach(m)
		if !complete {
			t.Fatal("the fixture must settle under the node ceiling")
		}
		for _, src := range nodes {
			for _, next := range successorsOf(m, src) {
				j := byFootprint(nodes, next)
				if j >= 0 && joinNodes(nodes[j], next).key() != nodes[j].key() {
					return
				}
			}
		}
		t.Fatal("a footprint matcher produced no key-changing join over the cycle " +
			"fixture, so the replay cannot tell a live widening arm from a dead one")
	})
}

type wideningFixture struct {
	name  string
	model *table.Model
}

func ownedEnum(domain ...string) table.TagDecl {
	return table.TagDecl{
		Provenance:   table.ProvenanceOwned,
		Kind:         "enum",
		Domain:       domain,
		SingleValued: true,
	}
}

func matchEq(key, literal string) table.Atom {
	return table.Atom{Key: key, Block: table.BlockMatch, Operator: "eq", Literal: []string{literal}}
}

func assign(key string, values ...string) table.TagValue {
	return table.TagValue{Key: key, Value: values}
}

func rule(id string, atoms []table.Atom, writes ...table.TagValue) table.Row {
	return table.Row{RuleID: id, Atoms: atoms, Writes: writes}
}

// cycleFixture is the shape of the export suite's widened cycle: `ab`
// moves a to b, `bc` moves b to c, and `ca`/`cb` send c back to a and b,
// which `successorsOf` joins into merged nodes that later successors fold
// into.
func cycleFixture() *table.Model {
	return &table.Model{
		ID:      "cycle",
		Tags:    map[string]table.TagDecl{"s": ownedEnum("a", "b", "c")},
		Initial: []table.TagValue{assign("s", "a")},
		Rows: []table.Row{
			rule("ab", []table.Atom{matchEq("s", "a")}, assign("s", "b")),
			rule("bc", []table.Atom{matchEq("s", "b")}, assign("s", "c")),
			rule("ca", []table.Atom{matchEq("s", "c")}, assign("s", "a")),
			rule("cb", []table.Atom{matchEq("s", "c")}, assign("s", "b")),
		},
	}
}

// wideningFixtures are the shapes that would widen a node in place if
// anything could: an intra-call join folding into an existing node, a
// merged node enabling a row no pre-merge node does, two routes converging
// on one footprint with different values, a cycle back into an expanded
// node, and a two-key cycle.
func wideningFixtures() []wideningFixture {
	return []wideningFixture{
		{"subsumption merge", &table.Model{
			ID:      "merge",
			Tags:    map[string]table.TagDecl{"k": ownedEnum("a", "b", "c"), "p": ownedEnum("p0", "p1")},
			Initial: []table.TagValue{assign("p", "p0")},
			Rows: []table.Row{
				rule("wa", []table.Atom{matchEq("p", "p0")}, assign("k", "a")),
				rule("wb", []table.Atom{matchEq("p", "p0")}, assign("k", "b")),
			},
		}},
		{"merged node enables a row", &table.Model{
			ID:      "enable",
			Tags:    map[string]table.TagDecl{"k": ownedEnum("a", "b"), "p": ownedEnum("p0", "p1", "p2")},
			Initial: []table.TagValue{assign("p", "p0")},
			Rows: []table.Row{
				rule("t1", []table.Atom{matchEq("p", "p0")}, assign("p", "p1")),
				rule("ka", []table.Atom{matchEq("p", "p1")}, assign("k", "a")),
				rule("kb", []table.Atom{matchEq("p", "p1")}, assign("k", "b")),
				rule("trap", []table.Atom{matchEq("k", "b"), matchEq("p", "p1")}, assign("p", "p2")),
			},
		}},
		{"converging routes", &table.Model{
			ID: "converge",
			Tags: map[string]table.TagDecl{
				"k": ownedEnum("a", "b"),
				"g": ownedEnum("g0", "g1"),
				"p": ownedEnum("p0", "p1"),
			},
			Initial: []table.TagValue{assign("p", "p0")},
			Rows: []table.Row{
				rule("ra", []table.Atom{matchEq("p", "p0")}, assign("k", "a")),
				rule("rp", []table.Atom{matchEq("p", "p0")}, assign("p", "p1")),
				rule("rb", []table.Atom{matchEq("p", "p1")}, assign("k", "b"), assign("p", "p0")),
				rule("trap", []table.Atom{matchEq("k", "b"), matchEq("p", "p0")}, assign("g", "g1")),
			},
		}},
		{"cycle into an expanded node", &table.Model{
			ID:      "rewiden",
			Tags:    map[string]table.TagDecl{"k": ownedEnum("a", "b", "c")},
			Initial: []table.TagValue{assign("k", "a")},
			Rows: []table.Row{
				rule("toB", []table.Atom{matchEq("k", "a")}, assign("k", "b")),
				rule("toC", []table.Atom{matchEq("k", "b")}, assign("k", "c")),
				rule("back", []table.Atom{matchEq("k", "c")}, assign("k", "a")),
				rule("onlyC", []table.Atom{matchEq("k", "c")}, assign("k", "b")),
			},
		}},
		{"two-key cycle", &table.Model{
			ID:      "twokey",
			Tags:    map[string]table.TagDecl{"j": ownedEnum("1", "2"), "k": ownedEnum("x", "y")},
			Initial: []table.TagValue{assign("j", "1"), assign("k", "x")},
			Rows: []table.Row{
				rule("w2", []table.Atom{matchEq("j", "1")}, assign("j", "2")),
				rule("wy", []table.Atom{matchEq("j", "2")}, assign("k", "y")),
				rule("w1", []table.Atom{matchEq("k", "y")}, assign("j", "1")),
				rule("trapJ", []table.Atom{matchEq("j", "2"), matchEq("k", "y")}, assign("k", "x")),
			},
		}},
		{"widened cycle", cycleFixture()},
	}
}
