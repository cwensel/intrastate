package graphlint

import (
	"slices"
	"strings"

	"github.com/cwensel/intrastate/internal/table"
)

// Edge is one reachability edge: the rule that traverses it, and the node
// keys of the owned-states it leaves and arrives at.
//
// The identity is the whole `(From, To, Rule)` triple (`0021:D-identity`).
// From and To are node keys — the same rendering `NodeKey` publishes — so
// an edge is self-contained against the node set travelling beside it.
type Edge struct {
	From string
	To   string
	Rule string
}

// NodeKey renders a node's canonical identity, the injective rendering the
// traversal keys its fixpoint on.
//
// It exists because the key is what an exporter must publish as a node's
// id, and the rendering is `key`'s alone: a second one in another package
// would have to re-derive the escaping, and two renderings that drift make
// the exported edge endpoints stop naming the exported nodes.
func NodeKey(n Node) string { return n.key() }

// ReachGraph runs the owned-state traversal and returns the reachable node
// set, the edges between those nodes, and whether the traversal completed
// under the published node ceiling.
//
// It is the sibling `Reach` cannot be: `Reach` discards both the edges and
// the `complete` bool, and widening it would change a shipped signature
// (`0021:C4`, A8). Both functions reach the ONE private `reach` fixpoint,
// so the exported relation is the same relation lint certifies rather than
// a second traversal that could drift from it.
//
// The edges are recovered over the SETTLED node set rather than recorded
// during the traversal. Recovery equals the traversal's own edges because no
// node widens after it is expanded (`reach`'s in-place widening arm is
// unreachable, pinned by TestReachWideningArm_*), so re-walking the settled
// nodes reproduces each expansion and names every endpoint by the key of the
// node it folds into. The walk runs the
// same `successorsOf` the fixpoint does, so no second traversal semantics
// is introduced — it enumerates, it does not explore.
//
// An incomplete traversal returns what it found with `complete` false. The
// caller reports the ceiling; this function never returns a partial graph
// as though it were whole.
func ReachGraph(m *table.Model) (nodes []Node, edges []Edge, complete bool) {
	nodes, complete = reach(m)

	// Every endpoint must resolve to a node the caller also receives, so the
	// index is built over the settled set and a successor that subsumes into
	// an existing node is named by THAT node's key.
	edges = []Edge{}
	for _, src := range nodes {
		from := src.key()
		// The per-row successors are JOINED by presence footprint first,
		// exactly as `successorsOf` joins them, because that join is what
		// produced the settled node. Resolving a row's raw successor
		// individually names whichever settled node subsumes it — and the
		// narrow singleton is appended before the widened join, so a cycle
		// re-entering an already-widened node would target the singleton and
		// leave the merged node with no incoming edge (A2's equality bar).
		// The rules are retained per joined successor: two rules reaching one
		// node are two edges.
		for _, j := range joinedEdgesFrom(m, src) {
			at := indexOf(nodes, j.to)
			if at < 0 {
				// The successor settled into no node in the fixpoint's final
				// set. It cannot be published as an endpoint without naming a
				// node the document does not carry, so the edge is dropped
				// rather than dangled.
				continue
			}
			for _, rule := range j.rules {
				edges = append(edges, Edge{
					From: from,
					To:   nodes[at].key(),
					Rule: rule,
				})
			}
		}
	}

	slices.SortFunc(edges, compareEdges)
	edges = slices.Compact(edges)
	return nodes, edges, complete
}

// producedEdge pairs a successor node with the rule that produced it.
type producedEdge struct {
	to   Node
	rule string
}

// edgesFrom enumerates the edges leaving one node, each labelled with the
// rule id that traverses it.
//
// It mirrors `successorsOf`'s admission rules exactly — an ESCAPE row is
// skipped before satisfiability is asked, and a non-escape row whose match
// pattern over owned tags is unsatisfiable in the source is not an edge —
// but keeps the rule id `successorsOf` drops when it joins successors by
// presence footprint. Two rules reaching one successor are two EDGES even
// though they are one node, which is what lets a reader see which rule
// traverses which transition.
//
// The escape skip is what makes the exported relation EQUAL to the one the
// fixpoint took, not merely a plausible superset: `Reach`'s contract fixes
// an edge as a normalized NON-ESCAPE row, so admitting an escape row as a
// self-loop here would publish a transition the traversal never took (A2's
// equality bar, and the verb/lint drift `0021:C4` makes structural).
func edgesFrom(m *table.Model, src Node) []producedEdge {
	var out []producedEdge
	for _, row := range m.Rows {
		if row.Kind() == table.KindEscape {
			continue
		}
		if !matchSatisfiable(m, src, row) {
			continue
		}
		out = append(out, producedEdge{to: successor(m, src, row), rule: row.RuleID})
	}
	return out
}

// joinedEdge is one settled successor of a node, with every rule id that
// reaches it.
type joinedEdge struct {
	to    Node
	rules []string
}

// joinedEdgesFrom groups one node's produced edges by presence footprint,
// mirroring `successorsOf`'s join exactly, and keeps each joined successor's
// rule ids.
//
// It exists because `edgesFrom` deliberately does NOT join — it keeps the raw
// per-row successor so the rule id survives — and the fixpoint settled on the
// JOINED node. Publishing a row's raw successor makes the exported relation
// name whichever settled node subsumes it, which for a cycle re-entering an
// already-widened node is the narrower singleton, not the node the traversal
// reached. A2 fixes the bar at "EXACTLY the edges the traversal itself took —
// equality, not plausibility", so the join runs on this side too.
func joinedEdgesFrom(m *table.Model, src Node) []joinedEdge {
	index := map[string]int{}
	var out []joinedEdge
	for _, e := range edgesFrom(m, src) {
		id := presenceKey(e.to)
		if at, seen := index[id]; seen {
			out[at].to = joinNodes(out[at].to, e.to)
			if !slices.Contains(out[at].rules, e.rule) {
				out[at].rules = append(out[at].rules, e.rule)
			}
			continue
		}
		index[id] = len(out)
		out = append(out, joinedEdge{to: e.to, rules: []string{e.rule}})
	}
	return out
}

// compareEdges is C2's edge order: (from, to, rule), so construction order
// is unobservable on the wire.
func compareEdges(a, b Edge) int {
	if c := strings.Compare(a.From, b.From); c != 0 {
		return c
	}
	if c := strings.Compare(a.To, b.To); c != 0 {
		return c
	}
	return strings.Compare(a.Rule, b.Rule)
}
