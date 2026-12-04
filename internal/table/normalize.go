package table

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/cwensel/intrastate/internal/resolve"
)

// atomsFromBlock validates and renders one authored atom block —
// `[<owner>.match.<tag>]`, `[rule.guard.all.<tag>]`, or
// `[rule.guard.unless.<tag>]` — into normalized atoms.
//
// Atom-level validation is BLOCK-AGNOSTIC: operator membership, the
// `<clear>` reserved value, domain and kind conformance, and the tag-key
// declaration rule are enforced identically in all three blocks. Two rules
// are legitimately match-only and are NOT block-agnostic — the `eq`/`in`
// operator restriction and the `#` reservation in `in` members, since only
// match blocks expand (`0002:C17`).
//
// The cross-tag guard tokens `eq_tag`/`ne_tag` are intercepted here, before
// the operator-set check, and returned as tag pairs rather than atoms:
// they are load-time sugar `expand` renders into literal atoms (crosstag.go).
// Only a `guard.all` block can return any; every other block refuses them.
func (l *loader) atomsFromBlock(block map[string]map[string]any, b Block, owner string) ([]Atom, []tagPair, error) {
	var out []Atom
	var pairs []tagPair
	for _, key := range slices.Sorted(maps.Keys(block)) {
		decl, ok := l.model.Tags[key]
		if !ok {
			return nil, nil, fail(CatUnknownTag, owner+" references the undeclared tag "+key)
		}
		predicates := block[key]
		for _, op := range slices.Sorted(maps.Keys(predicates)) {
			if isTagOperator(op) {
				pair, err := l.tagPairFrom(decl, key, op, predicates[op], b, owner)
				if err != nil {
					return nil, nil, err
				}
				pairs = append(pairs, pair)
				continue
			}
			atom, err := l.atom(decl, key, op, predicates[op], b, owner)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, atom)
		}
	}
	return out, pairs, nil
}

// atom validates one authored predicate and renders it.
func (l *loader) atom(decl TagDecl, key, operator string, raw any, b Block, owner string) (Atom, error) {
	where := fmt.Sprintf("%s: %s.%s", owner, key, operator)
	badAtom := func(detail string) (Atom, error) {
		return Atom{}, fail(CatMalformedPredicateAtom, where+": "+detail)
	}

	// The `<clear>` ban binds every atom regardless of operator or block
	// (`0002:C17`), and outranks kind conformance so a sentinel authored on
	// a bool or int tag still reports as the reserved value it is. It is
	// therefore tested before every operator, block, and kind gate below:
	// an atom pairing the sentinel with an unadmitted operator token, an
	// operator a match block refuses, or a matrix-illegal operator/kind
	// pair (say `contains` on a `scalar`) must still report the stable
	// `reserved_tag_value` category RDR 0005's envelope routes on, not the
	// `malformed_predicate_atom` those gates would return first. Neither
	// `where` nor `valueMembers` needs a validated operator, so the check
	// can lead. `valueMembers`' own two shape refusals stay ahead of it
	// because a member cannot be observed at all until they pass.
	members, err := valueMembers(raw)
	if err != nil {
		return badAtom(err.Error())
	}
	if slices.Contains(members, ClearSentinel) {
		return Atom{}, fail(CatReservedTagValue, where+" authors the reserved value "+ClearSentinel)
	}

	// The admitted operator set, guard blocks included, is RDR 0003's
	// frozen eight. This RDR mints none and widens it nowhere (`0002:C16`).
	if !slices.Contains(operators, operator) {
		return badAtom("unknown operator")
	}
	// A match block admits only `eq` and `in`; `in` expands into per-member
	// `eq` rows. Any other operator under a match block is refused
	// (`0002:C16`).
	if b == BlockMatch && operator != "eq" && operator != "in" {
		return badAtom("a match block admits only eq and in")
	}
	// RDR 0003's operator/kind matrix decides which kinds each operator
	// accepts, and an unsupported pair is one of RDR 0003's rejection rules
	// this package's `malformed predicate atom` category carries
	// (`0002:C22`, JDR 0001 §D7(iii)). It sits beside the operator-set and
	// literal-shape gates because all three answer the same question — is
	// this a well-formed atom — and RDR 0003's parser is not what loads
	// this document.
	//
	// It binds GUARD blocks only. RDR 0003 scopes the matrix to the guard
	// atom ("`Operator` must be allowed by the operator/kind matrix above"
	// is stated of the guard atom shape) and separates the two populations
	// deliberately: "Match keys are not product dimensions … a separate
	// field from its guard". A match block's own operator restriction is
	// `eq`/`in` above, and its member semantics are RDR 0002's.
	if b != BlockMatch && !operatorAcceptsKind(operator, decl.Kind) {
		return badAtom("operator " + operator + " does not accept kind " + decl.Kind)
	}

	switch operator {
	case "in":
		if !isArray(raw) {
			return badAtom("`in` takes an array of members")
		}
		// A repeated `in` element is refused here. `0002:C13` rests the
		// identity tuple's totality on it — "Because RDR 0003 rejects a
		// repeated `in` element at parse, no two rows of one rule share a
		// suffix, which is what keeps the identity tuple total" — and RDR
		// 0003's parser is not what loads this document, so `0002:C22`
		// lands the rejection in this package's `malformed predicate atom`
		// category. Deduplicating silently would mint the row set the
		// author meant while leaving the authoring error unreported; on an
		// escape rule the duplicate is a self-inflicted `ambiguous_match`
		// (`0002:C5`).
		if dup, ok := firstDuplicate(members); ok {
			return badAtom("member " + strconv.Quote(dup) + " is repeated")
		}
		if len(members) == 0 {
			return badAtom("`in` takes a non-empty member set")
		}
		if b == BlockMatch {
			// The `#` reservation is match-only: only match blocks expand,
			// and a `#` inside a chosen member would make the rendered row
			// identity ambiguous (`0002:C11`, `0002:C17`).
			for _, m := range members {
				if strings.Contains(m, suffixSep) {
					return badAtom("member " + strconv.Quote(m) +
						" contains the expansion-suffix separator " + suffixSep)
				}
			}
		}
	case "contains":
		if !isArray(raw) {
			return badAtom("`contains` takes an array of members")
		}
		// A `contains` literal is a set literal exactly as an `in` literal
		// is, so RDR 0003's set-literal clause binds it identically: two
		// spellings differing only in element order parse to one literal,
		// and "a repeated element MUST be rejected at parse rather than
		// silently collapsed". The dedup below would otherwise collapse it.
		if dup, ok := firstDuplicate(members); ok {
			return badAtom("member " + strconv.Quote(dup) + " is repeated")
		}
		if len(members) == 0 {
			return badAtom("`contains` takes a non-empty element set")
		}
	case resolve.OpExists:
		// An existence atom emits the kernel's exported constants verbatim,
		// and any literal that is not one of the two boolean forms is
		// refused at load (`0002:C8`).
		if !isBool(raw) {
			return badAtom("an existence literal is a boolean")
		}
	case "eq":
		// `eq` is a SINGLE-VALUE operator (RDR 0003: "`eq`, `in`, and the
		// integer comparisons are single-value operators … an atom denotes
		// the assignments in which the tag's single held value IS the
		// literal"), so a multi-member literal has no denotation. It is
		// refused here rather than truncated at the kernel seam: `0002:C3`
		// makes a malformed authoring a stable refusal, never a silent
		// reinterpretation, and `0002:C22` lands RDR 0003's rejection
		// rules in this category. A one-element array stays admitted —
		// `0002:C13` fixes `eq = "x"` and the one-member spelling as one
		// spelling of one edge.
		if isArray(raw) && len(members) != 1 {
			return badAtom("`eq` is a single-value operator and takes one member")
		}
	case "lt", "lte", "gt", "gte":
		if isArray(raw) {
			return badAtom("a comparison bound is one value")
		}
	}

	if err := conform(decl, operator, members); err != nil {
		return badAtom(err.Error())
	}
	// A predicate literal over an `int` tag is admitted only in its canonical
	// decimal spelling — the `strconv.Itoa` round-trip and nothing wider —
	// because guard `eq`/`in` compare parsed values while match atoms
	// byte-compare, and a non-canonical literal would read differently to the
	// two (`0012:C5`). The check sits here rather than in `conformKind` so it
	// reaches predicate literals only, never `[emit]`/`[initial]`/`[rule.write]`.
	if decl.Kind == "int" && operator != resolve.OpExists {
		for _, m := range members {
			if n, _ := strconv.Atoi(m); strconv.Itoa(n) != m {
				return badAtom(fmt.Sprintf("%s is not the canonical spelling of int tag %s; write %d",
					strconv.Quote(m), key, n))
			}
		}
	}

	if operator == resolve.OpExists {
		// Verbatim: OpExists plus LiteralTrue or LiteralFalse (`0002:C8`).
		literal := resolve.LiteralFalse
		if members[0] == resolve.LiteralTrue {
			literal = resolve.LiteralTrue
		}
		return Atom{Key: key, Block: b, Operator: resolve.OpExists, Literal: []string{literal}}, nil
	}

	// A set-valued literal normalizes to an ORDERED member sequence, each
	// member compared byte-exactly, and members sort byte-lexicographically
	// so two authored orderings of one set are one literal (`0002:C10`).
	// This binds `in` too: its literal is a member SET, and a repeated
	// element was refused above, so the sort needs no dedup pass to be
	// faithful. Row identity is unaffected — a match-block `in` still
	// yields one row per member and rows re-sort by suffix (`0002:C19`).
	// A single-value operator keeps its one member as authored.
	if isArray(raw) {
		members = slices.Compact(slices.Sorted(slices.Values(members)))
	}
	return Atom{Key: key, Block: b, Operator: operator, Literal: members}, nil
}

// firstDuplicate reports the first member that repeats an earlier one.
func firstDuplicate(members []string) (string, bool) {
	seen := make(map[string]bool, len(members))
	for _, m := range members {
		if seen[m] {
			return m, true
		}
		seen[m] = true
	}
	return "", false
}

// atomIdentity encodes the full atom identity tuple (key, block, operator
// token, literal) injectively.
//
// The literal enters as its member SEQUENCE, each member length-prefixed —
// never as a joined string. Any delimiter is authorable inside a tag value,
// so a joined rendering would collapse ["a,b","c"] and ["a","b,c"] into one
// atom and turn a dead rule into a live one (`0002:C10`). Length prefixing
// makes the encoding injective for any member content.
func atomIdentity(a Atom) string {
	var b strings.Builder
	b.WriteString(a.Key)
	b.WriteString("\x00")
	b.WriteString(string(a.Block))
	b.WriteString("\x00")
	b.WriteString(a.Operator)
	b.WriteString("\x00")
	writeMemberKey(&b, a.Literal)
	return b.String()
}

// writeMemberKey encodes a member sequence injectively: each member is
// prefixed by its byte length, so no member content can forge a boundary.
func writeMemberKey(b *strings.Builder, members []string) {
	for _, m := range members {
		fmt.Fprintf(b, "%d:%s", len(m), m)
	}
}

// mergeAtoms is the set union over the FULL atom identity.
//
// Merging never keys on a proper prefix of the tuple: two atoms agreeing on
// (key, block, operator) but differing in literal are distinct atoms and
// both survive. It is idempotent on identical atoms — the same atom
// contributed by a rule and by one or more inherited contexts collapses to
// one — so inheritance never overrides, it only accumulates (`0002:C6`).
func mergeAtoms(sets ...[]Atom) []Atom {
	seen := map[string]bool{}
	var out []Atom
	for _, set := range sets {
		for _, a := range set {
			id := atomIdentity(a)
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, a)
		}
	}
	slices.SortFunc(out, compareAtoms)
	return out
}

// compareAtoms is the within-row atom order: (key, block, operator token,
// literal), the literal compared as a member sequence element by element
// (`0002:C19`).
func compareAtoms(a, b Atom) int {
	if c := strings.Compare(a.Key, b.Key); c != 0 {
		return c
	}
	if c := strings.Compare(string(a.Block), string(b.Block)); c != 0 {
		return c
	}
	if c := strings.Compare(a.Operator, b.Operator); c != 0 {
		return c
	}
	return slices.Compare(a.Literal, b.Literal)
}

// ------------------------------------------------------------ rule shape

// normalizeRules validates each rule and expands it into candidate rows.
func (l *loader) normalizeRules() error {
	seenID := map[string]bool{}
	var rows []Row

	setKeys := l.setValuedKeys()

	for i := range l.doc.Rule {
		rule := &l.doc.Rule[i]
		if rule.ID == nil || *rule.ID == "" {
			return fail(CatMalformedRuleShape, "a [[rule]] carries no id")
		}
		id := *rule.ID
		// Rule ids MUST NOT contain the expansion-suffix separator, or the
		// rendered identity of rule `a#x` and rule `a` expanding on member
		// `x` would collide (`0002:C11`).
		if strings.Contains(id, suffixSep) {
			return fail(CatMalformedRuleID,
				"rule id "+id+" contains the expansion-suffix separator "+suffixSep)
		}
		// Compared by exact byte equality: two ids differing only in case
		// are two ids (`0002:C4`).
		if seenID[id] {
			return fail(CatDuplicateRuleID, "rule id "+id+" is declared more than once")
		}
		seenID[id] = true

		expanded, err := l.normalizeRule(rule, id, setKeys)
		if err != nil {
			return err
		}
		rows = append(rows, expanded...)
	}

	// The dump is emitted from a PRE-SORTED sequence, never by iterating a
	// map and never by delegating key order to an encoder (`0002:C19`).
	slices.SortFunc(rows, compareRows)
	l.model.Rows = rows
	return nil
}

// setValuedKeys is the sorted set of tag keys whose declared kind is `set`.
func (l *loader) setValuedKeys() []string {
	var out []string
	for key, decl := range l.model.Tags {
		if decl.Kind == "set" {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out
}

// normalizeRule validates one rule and returns its candidate rows.
func (l *loader) normalizeRule(rule *sourceRule, id string, setKeys []string) ([]Row, error) {
	isEscape := rule.Escape != nil

	// An escape rule MUST contain an `escape` list and MUST NOT contain a
	// write block, clear list, or gate list, EVEN AN EMPTY ONE: the loader
	// keys on key PRESENCE, not on length (`0002:C4`, deviations.md D2).
	if isEscape {
		switch {
		case rule.Write != nil:
			return nil, fail(CatMalformedEscapeDeclaration, "escape rule "+id+" carries a write block")
		case rule.Clear != nil:
			return nil, fail(CatMalformedEscapeDeclaration, "escape rule "+id+" carries a clear list")
		case rule.Gate != nil:
			return nil, fail(CatMalformedEscapeDeclaration, "escape rule "+id+" carries a gate list")
		case rule.Advance != nil:
			// An escape row already advances nothing — it carries no write
			// block and no clear list, so its successor equals its source.
			// `advance` on it is a redundant declaration of what the escape
			// list already fixes, and it joins the presence-keyed list above
			// rather than being silently accepted.
			return nil, fail(CatMalformedEscapeDeclaration,
				"escape rule "+id+" carries an advance declaration")
		}
		// The list admits only the two resolver failure classes RDR 0001
		// allows the table to model (`0002:C5`).
		for _, class := range *rule.Escape {
			switch resolve.RefusalKind(class) {
			case resolve.KindNoMatch, resolve.KindAmbiguousMatch:
			default:
				return nil, fail(CatMalformedEscapeDeclaration,
					"escape rule "+id+" models the unmodelable class "+class)
			}
		}
		if len(*rule.Escape) == 0 {
			return nil, fail(CatMalformedEscapeDeclaration, "escape rule "+id+" models no failure class")
		}
	} else if err := l.checkOrdinaryWriteShape(rule, id); err != nil {
		return nil, err
	}

	// EVERY transition rule MUST carry a local match block (`0002:C4`).
	// REQ-35's "Each transition rule" is not qualified by kind, and REQ-36
	// enumerates only what an escape rule must NOT carry, so this binds
	// escape rules too. Like the escape checks above, it keys on key
	// PRESENCE rather than length (deviations.md D2): both an absent
	// `[rule.match]` and a present-but-empty one decode to nil, and both
	// are equally malformed. It fires BEFORE inheritance so a context
	// contributing a `recognized` atom cannot stand in for the rule's own
	// declaration of what it selects on (`0002:C3`, deviations.md D12).
	if rule.Match == nil {
		return nil, fail(CatMalformedRuleShape, "rule "+id+" carries no match block")
	}

	// Shared-context references must resolve; inheritance normalizes to an
	// explicit predicate set before anything downstream reads it.
	var inherited []Atom
	for _, ref := range rule.Use {
		if _, ok := l.doc.Context[ref]; !ok {
			return nil, fail(CatUnknownContext, "rule "+id+" uses the unknown context "+ref)
		}
		atoms, err := l.contextAtoms(ref, nil)
		if err != nil {
			return nil, err
		}
		inherited = append(inherited, atoms...)
	}

	// Only guard.all yields tag pairs; the match and unless blocks refuse
	// them, so their pair results are always empty.
	local, _, err := l.atomsFromBlock(rule.Match, BlockMatch, "rule "+id+" match")
	if err != nil {
		return nil, err
	}

	var guardAll, guardUnless []Atom
	var pairs []tagPair
	if rule.Guard != nil {
		if guardAll, pairs, err = l.atomsFromBlock(rule.Guard.All, BlockAll, "rule "+id+" guard.all"); err != nil {
			return nil, err
		}
		if guardUnless, _, err = l.atomsFromBlock(rule.Guard.Unless, BlockUnless, "rule "+id+" guard.unless"); err != nil {
			return nil, err
		}
	}

	// A `recognized` atom authored under guard.all or guard.unless is
	// refused as a malformed outcome binding — never lifted (`0002:C13`).
	for _, a := range slices.Concat(guardAll, guardUnless) {
		if a.Key == RecognizedTagKey {
			return nil, fail(CatMalformedOutcomeBinding,
				"rule "+id+" authors a "+RecognizedTagKey+" atom under guard."+string(a.Block))
		}
	}

	// Outcome binding reads the MATCH blocks only — the rule's local match
	// plus the match blocks of its inherited contexts (`0002:C13`).
	matchAtoms := mergeAtoms(inherited, local)
	outcomeAtom, err := l.outcomeBinding(id, matchAtoms)
	if err != nil {
		return nil, err
	}

	// Normalization lifts that atom OUT of the predicate set into the row's
	// outcome field.
	predicates := make([]Atom, 0, len(matchAtoms))
	for _, a := range matchAtoms {
		if a.Key != RecognizedTagKey {
			predicates = append(predicates, a)
		}
	}
	predicates = mergeAtoms(predicates, guardAll, guardUnless)

	writes, requiresOwned, steps, froms, err := l.renderWrites(rule, id, isEscape, predicates)
	if err != nil {
		return nil, err
	}
	// The cross-tag forms resolve after the steps, so a source the rule also
	// steps is refused rather than walked twice.
	cross, err := l.resolveCross(id, froms, pairs, predicates, steps)
	if err != nil {
		return nil, err
	}
	steps = append(steps, cross...)
	if rule.Gate != nil {
		for _, gid := range *rule.Gate {
			if _, ok := l.model.Gates[gid]; !ok {
				return nil, fail(CatUnknownAccessor,
					"rule "+id+" gates on the unknown gate accessor "+gid)
			}
		}
	}

	base := Row{
		Emit:    emitSequence(rule.Emit),
		ModelID: l.model.ID,
		RuleID:  id,
		// The locator is DERIVED from (model id, rule id), never from the
		// authored `source` annotation (`0002:TD`).
		SourceLocator: l.model.ID + ":" + id,
		Source:        rule.Source,
		Gate:          sortedList(rule.Gate),
		RequiresOwned: requiresOwned,
		Escape:        sortedList(rule.Escape),
		setKeys:       setKeys,
	}

	return expand(base, predicates, outcomeAtom, writes, steps), nil
}

// checkOrdinaryWriteShape enforces `0002:C4`'s write-block obligation over
// an ORDINARY rule, as conditioned on class by `0010:C2` and as opted out
// of, per rule, by `advance = false`.
//
// An ordinary transition rule MUST contain a write block (`0002:C4`) —
// conditioned on CLASS by `0010:C2`. That arm binds the state-machine class
// only: a decision table owns no state, so there is nothing for an ordinary
// rule to write, and demanding a write block would make the class
// unauthorable. Every other rule obligation — the match block, the outcome
// binding, rule ids, gates, escape shape — is unchanged in both classes.
//
// `advance = false` is the third form: a state-machine rule that DECIDES
// without advancing. A real flow is mixed — some rows edit the record, and
// the rows that refuse must emit their reason and write nothing — and
// before this marker a model was entirely decide-only or entirely
// write-per-rule. The declaration is EXPLICIT rather than inferred from the
// absent block, so an author who merely forgot `[rule.write]` still takes
// the refusal; and it is a rule-level marker rather than a reading of the
// emit's disposition, because RDR 0024 fixes no disposition vocabulary and
// intrastate never interprets a disposition token, so the loader has no
// `stop`/`none` spelling to key on.
func (l *loader) checkOrdinaryWriteShape(rule *sourceRule, id string) error {
	if !ruleDeclaresNoAdvance(rule) {
		if rule.Write == nil && !IsDecisionTable(l.model) {
			return fail(CatMalformedRuleShape, "ordinary rule "+id+" carries no write block")
		}
		return nil
	}
	// A decision table owns no state (`0010:C1`, C2), so NO row in it ever
	// advances and the marker declares nothing the class does not already
	// fix. It joins the escape arm above rather than being silently
	// accepted: admitting it would make `advance = false` read as a
	// meaningful per-row property in a class where it has none.
	if IsDecisionTable(l.model) {
		return fail(CatMalformedRuleShape,
			"decision-table rule "+id+" carries an advance declaration")
	}
	// A non-advancing row's successor must EQUAL its source, which a write
	// block or a clear list would falsify. Both are presence-keyed, the
	// same way the escape arms above are.
	switch {
	case rule.Write != nil:
		return fail(CatMalformedRuleShape,
			"non-advancing rule "+id+" carries a write block")
	case rule.Clear != nil:
		return fail(CatMalformedRuleShape,
			"non-advancing rule "+id+" carries a clear list")
	}
	// A row that neither advances nor answers is INERT: it can be selected
	// and contributes nothing the caller can branch on. `[rule.emit]` is
	// what makes declining to advance an outcome rather than a silent
	// no-op, so it is required here.
	if len(rule.Emit) == 0 {
		return fail(CatMalformedRuleShape,
			"non-advancing rule "+id+" carries no emit block")
	}
	return nil
}

// ruleDeclaresNoAdvance reports whether the rule carries the explicit
// `advance = false` opt-out. An absent `advance` and `advance = true` are
// both the advancing default; only the explicit false lifts the
// write-block obligation.
func ruleDeclaresNoAdvance(rule *sourceRule) bool {
	return rule.Advance != nil && !*rule.Advance
}

// outcomeBinding finds the single `recognized` atom the rule's match blocks
// carry. Every rule — ordinary or escape — MUST bind exactly one outcome,
// using `eq` or `in`, whose literals are alphabet members (`0002:C13`).
func (l *loader) outcomeBinding(id string, matchAtoms []Atom) (Atom, error) {
	var found []Atom
	for _, a := range matchAtoms {
		if a.Key == RecognizedTagKey {
			found = append(found, a)
		}
	}
	switch len(found) {
	case 1:
	case 0:
		return Atom{}, fail(CatMalformedOutcomeBinding, "rule "+id+" binds no outcome")
	default:
		return Atom{}, fail(CatMalformedOutcomeBinding,
			fmt.Sprintf("rule %s carries %d `%s` atoms; want exactly one",
				id, len(found), RecognizedTagKey))
	}

	atom := found[0]
	if atom.Operator != "eq" && atom.Operator != "in" {
		return Atom{}, fail(CatMalformedOutcomeBinding,
			"rule "+id+" binds its outcome with "+atom.Operator+"; want eq or in")
	}
	for _, member := range atom.Literal {
		if !slices.Contains(l.model.Outcomes, member) {
			return Atom{}, fail(CatMalformedOutcomeBinding,
				"rule "+id+" binds "+strconv.Quote(member)+", outside the declared alphabet")
		}
	}
	return atom, nil
}

// renderWrites renders a rule's write block and clear list into the
// next-state tags and the writes, and derives the required-owned key set.
//
// An escape rule carries neither, so an escape row normalizes to both empty
// and an empty required-owned set (`0002:C14`, `0002:C15`).
//
// A `{ step = <n> }` write resolves here, against the rule's merged
// predicates, into the per-key admitted cells and stepped literals `expand`
// mints rows from (`0030:C1`). The stepped key is placed in `assignments`
// like any other written key, with a placeholder `expand` replaces per
// cell, so `RequiresOwned` names it. Every refusal a step mints fires here,
// before `expand` is called.
//
// A `{ from = "<tag>" }` write is placed the same way and returned
// validated but unwalked: its cells are its SOURCE's, resolved beside the
// rule's cross-tag guards (crosstag.go).
func (l *loader) renderWrites(rule *sourceRule, id string, isEscape bool, predicates []Atom) ([]TagValue, []string, []stepPoint, []fromSpec, error) {
	if isEscape {
		return nil, nil, nil, nil, nil
	}

	assignments := map[string][]string{}
	var specs []stepSpec
	var froms []fromSpec
	// A decision-table ordinary rule carries no write block (`0010:C2`), so
	// there is nothing to render; the row normalizes to empty
	// Writes/NextTags/RequiresOwned exactly as an escape row does. The
	// `clear` list below still runs: a clear on a decision table names a
	// non-owned tag by construction and refuses through 0002's existing
	// `write to non-owned tag` arm, which is what C2 relies on.
	if rule.Write != nil {
		for _, key := range slices.Sorted(maps.Keys(*rule.Write)) {
			decl, ok := l.model.Tags[key]
			if !ok {
				return nil, nil, nil, nil, fail(CatUnknownTag, "rule "+id+" writes the undeclared tag "+key)
			}
			// `write to non-owned tag` is a RULE-level refusal, decidable from
			// one rule plus the declarations (Failure Modes). It is what
			// `0002:C14` relies on when it derives `RequiresOwned` from the
			// write block and clear list and asserts "by the
			// write-to-non-owned-tag rule every such key is an owned tag" —
			// and `RequiresOwned` is the kernel's owned-state gate, so a
			// non-owned key reaching it is a runtime refusal load must
			// pre-empt. Leaving it to the accessor arity count would report
			// the model's wiring for a defect in the rule and collapse two
			// categories `0002:C24` states separately.
			if decl.Provenance != ProvenanceOwned {
				return nil, nil, nil, nil, fail(CatWriteToNonOwnedTag,
					"rule "+id+" writes the "+string(decl.Provenance)+" tag "+key)
			}
			raw := (*rule.Write)[key]
			// The computed form is intercepted before `valueMembers`, on the
			// write path only: `[initial]` and predicate literals keep the
			// literal-only grammar and their own categories.
			if table, ok := raw.(map[string]any); ok {
				if _, isFrom := table[fromKey]; isFrom {
					spec, err := l.parseFrom(id, key, decl, table)
					if err != nil {
						return nil, nil, nil, nil, err
					}
					froms = append(froms, spec)
					assignments[key] = []string{""}
					continue
				}
				n, detail := parseStep(decl, table)
				if detail != "" {
					return nil, nil, nil, nil, fail(CatMalformedTagDeclaration, "rule "+id+" write "+key+": "+detail)
				}
				specs = append(specs, stepSpec{key: key, decl: decl, n: n})
				assignments[key] = []string{""}
				continue
			}
			members, err := valueMembers(raw)
			if err != nil {
				return nil, nil, nil, nil, fail(CatMalformedTagDeclaration, "rule "+id+" write "+key+": "+err.Error())
			}
			if slices.Contains(members, ClearSentinel) {
				return nil, nil, nil, nil, fail(CatReservedTagValue,
					"rule "+id+" write "+key+" authors the reserved value "+ClearSentinel)
			}
			// A write-block value's kind and domain conformance is filed under
			// the declaration category (deviations.md D3): `0002:C24` names no
			// dedicated category, and D3's check names this one.
			if err := conform(decl, "eq", members); err != nil {
				return nil, nil, nil, nil, fail(CatMalformedTagDeclaration, "rule "+id+" write "+key+": "+err.Error())
			}
			// A write REPLACES: for a set kind the array literal is the whole
			// new set, and it normalizes to a member-sorted sequence rather
			// than a delimiter-joined string (`0002:C4`).
			if decl.Kind == "set" {
				members = slices.Compact(slices.Sorted(slices.Values(members)))
			} else if len(members) != 1 {
				// `0002:C4` gives the array literal a meaning for a `set` kind
				// only. On any other kind a multi-member value is ill-formed
				// for the declared kind and is refused rather than truncated
				// at the seam, where `resolve.Tag.Value` is one string and
				// RDR 0004's read-back compares it for equality.
				return nil, nil, nil, nil, fail(CatMalformedTagDeclaration,
					"rule "+id+" write "+key+": kind "+decl.Kind+
						" holds one value, not a member sequence")
			}
			assignments[key] = members
		}
	}

	// Clearing a tag is represented by an explicit rule-level `clear`
	// entry that normalization renders as a `<clear>` write. Absence from
	// both the write block and the clear list never implies deletion
	// (`0002:C23`).
	if rule.Clear != nil {
		for _, key := range *rule.Clear {
			decl, ok := l.model.Tags[key]
			if !ok {
				return nil, nil, nil, nil, fail(CatUnknownTag, "rule "+id+" clears the undeclared tag "+key)
			}
			// A clear IS a `<clear>` write (`0002:C23`) and `0002:C14`
			// derives `RequiresOwned` from the write block AND clear list,
			// so it carries the same provenance obligation.
			if decl.Provenance != ProvenanceOwned {
				return nil, nil, nil, nil, fail(CatWriteToNonOwnedTag,
					"rule "+id+" clears the "+string(decl.Provenance)+" tag "+key)
			}
			// A key both stepped and cleared is refused BEFORE any cell is
			// walked, so the collision is what the author is told (`0030:C1`).
			if slices.ContainsFunc(specs, func(s stepSpec) bool { return s.key == key }) {
				return nil, nil, nil, nil, fail(CatMalformedTagDeclaration,
					"rule "+id+" write "+key+": the key is both stepped and named in the clear list")
			}
			if slices.ContainsFunc(froms, func(f fromSpec) bool { return f.key == key }) {
				return nil, nil, nil, nil, fail(CatMalformedTagDeclaration,
					"rule "+id+" write "+key+": the key is both copied and named in the clear list")
			}
			assignments[key] = []string{ClearSentinel}
		}
	}

	var steps []stepPoint
	if len(specs) > 0 {
		ev := resolve.NewEvaluator(l.tagKinds())
		for _, spec := range specs {
			point, err := l.resolveStep(id, spec, predicates, ev)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			steps = append(steps, point)
		}
	}

	keys := slices.Sorted(maps.Keys(assignments))
	// This returns the write set only. NextTags and Writes must never alias
	// each other, and that guarantee is discharged at row assembly, where
	// each is cloned from this set independently so a mutation of one is not
	// observable through the other (`0002:C15`).
	writes := make([]TagValue, 0, len(keys))
	for _, key := range keys {
		writes = append(writes, TagValue{Key: key, Value: slices.Clone(assignments[key])})
	}
	return writes, slices.Clone(keys), steps, froms, nil
}

// emitSequence renders the authored `[rule.emit]` block as the key-sorted
// pair sequence the row carries (`0010:C3`).
//
// It sorts and does nothing else. There is NO dedup pass: a TOML table
// refuses duplicate keys in the decoder, so two pairs sharing a key never
// reach here — writing one anyway would be dead code claiming to handle an
// unauthorable case. Keys and values are carried byte for byte: they are
// never parsed, canonicalized, or converted, so no case folding, trimming,
// or value coercion is applied. A key MAY carry an `[emit]` declaration
// (`0024:C1`), which is checked against the AUTHORED string upstream of
// here and leaves the bytes untouched.
//
// An absent block and a present-but-empty one both yield the empty
// sequence, since `emit` keys on length rather than on key presence.
func emitSequence(emit map[string]string) []EmitValue {
	if len(emit) == 0 {
		return nil
	}
	out := make([]EmitValue, 0, len(emit))
	for _, key := range slices.Sorted(maps.Keys(emit)) {
		out = append(out, EmitValue{Key: key, Value: emit[key]})
	}
	return out
}

// sortedList renders an optional authored list as a sorted slice, so map
// and authoring order never reach the normalized value.
func sortedList(in *[]string) []string {
	if in == nil || len(*in) == 0 {
		return nil
	}
	out := slices.Clone(*in)
	slices.Sort(out)
	return out
}

// ------------------------------------------------------------- expansion

// expand renders one rule's candidate rows.
//
// Every `in` atom in the rule's match blocks — on `recognized` or on any
// other declared tag — expands into one row per member, and the rule's rows
// are the CARTESIAN PRODUCT of its expanding atoms. In each expanded row
// the `in` atom becomes an `eq` atom on the chosen member, still carrying
// block `match` (`0002:C13`).
//
// The expansion suffix is the sequence of chosen members, one per atom with
// MORE THAN ONE member, taken in the atoms' sort order. A single-member
// `in` therefore expands to one row whose suffix is empty, so `eq = "x"`
// and `in = ["x"]` are one spelling of one edge and cannot mint two
// identities.
//
// A step write is one more choice point, one per stepped key, over its
// admitted cells (`0030:C1`). It SUBSUMES a match `in` on its key — the `in`
// already contributed its members to admission — so that `in` expands
// nowhere and is rewritten per row to `match eq = <cell>`. The per-cell atom
// lands in the block the author scoped the tag with: a row whose stepped tag
// is PINNED by a match `eq` on that key — the subsumed-`in` rewrite, or an
// authored or inherited match `eq` — carries no second copy, since a guard
// dimension beside the group's own match `eq` would read every other cell of
// the domain as uncovered (`0006:C7`); every other stepped row carries
// `guard.all eq = <cell>`. Each stepped row carries its stepped literal in
// both write carriers, and the cell as a suffix element even at one
// admitted cell. Step points order among the other candidates by KEY
// (`0030:D-identity`).
//
// A cross-tag point is the same choice point over its SOURCE tag: the per-cell
// source atom lands exactly as a stepped tag's does, each `{ from }` target
// writes the cell, each comparison adds its minted `guard.all` atom, and the
// suffix element is the source cell (crosstag.go).
func expand(base Row, predicates []Atom, outcome Atom, writes []TagValue, steps []stepPoint) []Row {
	// The outcome atom participates in the product like any other
	// expanding match atom, in the same sort order, but its chosen member
	// lands in the row's outcome field rather than its predicate set.
	type choicePoint struct {
		// index is the atom's position in the sorted expansion order; the
		// outcome atom is identified by outcomeIndex.
		atom    Atom
		outcome bool
		// step is set on a step point; its atom carries only the key, so
		// the point sorts by key alone. rewrite records that it subsumed a
		// match `in` on that key; pinned, that a match `eq` on that key
		// (the rewrite, or an authored or inherited one) scopes each row.
		step    *stepPoint
		rewrite bool
		pinned  bool
	}

	candidates := make([]choicePoint, 0, len(predicates)+len(steps)+1)
	subsumes := func(a Atom) bool {
		return a.Block == BlockMatch && a.Operator == "in" &&
			slices.ContainsFunc(steps, func(p stepPoint) bool { return p.key == a.Key })
	}
	for _, a := range predicates {
		if !subsumes(a) {
			candidates = append(candidates, choicePoint{atom: a})
		}
	}
	for i := range steps {
		rewrite := slices.ContainsFunc(predicates, func(a Atom) bool { return a.Key == steps[i].key && subsumes(a) })
		pinned := rewrite || slices.ContainsFunc(predicates, func(a Atom) bool {
			return a.Key == steps[i].key && a.Block == BlockMatch && a.Operator == "eq"
		})
		candidates = append(candidates, choicePoint{
			atom: Atom{Key: steps[i].key}, step: &steps[i], rewrite: rewrite, pinned: pinned,
		})
	}
	candidates = append(candidates, choicePoint{atom: outcome, outcome: true})
	slices.SortFunc(candidates, func(x, y choicePoint) int {
		return compareAtoms(x.atom, y.atom)
	})

	// combos enumerates one chosen member per expanding atom, in sort
	// order. A non-expanding atom contributes its own single member and no
	// suffix element.
	// The seed is a fresh literal rather than a copy of `base`, so every
	// field a row must carry has to be named HERE — a field added to Row and
	// set on `base` but omitted below reaches no expanded row at all. `Emit`
	// is carried for exactly that reason, and it is carried by SHARING the
	// one sequence across every row this rule expands to: nothing mutates it
	// after normalization, so a clone would buy nothing (`0010:C3`).
	rows := []Row{{
		ModelID:       base.ModelID,
		RuleID:        base.RuleID,
		SourceLocator: base.SourceLocator,
		Source:        base.Source,
		Gate:          base.Gate,
		RequiresOwned: base.RequiresOwned,
		Escape:        base.Escape,
		Emit:          base.Emit,
		setKeys:       base.setKeys,
	}}
	atomSets := [][]Atom{nil}
	// writeSets carries each row's rendered assignments: shared until a step
	// point replaces its key's placeholder, which clones.
	writeSets := [][]TagValue{writes}

	for _, c := range candidates {
		if c.step != nil {
			grown := make([]Row, 0, len(rows)*len(c.step.cells))
			grownAtoms := make([][]Atom, 0, len(rows)*len(c.step.cells))
			grownWrites := make([][]TagValue, 0, len(rows)*len(c.step.cells))
			for i, row := range rows {
				for j, cell := range c.step.cells {
					next := row
					next.Suffix = append(slices.Clone(row.Suffix), cell)
					atoms := slices.Clone(atomSets[i])
					if c.rewrite {
						atoms = append(atoms,
							Atom{Key: c.step.key, Block: BlockMatch, Operator: "eq", Literal: []string{cell}})
					}
					if !c.pinned {
						atoms = append(atoms,
							Atom{Key: c.step.key, Block: BlockAll, Operator: "eq", Literal: []string{cell}})
					}
					if c.step.atoms != nil {
						atoms = append(atoms, c.step.atoms[j]...)
					}
					w := cloneTagValues(writeSets[i])
					for _, cw := range c.step.writes {
						for k := range w {
							if w[k].Key == cw.key {
								w[k].Value = []string{cw.values[j]}
							}
						}
					}
					grown = append(grown, next)
					grownAtoms = append(grownAtoms, atoms)
					grownWrites = append(grownWrites, w)
				}
			}
			rows, atomSets, writeSets = grown, grownAtoms, grownWrites
			continue
		}

		// Expansion is a MATCH-BLOCK mechanism (`0002:C13`: "Every `in`
		// atom in a rule's match blocks … expands"). A guard `in` is ONE
		// predicate over a member set: `unless x in [a, b]` means "not a
		// AND not b" — one row. Expanding it would mint one row per
		// member, each excluding only its own, turning the author's
		// conjunction into a disjunction so every minted row matches a
		// view the author excluded. It would also fold an `unless` atom
		// into a per-member `eq`, which `0002:C7` forbids outright, and
		// bleed a guard member into the expansion suffix — where `#` is
		// legally authorable, since `0002:C17` scopes the `#` ban to
		// match-block `in` members "since only match blocks expand".
		expanding := c.atom.Operator == "in" && c.atom.Block == BlockMatch
		members := c.atom.Literal
		if !expanding {
			members = []string{""}
		}
		// A suffix element is emitted only for an atom with MORE THAN one
		// member, so a single-member `in` mints no second identity.
		suffixed := expanding && len(members) > 1

		grown := make([]Row, 0, len(rows)*len(members))
		grownAtoms := make([][]Atom, 0, len(rows)*len(members))
		grownWrites := make([][]TagValue, 0, len(rows)*len(members))
		for i, row := range rows {
			for _, member := range members {
				next := row
				next.Suffix = slices.Clone(row.Suffix)
				if suffixed {
					next.Suffix = append(next.Suffix, member)
				}

				atoms := slices.Clone(atomSets[i])
				switch {
				case c.outcome && expanding:
					next.Outcome = member
				case c.outcome:
					next.Outcome = c.atom.Literal[0]
				case expanding:
					// The `in` atom becomes an `eq` atom on the chosen
					// member, still carrying block match.
					atoms = append(atoms, Atom{
						Key:      c.atom.Key,
						Block:    c.atom.Block,
						Operator: "eq",
						Literal:  []string{member},
					})
				default:
					atoms = append(atoms, c.atom)
				}

				grown = append(grown, next)
				grownAtoms = append(grownAtoms, atoms)
				grownWrites = append(grownWrites, writeSets[i])
			}
		}
		rows = grown
		atomSets = grownAtoms
		writeSets = grownWrites
	}

	for i := range rows {
		// The product can re-derive an atom an inherited context already
		// contributed, so the row's set is merged rather than concatenated.
		rows[i].Atoms = mergeAtoms(atomSets[i])
		// NextTags and Writes are built per row from the same rendered
		// assignments, never by aliasing one to the other (`0002:C15`).
		rows[i].NextTags = cloneTagValues(writeSets[i])
		rows[i].Writes = cloneTagValues(writeSets[i])
	}
	return rows
}

func cloneTagValues(in []TagValue) []TagValue {
	if len(in) == 0 {
		return nil
	}
	out := make([]TagValue, 0, len(in))
	for _, t := range in {
		out = append(out, TagValue{Key: t.Key, Value: slices.Clone(t.Value)})
	}
	return out
}

// compareRows is the dump's total row ordering: the identity tuple (model
// id, rule id, expansion suffix), field by field, byte-lexicographically.
// The suffix compares as a SEQUENCE — element by element, a shorter
// sequence that is a prefix of a longer one sorting first, so the empty
// suffix sorts before any non-empty one. The source locator does NOT
// participate (`0002:C19`).
func compareRows(a, b Row) int {
	if c := strings.Compare(a.ModelID, b.ModelID); c != 0 {
		return c
	}
	if c := strings.Compare(a.RuleID, b.RuleID); c != 0 {
		return c
	}
	return slices.Compare(a.Suffix, b.Suffix)
}
