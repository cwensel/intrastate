package table

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/cwensel/intrastate/internal/resolve"
)

// Cross-tag sugar: a write that copies one tag's value into another, and a
// guard that compares two tags. Both are LOAD-TIME forms, expanded the way a
// `{ step = <n> }` write is (`0030:C1`): the rule becomes one literal row per
// admitted cell of the SOURCE tag, each carrying ordinary `eq`/`in` atoms. No
// operator joins RDR 0003's closed eight (`0002:C16`) — the two guard tokens
// are intercepted before the operator check and never reach a row — so lint,
// guard and flow see only literal rows.
//
// The admission is fenced, and nothing outside it loads:
//
//   - both tags are an `enum` with a non-empty domain or an `int` declaring
//     both bounds, of one kind, and neither is `recognized`;
//   - a `{ from }` source's domain lies within the target's, and `<clear>`
//     is never a source;
//   - `eq_tag` / `ne_tag` are admitted under `guard.all` only;
//   - the cells are the source members every positive atom the rule authors
//     on the source admits, `unless` not consulted, as a step's are;
//   - the suffix element is the source cell.
//
// There is no `lt_tag`, `in_tag` or other tag-operand form: those tokens stay
// unknown operators.
const (
	fromKey = "from"
	opEqTag = "eq_tag"
	opNeTag = "ne_tag"
)

// tagPair is one authored `[rule.guard.all.<dst>] eq_tag|ne_tag = "<src>"`.
type tagPair struct {
	dst, src string
	negate   bool
}

// fromSpec is one authored `<key> = { from = "<src>" }` write.
type fromSpec struct {
	key, src string
}

// isTagOperator reports whether an authored predicate token is one of the
// two cross-tag guard forms.
func isTagOperator(op string) bool {
	return op == opEqTag || op == opNeTag
}

// tagPairFrom validates one authored cross-tag guard on dst.
func (l *loader) tagPairFrom(dstDecl TagDecl, dst, operator string, raw any, b Block, owner string) (tagPair, error) {
	where := fmt.Sprintf("%s: %s.%s", owner, dst, operator)
	bad := func(detail string) (tagPair, error) {
		return tagPair{}, fail(CatMalformedPredicateAtom, where+": "+detail)
	}
	// A comparison under match would scope a group by a relation lint cannot
	// see, and under `unless` it would be negated with the block; only a
	// conjunct expands faithfully.
	if b != BlockAll {
		return bad(operator + " compares two tags and is admitted only under guard.all")
	}
	src, ok := raw.(string)
	if !ok || src == "" {
		return bad(operator + " takes one tag key, as a string")
	}
	if src == ClearSentinel {
		return tagPair{}, fail(CatReservedTagValue, where+" authors the reserved value "+ClearSentinel)
	}
	srcDecl, ok := l.model.Tags[src]
	if !ok {
		return tagPair{}, fail(CatUnknownTag, owner+" compares "+dst+" with the undeclared tag "+src)
	}
	if detail := crossOperandsDetail(dst, dstDecl, src, srcDecl); detail != "" {
		return bad(detail)
	}
	return tagPair{dst: dst, src: src, negate: operator == opNeTag}, nil
}

// parseFrom validates a write-block table value as the copy form over the
// target key. Every refusal is on the write-block path and so takes
// `malformed_tag_declaration`, as a step's does, except the two that name
// their own category everywhere: the reserved value and an undeclared tag.
func (l *loader) parseFrom(id, key string, decl TagDecl, raw map[string]any) (fromSpec, error) {
	where := "rule " + id + " write " + key
	bad := func(detail string) (fromSpec, error) {
		return fromSpec{}, fail(CatMalformedTagDeclaration, where+": "+detail)
	}
	src, ok := raw[fromKey].(string)
	if len(raw) != 1 || !ok || src == "" {
		return bad(computedForm)
	}
	if src == ClearSentinel {
		return fromSpec{}, fail(CatReservedTagValue, where+" copies from the reserved value "+ClearSentinel)
	}
	srcDecl, ok := l.model.Tags[src]
	if !ok {
		return fromSpec{}, fail(CatUnknownTag, where+" copies from the undeclared tag "+src)
	}
	if detail := crossOperandsDetail(key, decl, src, srcDecl); detail != "" {
		return bad(detail)
	}
	if detail := subsetDetail(src, srcDecl, decl); detail != "" {
		return bad(detail)
	}
	return fromSpec{key: key, src: src}, nil
}

// crossOperandsDetail checks the two tags of a cross-tag form against the
// fence: distinct, neither `recognized`, both finite, and one kind.
func crossOperandsDetail(dst string, dstDecl TagDecl, src string, srcDecl TagDecl) string {
	switch {
	case src == dst:
		return "a cross-tag form relates two tags; " + dst + " cannot be related to itself"
	case srcDecl.Provenance == ProvenanceRecognized, dstDecl.Provenance == ProvenanceRecognized:
		return "the " + RecognizedTagKey + " tag is never a cross-tag operand; bind the outcome in a match block"
	}
	if detail := cellDomainDetail(srcDecl, "a cross-tag source"); detail != "" {
		return detail
	}
	if detail := finiteKindDetail(dstDecl, "a cross-tag target"); detail != "" {
		return detail
	}
	if srcDecl.Kind != dstDecl.Kind {
		return "a cross-tag form relates two tags of one kind; " + src + " is kind " + srcDecl.Kind +
			" and " + dst + " is kind " + dstDecl.Kind
	}
	return ""
}

// subsetDetail refuses a copy whose source can hold a value the target's
// domain does not admit.
func subsetDetail(src string, srcDecl, dstDecl TagDecl) string {
	if srcDecl.Kind == "int" {
		if *srcDecl.Min < *dstDecl.Min || *srcDecl.Max > *dstDecl.Max {
			return fmt.Sprintf("a copy needs the source's domain within the target's; %s's bound {%d..%d} "+
				"is not within {%d..%d}", src, *srcDecl.Min, *srcDecl.Max, *dstDecl.Min, *dstDecl.Max)
		}
		return ""
	}
	for _, m := range srcDecl.Domain {
		if !slices.Contains(dstDecl.Domain, m) {
			return "a copy needs the source's domain within the target's; " + src + "'s member " +
				strconv.Quote(m) + " is outside the target's domain"
		}
	}
	return ""
}

// resolveCross groups the rule's cross-tag forms by source tag into one
// choice point each, walks the source's admitted cells, and renders each
// cell's writes and comparison atoms.
//
// One point per SOURCE, not per form: a copy and a comparison over one
// source share its cells, so a row reads one source value throughout. A
// source the rule also steps is refused — the copy would be ambiguous
// between the value before and after the step.
func (l *loader) resolveCross(id string, froms []fromSpec, pairs []tagPair, predicates []Atom, steps []stepPoint) ([]stepPoint, error) {
	sources := map[string]bool{}
	for _, f := range froms {
		sources[f.src] = true
	}
	for _, p := range pairs {
		sources[p.src] = true
	}
	if len(sources) == 0 {
		return nil, nil
	}
	slices.SortFunc(pairs, func(a, b tagPair) int {
		if c := cmp.Compare(a.dst, b.dst); c != 0 {
			return c
		}
		return cmp.Compare(a.src, b.src)
	})

	ev := resolve.NewEvaluator(l.tagKinds())
	var out []stepPoint
	for _, src := range slices.Sorted(maps.Keys(sources)) {
		// A copy is a write, so its refusals file under the write path's
		// category; a source only compared files under the atom's.
		cat := CatMalformedPredicateAtom
		if slices.ContainsFunc(froms, func(f fromSpec) bool { return f.src == src }) {
			cat = CatMalformedTagDeclaration
		}
		where := "rule " + id + " cross-tag source " + src
		if slices.ContainsFunc(steps, func(p stepPoint) bool { return p.key == src }) {
			return nil, fail(cat, where+": the rule also steps "+src+
				", so the value it reads is ambiguous; copy or compare a tag the rule does not step")
		}

		decl := l.model.Tags[src]
		var positive []Atom
		for _, a := range predicates {
			if a.Key == src && a.Block != BlockUnless {
				positive = append(positive, a)
			}
		}
		point := stepPoint{key: src}
		for _, cell := range stepCells(decl, positive) {
			if !admits(positive, cell, ev) {
				continue
			}
			// The cell is written or compared as a literal, and a literal of
			// the sentinel is refused (`0002:C11`): a domain may declare it.
			if cell == ClearSentinel {
				return nil, fail(CatReservedTagValue, where+": cell "+cell+" is the reserved value "+ClearSentinel)
			}
			point.cells = append(point.cells, cell)
		}
		if len(point.cells) == 0 {
			return nil, fail(cat, where+": the form admits no cell: no member of "+src+
				"'s domain satisfies every positive atom the rule authors on it")
		}

		for _, f := range froms {
			if f.src == src {
				point.writes = append(point.writes, cellWrite{key: f.key, values: slices.Clone(point.cells)})
			}
		}
		for _, p := range pairs {
			if p.src != src {
				continue
			}
			if point.atoms == nil {
				point.atoms = make([][]Atom, len(point.cells))
			}
			for j, cell := range point.cells {
				atom, err := l.crossAtom(id, p, cell)
				if err != nil {
					return nil, err
				}
				point.atoms[j] = append(point.atoms[j], atom)
			}
		}
		out = append(out, point)
	}
	return out, nil
}

// crossAtom renders one comparison at one source cell as a literal
// `guard.all` atom on its target: `eq` the cell for `eq_tag`, and for
// `ne_tag` an `in` over the target's other members, since `guard.all`
// conjoins and the closed set has no `ne`. The atom is validated exactly as
// an authored one is, so a minted literal can never be one the author could
// not have written.
func (l *loader) crossAtom(id string, p tagPair, cell string) (Atom, error) {
	op := opEqTag
	if p.negate {
		op = opNeTag
	}
	decl := l.model.Tags[p.dst]
	owner := fmt.Sprintf("rule %s guard.all (%s %s %s, cell %s)", id, p.dst, op, p.src, cell)
	if err := ConformValue(decl, cell); err != nil {
		return Atom{}, fail(CatMalformedPredicateAtom, owner+": "+err.Error()+" of "+p.dst+
			"; narrow "+p.src+" with a guard.all atom to the members "+p.dst+" declares")
	}
	if !p.negate {
		return l.atom(decl, p.dst, "eq", cell, BlockAll, owner)
	}
	var rest []any
	seen := map[string]bool{cell: true}
	for _, m := range stepCells(decl, nil) {
		if !seen[m] {
			seen[m] = true
			rest = append(rest, m)
		}
	}
	if len(rest) == 0 {
		return Atom{}, fail(CatMalformedPredicateAtom, owner+": "+p.dst+
			" declares no member other than "+strconv.Quote(cell)+", so the comparison admits nothing")
	}
	return l.atom(decl, p.dst, "in", rest, BlockAll, owner)
}
