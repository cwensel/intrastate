# Model authoring

A model is one TOML document. This document covers the choices an author
makes above the grammar; the loader and `intrastate lint` are the
authoritative checks, and code is the source of truth.

Two model classes ship, and they answer different questions:

- a **state machine** answers *what may happen next, and what does that
  change* — it owns state and advances it;
- a **decision table** answers *what is the answer for this situation* —
  it owns no state and advances nothing.

Both are authored in the same grammar, both are linted by the same
analysis, and both are driven by the same five `flow` verbs. The class is
declared in `[model]`, and it decides which invariants apply.

Worked, CI-linted examples live under
[`models/examples/`](../models/examples/): a minimal
[decision table](../models/examples/pricing-decision-table.toml), a minimal
[state machine](../models/examples/review-state-machine.toml), and a
[grammar-surface model](../models/examples/release-grammar.toml) carrying
every construct [The grammar](#the-grammar) *documents*. All three are
linted by `make graph-lint`, so an example this document describes cannot
drift from one the tool accepts.

## Model class

`[model]` may carry `class`, whose only admitted values are
`"state-machine"` and `"decision-table"`. An absent `class` reads as
`"state-machine"`.

| | `state-machine` | `decision-table` |
| --- | --- | --- |
| owned tags | one or more | **zero** (declaring one is refused at load) |
| `[initial]` | required — the root owned state | none |
| `terminal` / `[context.*]` | declares where the machine stops | none |
| accessors | `[read.*]` and `[write.*]` per owned tag | none |
| ordinary rule | carries `[rule.write]` (required), and MAY also carry `[rule.emit]` | carries `[rule.emit]`, no write (it owns no state) |
| `flow resolve` answers | `rule` + `writes` / `next`, plus `emit` where the row authored one | `rule` + `emit` |
| `--artifact` at runtime | required — readers must be bound | not required |

The `[rule.emit]` row is the one place the table reads as narrower than
it is. `[rule.emit]` is not a decision-table construct: the write block is
what the class conditions, not the emit block. A `state-machine` rule may
carry `[rule.write]` and `[rule.emit]` together, and `flow resolve`
answers with `emit` beside `writes` and `next`. What differs is the
REQUIREMENT — an ordinary state-machine rule must advance owned state, so
it must carry a write block, while a decision-table rule owns no state and
may carry none. A state-machine rule that must DECIDE without advancing
opts out of that requirement per rule with `advance = false`; see
[Deciding without advancing](#deciding-without-advancing) below.

The class is **declared, not inferred** from the owned set. A
`decision-table` model that declares an owned tag is refused at load as a
malformed model declaration, whose detail names the class and the count as
the token `owned=<n>`. The check is one-directional: a `state-machine`
declaring zero owned tags is not refused — it is rootless, which lint
reports as `graph-dangling-edge`.

Declaring the class rather than deriving it is what makes the refusal
possible. A tool that inferred "no owned tags, therefore a table" would
silently accept a state machine whose owned declaration an author had
dropped, and answer with an empty plan instead of refusing.

## The grammar

Everything below is common to both classes: the same tag declarations, the
same operators, the same rule shape. What differs is which parts a class
uses, which the sections after this one cover.

A model's root admits a closed set of keys — `outcomes`, `terminal`,
`[model]`, `[initial]`, `[tags.<key>]`, `[read.<id>]`, `[write.<id>]`,
`[gate.<id>]`, `[context.<id>]`, `[[rule]]`, and `[dump]`. Decoding is
strict: an unrecognised key is refused as `unknown_schema_field`, never
ignored. A misspelled facet is a stable refusal rather than a silent no-op.

The worked model for this section is
[`release-grammar.toml`](../models/examples/release-grammar.toml), linted
by `make graph-lint`. The snippets in this section are taken from it, so
none of them describes a construct the tool rejects. It carries every
construct this section documents, with two deliberate exceptions: `[dump]`
and the rule-level `source` key are each named here — `[dump]` in the
root-key set above, `source` in the placement list below — but neither is
otherwise covered, and the example authors neither.

### Declaring a tag

A tag declaration carries a **provenance**, a **kind**, and the facets its
kind admits.

Provenance is one of three, and it decides who supplies the value:

| provenance | supplied by | notes |
| --- | --- | --- |
| `owned` | the model's `[read.*]` accessors | state the model owns; a `decision-table` declares none |
| `observed` | the caller, as `--tag key=value` | at most one reader may also serve it; `flow read-state` reports that answer, but resolution reads only `--tag` |
| `recognized` | the kernel, from `--outcome` | exactly the reserved `recognized` key; no accessor may name it |

Kind is one of exactly **five** tokens, and each admits a different facet.
Authoring a *populated* facet on the wrong kind is refused at load as
`malformed_tag_declaration`:

| kind | facet it carries | `single_valued` | finite dimension? |
| --- | --- | --- | --- |
| `enum` | `domain = [...]` | admitted | yes, given a `domain` |
| `bool` | none — its two literals are the domain | admitted | yes, always |
| `int` | `min` / `max` | admitted | only with **both** bounds |
| `set` | `elements = [...]` | **refused** | yes, given `elements` |
| `scalar` | none | **refused** | **never** |

`single_valued = true` says the tag holds **at most one** of its domain's
values — one when the key is present, and it constrains nothing when the
key is absent. Pairing it with `required = true` is what yields exactly
one. Without it the values may co-occur, and the dimension becomes one
independent boolean per value — `2^|domain|` rather than `|domain|`. It is
refused outright on `set` and `scalar`: a set holds any *subset* of its
element universe, so its space is `2^|elements|` by construction and there
is no single-valued reading to select; a scalar has no declared domain to
partition at all.

Two of those refusals key on the facet being **non-empty**, not on it
being written: `domain` and `elements` are checked by length, so an empty
`domain = []` or `elements = []` on a kind that admits neither loads
without complaint. It declares nothing and changes nothing — the kind's
own dimension rules still decide — but do not read a clean load of an
empty array as the kind having accepted the facet. `single_valued` is
checked by presence instead, so `single_valued = false` on a `set` or
`scalar` *is* refused.

`required = true` says the key is always present. An optional key doubles
its dimension with a `{present, absent}` factor, and — more consequentially
— any *value* atom over it can refuse `flow-guard-unevaluable` at runtime
when the key is missing, which lint reports as `graph-unprovable-coverage`
with `reason = row-can-refuse`. **A dimension a decision table
discriminates on therefore wants `required = true`**; a sentinel member in
the domain, always emitted by the producer, is the idiom for a value that
is legitimately sometimes unknown.

`single_valued = true` is the companion recommendation, but only for the
**single-value** operators — `eq`, `in`, and the four integer
comparisons — on an `enum`, `bool`, or `int` dimension. It keeps the
dimension `|domain|` rather than `2^|domain|`, and a guard row over a
multi-valued tag is what lint reports as unprovable. The other two
operators are deliberate exceptions:

- **`contains`** discriminates on a `set`, which *refuses*
  `single_valued` by construction. A `contains` dimension wants
  `required = true` alone; its `2^|elements|` space is the point, not a
  defect.
- **`exists`** discriminates on *presence*, so the key must be
  **optional**. `required = true` collapses the `{present, absent}`
  factor to one, leaving the atom constant either way — `exists = true`
  denotes the whole dimension, `exists = false` denotes none of it — and
  lint reports both as `graph-vacuous-atom`.

```toml
# an enum: the only kind that carries a domain
[tags.phase]
provenance = "owned"
kind = "enum"
domain = ["idle", "building", "shipped", "held"]
single_valued = true
required = true

# an int: both bounds, or the dimension is not finite
[tags.risk]
provenance = "observed"
kind = "int"
min = 0
max = 2
single_valued = true
required = true

# a set: `elements`, and no single-valued marker
[tags.checks]
provenance = "observed"
kind = "set"
elements = ["tests", "signoff"]
required = true

# a scalar: opaque, no facets, no exhaustiveness claim
[tags.build-id]
provenance = "owned"
kind = "scalar"
```

A dimension lint cannot enumerate — a `scalar`, an `int` missing a bound, an
`enum` with no `domain` — takes `graph-unprovable-coverage` with
`reason = dimension-not-finite`. A `scalar` is therefore fine to *carry* and
never usable to *discriminate on*.

### Guard and match atoms

An atom is one operator applied to one tag, authored as a sub-table named
for the tag:

```toml
[rule.guard.all.risk]
gte = 1
```

The operator vocabulary is **closed at eight**, and an unadmitted token is
refused as `malformed_predicate_atom` in every block. Which *kinds* each
operator accepts is decided by the matrix below, and an unadmitted
operator/kind pair is refused as `malformed_predicate_atom` too. (`eq_tag`
and `ne_tag` are admitted under `guard.all`, but they are not operators: they
compare two tags and expand at load into the literal atoms below — see
[copying and comparing two tags](#copying-and-comparing-two-tags).)

| operator | accepts kinds | literal shape |
| --- | --- | --- |
| `eq` | `enum` `bool` `int` `scalar` | one typed scalar |
| `in` | `enum` `bool` `int` `scalar` | non-empty typed scalar set |
| `lt` `lte` `gt` `gte` | `int` | one typed integer |
| `contains` | `set` | non-empty typed element set |
| `exists` | all five | `true` or `false` |

**The matrix binds guard atoms only** — `[rule.guard.all.<key>]` and
`[rule.guard.unless.<key>]`. Guard atoms are what become product
dimensions, so the matrix is what keeps a dimension's operator meaningful
over its kind. A match block is scoped separately: it admits only `eq` and
`in`, and over **any** declared kind, `set` included. A
`[rule.match.checks]` block carrying `eq = "tests"` is therefore
well-formed where `[rule.guard.all.checks]` carrying the same atom is
not.

What still binds every block is the **literal**. A member is checked
against the tag's kind — an `int` tag takes only parseable integers, a
`bool` tag only `true`/`false` — and against its declared domain: an
`enum`'s `domain`, a `set`'s `elements`, an `int`'s `min`/`max`. An
out-of-domain member is `malformed_predicate_atom` wherever it is
authored. A comparison bound is kind-checked but not domain-checked, so
`gte = 9` over `min = 0, max = 2` loads and simply denotes nothing.

A literal over an `int` tag must also be spelled **canonically** in every
predicate block: `"00"`, `"01"`, `"+1"` and `"-0"` parse, but they are
refused as `malformed_predicate_atom` with the rewrite named (`"01" is not
the canonical spelling of int tag n; write 1`). Values in `[initial]`,
`[rule.write]` and `[rule.emit]`, and values passed with `--tag` or
`--write`, are not held to this.

One declared kind, two comparison rules. A **guard** `eq` or `in` atom
compares the held value under the tag's **declared kind**: over an `int`
tag a held `07` equals the guard literal `7`, over a `bool` tag only `true`
and `false` compare, and a held value the kind cannot parse (say `many` on
an `int` tag) leaves the atom undecided, so the resolve refuses
`flow-guard-unevaluable` rather than pruning the row. A **match** atom does
not consult the kind: it compares the held value to the literal byte for
byte, so a held `07` does not match `eq = 7` in a `[rule.match.<key>]`
block.

`contains` asks whether the held set is a **superset** of the literal, and
it is total: a held `[]` answers false rather than refusing. `exists` reads
presence alone and never the value, so it is the one operator that decides
something over an optional key. Over an always-present key it is constant,
and which constant depends on the literal: `exists = true` holds
everywhere and denotes the whole dimension, `exists = false` holds nowhere
and denotes none of it. Neither discriminates, and lint reports both as
`graph-vacuous-atom` — the advisory keys on the operator and the key's
`required` marker, not on the literal. A set literal is order-insensitive
and a repeated member is refused, not collapsed.

Three blocks take atoms, and the block decides what the atom does:

- **`[rule.guard.all.<key>]`** — a conjunct. Every atom must hold.
- **`[rule.guard.unless.<key>]`** — the negated block. Negation is
  **block-level, not per atom**: every `unless` atom is conjoined and the
  conjunction is negated *once*.
- **`[rule.match.<key>]`** — scoping, not discrimination. A match block
  admits **only `eq` and `in`**; any other operator is refused. An `in`
  atom here *expands* into one row per member.

The row's guard verdict is therefore

```
all₁ ∧ all₂ ∧ … ∧ ¬(unless₁ ∧ unless₂ ∧ …)
```

with the `unless` term contributing nothing when the block is absent.
**With two or more `unless` atoms this is weaker than negating each one.**
The row is enabled where *at least one* `unless` atom fails — not where
they all fail.

If what you want is `¬u₁ ∧ ¬u₂`, express each negation in `guard.all`
with the operator's complement — `gte` against `lt`, `eq` against an `in`
over the rest of the domain — since `guard.all` conjoins. Splitting the
atoms across two rules does **not** work: that yields two rows, one
enabled by `¬u₁` and one by `¬u₂`, which is the disjunction, and where
both hold the rows overlap into a `graph-overlap` finding or an
`ambiguous_match` refusal. Where no complement is expressible the
conjunction needs the model restructured, not a second `unless` block.

Only `guard.all` and `guard.unless` atoms become dimensions in the product
lint proves coverage over. That distinction is the single most consequential
authoring choice for a decision table, and
[its own section](#discriminate-with-guard-atoms-not-rulematchkey) covers
why.

### Shared contexts

A `[context.<id>]` block is a named match block. A rule pulls one in with a
rule-level `use` list, and a context chains onto another with `inherits`:

```toml
[context.shipping]
[context.shipping.match.recognized]
eq = "ship"

[context.expedited]
inherits = "shipping"

[[rule]]
id = "ship-clean"
use = ["expedited"]
[rule.match.recognized]
eq = "ship"
```

Inheritance **accumulates** — it never overrides. Merging is by full atom
identity, so an atom a rule and a context both contribute collapses to one,
and two atoms differing only in literal both survive. An `inherits` cycle is
refused as `cyclic_context_inheritance`; naming a context that does not
exist is `unknown_context`.

One ordering rule is deliberate and catches authors out: **`use` cannot
supply the rule's match block, only atoms within it.** The "every rule
carries a match block" check runs *before* inheritance and keys on the
block's *presence* — a rule with no `[rule.match.*]` sub-table at all is
refused as `malformed_rule_shape` however much its contexts would have
contributed.

What that check does **not** demand is a local `recognized` atom. Outcome
binding runs *after* the merge and reads the merged match atoms, local and
inherited alike, so a rule carrying some other local match atom may take
its `recognized` binding entirely from a context. A `recognized` atom
authored under `guard.all` or `guard.unless` is a different matter: it is
refused as `malformed_outcome_binding` rather than lifted, because only
match blocks bind outcomes.

The example rule above repeats its `recognized` atom regardless, for a
reason unrelated to shape: a match atom other than `recognized` *scopes*
the coverage group, and scoping that rule separately would break the
partition it forms with its siblings.

Contexts serve a second job unrelated to rules: `terminal` names them, which
[the terminals section](#terminals-are-predicates-not-state-names) covers.

### Rule-level keys and where they go

`id`, `use`, `gate`, `clear`, `escape`, `advance`, and `source` belong to
the `[[rule]]` table itself, so they **must precede the first `[rule.*]`
sub-table**. TOML reads
a key written after one as belonging to *that* table — `clear` placed after
`[rule.guard.all.build-id]` parses as a guard atom and refuses with
`unknown operator`. It is a plain TOML rule with a confusing error, and it
is worth knowing before it happens:

```toml
[[rule]]
id = "ship-clean"
use = ["expedited"]
clear = ["build-id"]
[rule.match.recognized]
eq = "ship"
[rule.guard.all.phase]
eq = "building"
[rule.write]
phase = "shipped"
```

## What both classes share

The class changes which invariants apply. It does **not** buy an exemption
from the analysis, and one shared property surprises authors most:

**Coverage is proved per outcome, for both classes.** Rules are grouped by
the outcome they match, and each group's guard atoms span a product of
their declared domains. Every assignment in that product must be claimed
by some row in the group, or lint reports `graph-coverage-gap` naming how
many assignments are uncovered and over which dimensions.

That is intuitive for a table — it is the table's whole point. It applies
just as strictly to a machine. In the
[state-machine example](../models/examples/review-state-machine.toml),
`submit` is guarded on `status = "draft"` over a four-value domain, so
three of the four assignments are unaccounted for, and the model does not
lint until something covers them. Escape rows are what close it there,
exactly as they close a table's unclaimed cells.

The other shared properties:

- **Exactly one row, or a refusal.** Two rows enabled by the same
  assignment is `graph-overlap` at lint and `flow-ambiguous-match` at
  runtime. Nothing picks between them by order, priority, or authoring
  position.
- **The escape row is the only default.** An ordinary catch-all row
  overlaps everything it is meant to catch; the escape row is the
  construct that does not.
- **The same verbs.** `flow next`, `flow resolve`, `flow read-state`,
  `flow set-state`, and `flow init-state` drive both classes — though a
  decision table has no state to read, set, or initialize, so only `next`
  and `resolve` are meaningful for it. `flow init-state` refuses a decision
  table outright rather than succeeding vacuously.

## Where the two classes come from

Neither class is invented here. Both are long-standing specification
techniques, and intrastate's invariants are the classical checks on each,
enforced before runtime rather than discovered in production.

### The state machine

A model of this class is a finite transition system: a finite owned-state
space, a recognized-outcome alphabet, and a transition relation authored
as rows.

Where the output is attached distinguishes the two classical variants.
**Mealy** machines associate output with the *transition* — the (state,
input) pair — while **Moore** machines make it a function of the state
alone [1][2]. intrastate's rules are Mealy-shaped: `[rule.write]` and
`[rule.emit]` hang off the row, which is a (state, outcome) pair, not off
the state.

Determinism is the property that a machine has **exactly one** transition
per (state, input) pair; a nondeterministic one admits a *set* of next
states [3][4]. intrastate refuses nondeterminism statically rather than
resolving it: two rows enabled by the same assignment is `graph-overlap`
at lint, and `flow-ambiguous-match` if it is ever reached at runtime.

The guard blocks are a guarded-command construct in Dijkstra's sense,
where nondeterminacy arises precisely when several guards are
simultaneously true and "the order in which the guarded commands of a set
appear in our text is semantically irrelevant" [5]. intrastate takes the
same position on order — authoring position never breaks a tie — but
diverges on the consequence: Dijkstra's alternative construct selects an
arbitrary true-guarded list, where intrastate refuses. An arbitrary choice
is not reviewable, and a workflow that silently picked one of two rules
would be unauditable.

Two classical reachability notions are separate findings here, and the
distinction is the standard one. An **inaccessible** state has no path
from the start state; a **dead** (or trap) state is reachable but cannot
reach an accepting state [4]. `graph-unreachable-rule` reports the first —
"no reachable owned-state satisfies the selection context of row X" — and
`graph-dead-end` the second: a *reachable* state that satisfies no
declared terminal and is the source of no non-escape row.

Statecharts extend flat machines with hierarchy, concurrency, and
communication, motivated by the difficulty of describing reactive
behaviour in ways that are "clear and realistic, and at the same time
formal and rigorous" [6]. intrastate deliberately does not take that
extension: a model is one flat rule set over a tag-valued state.
Hierarchy is the natural next step if flat models stop scaling, not
something the current design provides.

### The decision table

Decision tables are a specification technique from commercial data
processing, first reported in 1957 [7]. General Electric's TABSOL made the
form executable in 1960 [8], and IBM's 1962 manual gave the technique its
canonical name and treatment [9]. The technique was standardized late and
repeatedly — a CODASYL Decision Table Task Group ran from 1973 and
reported in 1982 [10].

The classical structure is a condition part that is "a truth table (from
propositional logic) that has been rotated 90°," which "guarantees that we
consider every possible combination of condition values" [11]. That is
what intrastate's coverage proof checks. The classical vocabulary also
distinguishes **limited-entry** tables, where every condition is binary,
from **extended-entry** tables, where a condition may take several values
[11][12]. intrastate's tables are extended-entry: a dimension is a tag's
declared domain, of any finite size, not a yes/no.

The scaling consequence is the classical one: a limited-entry table over
n conditions has 2^n rules [11]. intrastate's product bound (published in
`intrastate lint --help-all`) is the point past which the analysis
declines to prove coverage rather than enumerate indefinitely.

Two defects have been the subject of formal analysis since the 1960s:
**ambiguity**, where more than one rule covers a case [13], and
**redundancy**. Jorgensen puts the consequence directly: when two rules
apply to the same transaction, "1. Rules 4 and 9 are inconsistent. 2. The
decision table is nondeterministic" [11]. intrastate reports the first as
`graph-overlap` and the second as `graph-redundant-row`, and treats
ambiguity as blocking.

**The modern standard is DMN** (Decision Model and Notation), whose
decision tables carry a *hit policy* saying what to do when several rules
match: single-hit **Unique, Any, Priority, First** and multiple-hit
**Output order, Rule order, Collect**, defaulting to Unique [14].

This is where intrastate deliberately parts company with common practice.
A `First` or `Priority` policy resolves ambiguity by authoring order or by
a declared ranking; intrastate provides no such policy, because a
tie-break the model did not author is a decision no reviewer approved.
Overlap is refused at lint instead. The nearest DMN analogue to
intrastate's design is the default policy, `Unique` — the one policy under
which overlap cannot arise.

DMN defines completeness the same way — "a decision table will be
considered complete if its rules cover all combinations of expected input
values for all input expressions" — and provides a `defaultOutputEntry`
for the unmatched case, with a rule that is exactly intrastate's advisory:
"A complete decision table SHALL NOT specify a default output value" [14].
An escape row and a proved product are alternatives, not companions, which
is why closing coverage by escape is reported rather than silent.

The **ELSE** mechanism has a long history and a long-standing critique.
Vanthienen and Dries argue against the ELSE-column specifically because it
becomes "a waste basket in which all kinds of hidden combinations of
conditions are put," and prefer an explicit `OTHER` state per condition,
which "eliminates 'rule ambiguity' ... and simplifies testing for
completeness" [7]. intrastate's escape row is closer to their `OTHER` than
to the ELSE-column: it is scoped per outcome, it is declared with the
failure class it rescues, and a plan that came through it is marked
`escaped: true` rather than being indistinguishable from an ordinary hit.

## Authoring a state machine

A machine's rules advance owned state. The
[worked example](../models/examples/review-state-machine.toml) is
`draft -> submitted -> approved | rejected`.

### The owned state and its accessors

An owned tag is state the model owns and the CLI persists. Each one needs
exactly one reader and, if any rule writes it, exactly one writer — an
owned tag served by zero readers is refused at load as
`malformed_accessor_binding`:

```toml
[tags.status]
provenance = "owned"
kind = "enum"
domain = ["draft", "submitted", "approved", "rejected"]
single_valued = true
required = true

[read.review-state]
role = "review"
path = "review.status"
keys = ["status"]
timeout = "5s"

[write.review-state]
role = "review"
path = "review.status"
keys = ["status"]
timeout = "5s"
read_back = true
```

`role` is the binding a caller supplies at runtime as
`--artifact review=<path>`; nothing is discovered. `read_back = true` is
what makes `flow set-state` verify a write by reading it back rather than
trusting that it landed.

Every accessor entry needs `role`, `keys`, and a positive Go-duration
`timeout` — any one absent, empty or ill-formed is
`malformed_accessor_declaration`. `read_back` is a **write-entry key**:
a write entry must carry `read_back = true`, and a read or gate entry
carrying it at all is refused. No accessor of any capability may name the
reserved `recognized` key.

#### The carrier

Those three keys say WHICH tags an entry serves and how long it may take.
The **carrier** says how it reaches them, and an entry declares **exactly
one** of four:

- `path` — a dotted locator into the caller-bound artifact, the carrier
  the example above uses;
- `command` — an argv vector the CLI spawns, admissible on read, gate and
  write entries;
- `edit` — a table of declared line rules that rewrite lines of a text
  artifact in place, admissible on **write entries only**;
- `steps` — per key and per value, literal argv vectors the CLI spawns in
  order, admissible on **write entries only**.

Declaring none of them is `command_and_path_conflict`, whose wire
string predates the later carriers and did not move when the carrier set
widened; declaring both `path` and `command` carries the same string.
`edit` beside any of the others, or `edit` on a read or gate entry, is
`edit_carrier_conflict`; `steps` beside any of the others, or on a read or
gate entry, is `steps_carrier_conflict`. Both key on the table being
**present**, not on it being non-empty — a bare `[write.x.edit]` beside a
`path` is a conflict, never a silently ignored second carrier.

#### The command carrier

A `command` entry hands a read, a gate or a write to an established
external tool. The CLI spawns the declared argv itself — no shell, no word
splitting, no glob expansion — so every word the child receives is
readable off the model:

```toml
[read.review-state]
role = "review"
command = ["bin/review-state", "get", "{artifact}"]
keys = ["status"]
timeout = "5s"
output = "raw"          # stdout is the one key's value
exit_absent = [3]       # exit 3 with an empty stdout: no status recorded yet
env = { REVIEW_FORMAT = "plain" }
env_pass = ["REVIEW_TOKEN"]

[write.review-state]
role = "review"
command = ["bin/review-state", "set", "{artifact}"]
keys = ["status"]
timeout = "5s"
read_back = true
```

`role`, `keys`, `timeout` and a writer's `read_back = true` mean exactly
what they mean on a `path` entry.

##### Argv and placeholders

argv0 resolves one of three ways: a bare name through the CLI's own
`PATH`; a name carrying a path separator, like `bin/review-state` above,
against the directory of the model file; an absolute name as written. The
process working directory is never consulted — a separator-bearing argv0
in a model with no source file refuses before spawn rather than falling
back to it, as `flow-accessor-request-refused` at exit 2: the model, not
the environment, is what must change. A bare name missing from `PATH` is
the environment, and refuses as `flow-accessor-failed` at exit 3.

Two placeholders exist, and each is recognized only as a **whole** argv
element. `--file={artifact}` is not a placeholder; it, and any other
`{…}` token, is `command_unknown_placeholder`:

- `{artifact}` — the path the caller binds to the entry's `role` with
  `--artifact`. It must be absolute: a relative or `-`-prefixed path
  refuses before spawn rather than being resolved against a directory the
  tool does not share, as `flow-accessor-request-refused` at exit 2 —
  re-running the request unchanged cannot succeed.
- `{tag.<key>}` — the value this invocation binds for a declared tag key
  (`--tag <key>=<value>`). A key the model does not declare is
  `command_unknown_placeholder`. An unbound key, or one bound to a
  `-`-prefixed value a child could parse as a flag, refuses the request
  before spawn; a placeholder is never passed through literally.
  `flow read-state` runs every declared reader in turn, so it needs
  `--tag` for each `{tag.<key>}` any reader names; the refusal lands
  before the affected reader spawns, after any reader ahead of it has
  run.

`{tag.<key>}` at argv0 is `edit_tag_argv0`, for the reason
[the `edit` carrier](#the-edit-carrier) gives: the executable must be
readable off the model. `{artifact}` at argv0 stays admitted.

##### The interpreter deny-list

Inline shell is not a declared command. An argv carrying a listed
interpreter word followed, at **any** later position, by one of that
interpreter's own inline-code flags is `command_shell_interpreter` —
whatever precedes the interpreter (`env`, `nice`, `timeout`, `xargs`, or a
wrapper nobody listed), and matched on the word's basename, so
`/bin/sh -c` is `sh -c`:

| interpreter | inline-code flags |
| --- | --- |
| `sh`, `bash`, `dash`, `ksh`, `zsh`, `csh`, `tcsh`, `python` | `-c` |
| `ruby` | `-e` |
| `node` | `-e`, `--eval` |
| `php` | `-r` |

The list is **open**: an unlisted spelling (`python3`, `nodejs`,
`busybox`) is admitted, and the list grows only by amendment. Two forms
are out of scope by name and lint admits them — a shell string carried in
ONE word (`env -S "sh -c …"`), and an interpreter reading its script from
stdin (`sh -s`, bare `sh`, `python -`). `sh script.sh` is the sanctioned
wrapper form and never a defect: put the shell in a script and declare the
script. `intrastate lint --help-all` carries the full promise.

##### Output and exit mapping

Every invocation sends one flat JSON object of strings on stdin: the empty
object for a read or a gate, the planned values for a write, with a
removal crossing as the literal `<clear>`. What comes back depends on the
capability, and a non-empty stdout is always parsed before any exit status
is consulted:

- **read** — `output = "json"`, the default, expects a flat JSON object of
  strings with one member per declared key; a key the object omits is
  **unreadable**, never absent. `output = "raw"` takes the whole stdout,
  minus exactly one trailing newline, as the value of the entry's single
  key, and is admitted only when `keys` has one member. A nested document
  is read through `select`, below.
- **gate** — a JSON object carrying the string fields `verdict` (`allow`,
  `deny` or `indeterminate`) and `reason`. A well-formed deny with a
  non-zero exit is a deny, not a failure.
- **write** — nothing is parsed from stdout. A non-zero exit is a failure,
  but exit 0 is not success: the read-back through the role's reader is
  the only commit check.

An empty stdout means something only through a declared exit map, and only
for a process that exited on its own — a spawn failure or a signal is
never mapped, however broadly the map is written:

- `exit_absent` (read entries only) lists the exit codes that establish
  every declared key **absent**. Any other exit with an empty stdout — exit
  0 included — is an execution failure: a silent tool is a broken tool,
  not an answer.
- `exit_verdicts` (gate entries only) maps an exit code, written as a
  string key, to a verdict — `exit_verdicts = { "0" = "allow", "1" =
  "deny" }`. An unlisted exit refuses rather than reading as a verdict.

The child runs in its own process group under the entry's `timeout`, with
stdout capped at 1 MiB — an overflow is a failure, never a truncation. A
helper that leaves a background process holding the child's stdout or
stderr open refuses rather than waiting; see
[cli-output-contract.md](cli-output-contract.md#held-output-pipes-on-a-command-accessor).
Command entries refuse on Windows, Plan 9 and js.

##### Environment

The child does not inherit the CLI's environment. It is composed in four
layers, a later layer winning a collision:

1. `PATH`, `HOME`, `TMPDIR`, `LANG` and every `LC_*` variable, from the
   parent;
2. `env_pass` — whole parent variable names to forward, with no pattern. A
   name unset in the parent is not passed at all, rather than passed
   empty;
3. `env` — literal `NAME = "value"` pairs;
4. the overlay, `INTRASTATE_ROLE`, `INTRASTATE_CAPABILITY`,
   `INTRASTATE_ACCESSOR` and `INTRASTATE_PROTOCOL`, which tells a wrapper
   which entry invoked it and under which protocol version.

An `env` key or `env_pass` name starting with `INTRASTATE_` is
`command_env_conflict`, so the overlay is never shadowed silently. A
`steps` writer composes every step's environment the same way.

These keys, like `output`, `exit_absent` and `exit_verdicts`, configure
the spawned child, so lint refuses them on a `path` entry or an `edit`
writer, which spawn none, while `steps` spawns and admits `env` and
`env_pass`.

##### `--allow-commands`

A command in a model is code that runs when the model is used, so running
one takes an opt-in outside the model. Every `flow` verb carries
`--allow-commands`, off by default. Without it, a `command` or `steps`
accessor refuses before any child is spawned, as
`flow-accessor-request-refused` at exit 2, with a `detail` naming the
opt-in: the missing flag is a defect of the request, and re-running it
unchanged cannot succeed. `lint` does not carry the flag:
validation is ungated, so a model is reviewable before it is trusted.
`flow init-state` refuses a command-backed accessor whether or not the
flag is passed; see
[cli-output-contract.md](cli-output-contract.md#flow-init-state-and-how-a-seed-is-told-from-a-no-op).

##### What lint decides

The carrier owns six load categories, reported by `lint`. An entry
carrying several reports the first in this order:

- `command_and_path_conflict` — an entry declaring both `path` and
  `command`, or no carrier at all ([above](#the-carrier));
- `command_empty` — an empty `command` vector, or an empty element in it;
- `command_unknown_placeholder` — a `{…}` token other than a whole-element
  `{artifact}` or a whole-element `{tag.<key>}` naming a declared key;
- `command_shell_interpreter` — the interpreter form above;
- `command_output_shape` — `output`, `exit_absent` or `exit_verdicts` on
  an entry without a `command`; `output` on a non-read entry, or naming
  anything but `"json"` or `"raw"`; `output = "raw"` beside other than one
  declared key; `exit_absent` on a non-read entry; `exit_verdicts` on a
  non-gate entry, or mapping an exit to a value outside `allow`, `deny`,
  `indeterminate`;
- `command_env_conflict` — `env` or `env_pass` on an entry with neither a
  `command` nor `steps`; an `env` key or `env_pass` name carrying the
  reserved `INTRASTATE_` prefix.

`edit_tag_argv0` fires on a `command` entry too, and the three
`command_select_*` categories belong to `select`, below. Lint never sees
the tool: whether it exists, what it prints and how it exits are
invocation-time questions, so a model that lints clean can still refuse to
read.

##### Selecting keys out of a command's json output

By default a `command` read entry's stdout must be a flat JSON object of
strings, one member per declared key. A tool whose `--json` output is
nested is read through **per-key `select` tables** instead of a wrapper
script, so the tool's output shape lives in the model where lint can see
it:

```toml
[read.issue]
role = "issue"
command = ["kata", "show", "{tag.id}", "--json"]
keys = ["lifecycle", "owner"]
timeout = "5s"

[read.issue.select.lifecycle]
pointer = "/labels"      # an array of {"label": "..."} objects
element = "/label"       # reached inside each member
prefix = "lifecycle:"    # the one member starting with it, prefix stripped

[read.issue.select.owner]
pointer = "/issue/owner"
absent = ["null", "missing"]
```

- `pointer` (**required**) is an RFC 6901 JSON Pointer into the stdout
  document. Without a `prefix` it must reach a string, number or bool; a
  number or bool reads as its JSON text, and an object or array is
  unreadable.
- `prefix` projects one member of the array `pointer` reaches. Exactly
  one member starting with it reads as that member minus the prefix; no
  member is **established-absent**, since the tool reported the whole set;
  two or more is unreadable, never "the first". `element` (only beside a
  `prefix`) is a pointer applied inside each member, for an array of
  objects; omit it for an array of strings.
- `absent` declares which shapes mean "unset": `"null"` for a JSON null at
  the pointer, `"missing"` for a missing **final** token under a parent
  that exists. A missing intermediate node is the tool's shape changing,
  and stays unreadable whatever is declared.
- `unmatched` (beside a `prefix` or a declared `absent`) is the value the
  key reads in place of established-absent: when no member carries the
  prefix, or when the pointer lands on a shape `absent` declares. Two or
  more matches, a missing intermediate node, and every other unreadable
  shape stay unreadable.

An owned key that reads absent cannot be written: a rule writing it
requires it present, so a prefix projection with no match leaves the
issue with no rule that can move it. When the tool's "no label" means a
state of the lifecycle, declare that state as `unmatched` and as the
`[initial]` value, and declare the tag `required = true` (lint refuses
`unmatched` otherwise):

```toml
[tags.lifecycle]
provenance = "owned"
kind = "enum"
domain = ["filed", "resolving", "refining", "closed"]
single_valued = true
required = true

[read.issue.select.lifecycle]
pointer = "/labels"
element = "/label"
prefix = "lifecycle:"
unmatched = "filed"      # no lifecycle label reads as "filed"

[initial]
lifecycle = "filed"
```

An unlabelled issue then reads `filed`, and a rule matching `filed` claims
it with no seed step. A rule returning the issue to that state **writes**
`filed` — its `set.filed` steps run after the held value's `clear` arm
removes the label — rather than clearing the key: the reader can never
report the key absent, so a clear's read-back could never pass, and lint
refuses any reachable state that drops an always-present key.

A field the tool reports only in some states works the same way. An issue
carries `closed_reason` only once it is closed, so an open issue reads the
reason established-absent and no close rule could write it. Declare the
open state as `unmatched` beside the `absent` shapes that mean it:

```toml
[tags.reason]
provenance = "owned"
kind = "enum"
domain = ["open", "done", "wontfix", "duplicate"]
single_valued = true
required = true

[read.issue.select.reason]
pointer = "/issue/closed_reason"
absent = ["null", "missing"]
unmatched = "open"       # no closed_reason reads as "open"

[initial]
reason = "open"
```

An open issue then reads `open`, each close rule matches it and writes its
reason through that reason's `set` arm, and a reopen writes `open`. Only a
null or missing **final** token reads `open`: an `issue` object gone from
the output is the tool's shape changing, and stays unreadable.

`select` is opt-in per entry: an entry declaring none reads the flat
object exactly as before, and one declaring any must declare a table for
every member of `keys` and none for any other key. Lint proves the
declaration only, since it never sees the tool's output:
`command_select_placement` (a `select` on a `path`, raw, gate or write
entry), `command_select_key_mismatch` (the tables and `keys` out of
bijection), and `command_select_invalid` (a pointer that does not parse,
an empty `prefix`, `element` without `prefix`, a `prefix` filling a
set-kind tag, an `absent` member outside `{"null", "missing"}`, or an
`unmatched` that is empty, has neither a `prefix` nor a non-empty
`absent`, lies outside the tag's domain, or fills a tag not declared
`required = true`). An `unmatched`
of `<clear>` is refused as `reserved_tag_value`, as at every other site
that authors a tag value.

#### The `steps` carrier

A `command` writer hands the planned values to its tool on stdin, so a
tool that takes its input only as arguments — and changes state through
several calls, such as removing one label and adding another — needs a
wrapper script. A `steps` writer declares those calls in the model
instead. Each member of `keys` gets a `[write.<id>.steps.<key>]` table
with two arm tables, keyed by the tag's **values**:

```toml
[write.issue]
role = "issue"
keys = ["lifecycle"]
timeout = "10s"
read_back = true

[write.issue.steps.lifecycle.set]
resolving = [["kata", "claim", "{tag.id}", "--as", "{tag.session}"],
             ["kata", "label", "add", "{tag.id}", "lifecycle:resolving"]]
refining  = [["kata", "label", "add", "{tag.id}", "lifecycle:refining"]]
closed    = [["kata", "unassign", "{tag.id}"],
             ["kata", "label", "add", "{tag.id}", "lifecycle:closed"]]

[write.issue.steps.lifecycle.clear]
resolving = [["kata", "label", "rm", "{tag.id}", "lifecycle:resolving"]]
refining  = [["kata", "label", "rm", "{tag.id}", "lifecycle:refining"]]
```

- `set.<value>` (**required for every value** the tag can be planned) —
  the steps that make the key hold that value;
- `clear.<value>` (**required for every value a clearing rule can hold**,
  optional otherwise) — the steps that remove that value when the key
  holds it.

No step carries the planned value. Every element is literal argv in the
placeholder vocabulary of [the command carrier](#argv-and-placeholders) —
`{artifact}` and a whole-element `{tag.<key>}`, here naming an
**observed** key — so every executable word is readable off the
model, and the arm for `refining` simply spells `lifecycle:refining`. The
planned object still crosses on stdin, exactly as for `command`.

At apply, per planned key in `keys` order:

- **replace** — the key holds another value: `clear.<held>` (when that
  arm exists) runs, then `set.<planned>`;
- **re-assert** — the key already holds the planned value: `set.<planned>`
  alone;
- **remove** — a planned `<clear>`: `clear.<held>` alone, and nothing when
  the key is already absent.

When any `clear` arm is declared, the held value is read through the
role's reader **before** anything runs; if it cannot be read, the write
refuses and nothing is applied. Steps run in array order and stop at the
first non-zero exit or signal. A failure on the **first** step applied
nothing, so a compare-and-set placed first — like the claim above, when
the value it moves from declares no `clear` arm — refuses cleanly when it
loses. A rule that clears the key does not force those arms back: it owes
`clear` arms only for the values its own match can hold, so leaving the
compare-and-set's entry values arm-less keeps it first. A failure on a **later** step refuses with "the mutation may have
been applied and was not verified": earlier steps stand, and nothing is
retried or undone. Success is never read off exit status; the read-back
runs once, after the last step, and is the only commit check.

`steps` spawns, so it requires `--allow-commands` like `command` does. A
removal the model declares no `clear` arm for — `flow set-state --clear`
while the key holds a value with no `clear` arm, or a held value outside
the domain — refuses before any step as a defect of the request.

Lint proves the declaration under three categories:
`steps_carrier_conflict` (above), `steps_key_mismatch` (the tables and
`keys` out of bijection), and `steps_table_invalid` (a tag without a
finite domain — only an enum with a domain or a bool is admitted; a
missing `set` arm; an arm for a value outside the domain; an empty arm;
or a missing `clear` arm for a value some rule clearing the key can
hold). What a clearing rule can hold is read off its `eq`/`in` atoms on
the key — under `match` or `guard.all`, inherited ones included; a rule
with none can hold every value, and so owes an arm for each. Each step vector is checked by the argv rules of
[the command carrier](#the-command-carrier) and reports its categories:
`command_empty`, `command_unknown_placeholder`
(including a `{tag.<key>}` naming a key that is not observed),
`command_shell_interpreter`, and `edit_tag_argv0`.

#### The `edit` carrier

An `edit` writer rewrites **declared lines** of the artifact its `role`
binds. It spawns nothing, runs no shell, and does no word-splitting or
PATH resolution. Each member of the entry's `keys` gets its own
`[write.<id>.edit.<key>]` table, and that pair — entry and key — is the
identity a refusal names as `<id>.edit.<key>`:

- `anchor` (**required**) — an RE2 pattern that must select **exactly
  one** line;
- `replace` (**required**) — the whole replacement line, terminator
  excluded;
- `clear` (optional) — the disposition of a planned `<clear>`, from the
  closed set `{"line"}`.

Both required keys are required for a reason an author feels only at
apply time. An absent `anchor` is not "match nothing": the empty pattern
compiles to the everything-matcher and would select the sole line of a
one-line file. An absent `replace` is not "write nothing": it is the empty
LINE, so a still-matching anchor blanks that line's content and reports
success. Deleting a line is `clear`'s job, declared explicitly.

`keys` and the rule tables must be in **bijection** — a declared key with
no rule table, or a rule table for a key not in `keys`, is
`edit_key_mismatch`. That is what makes "every planned key has a rule" a
load-time guarantee rather than an apply-time surprise.

##### The two template vocabularies

`anchor` and `replace` do not share a vocabulary, because one of them is a
regexp:

- `replace` is **closed**. It admits `{<key>}` — the planned value of the
  ONE key this rule's table is named for, and no other key — plus
  `${N}` and `${name}` for the anchor's capture groups, `$$` for a literal
  `$`, and `{{` / `}}` for literal braces. Every other `{…}` or `$…` form
  is `edit_template_invalid`, **including a bare `$1`**, which
  `regexp.Expand` would have accepted. A `${…}` naming a group the anchor
  does not define is refused at load rather than expanding empty at apply.
- `anchor` opens a placeholder on the fixed prefix `{tag.` **only**.
  Every other `{`, `}` and `$` is RE2's: `\d{4}`, `a{2,3}`, `[{}]` and
  `^…$` are ordinary pattern text, and `{{` is **not** an escape here.
  What is refused is a `{…}` an author wrote MEANING a substitution — a
  brace opening a name of letters, digits, `_`, `-` or `.` — since
  `{tag.<key>}` is the only substitution an anchor admits. A literal brace
  is anchored by escaping it, `\{`. Defects here are
  `edit_anchor_invalid`, as is a pattern that does not compile as RE2.

`{tag.<key>}` is an **anchor-only** placeholder family. Writing it in a
`replace` is `edit_template_invalid`, because a `replace` admits its own
key and capture groups and nothing else. It names a tag the CALLER binds
at invocation, so the key must be declared with `observed` provenance —
an owned key or the reserved `recognized` key is structurally unbindable
and naming one is `edit_anchor_invalid`. A bound value is interpolated
**regexp-quoted**, so it matches literally and can never alter the
pattern's structure.

Do not confuse it with `{artifact}`, the argv placeholder a `command`
entry uses. The same `{tag.<key>}` spelling joins that argv vocabulary as
a whole-element form — `x{tag.nnnn}` is not a placeholder — so a command
reader can be addressed at the same row an edit writer anchors on. At
**argv0** it is refused as `edit_tag_argv0`: the executable must be
readable off the model, and a caller-bound argv0 makes the interpreter
deny-list unenforceable against a name that does not exist until
invocation. `{artifact}` at argv0 stays admitted, having no such promise
to break. `edit_tag_argv0` fires on a `command` entry of any kind,
including one carrying no `edit` table — it belongs to the argv
placeholder family, not to the carrier.

##### What lint decides, and what it does not

The carrier adds six **load-time** categories, reported by `lint`:
`edit_carrier_conflict`, `edit_key_mismatch`, `edit_anchor_invalid`,
`edit_template_invalid`, `edit_clear_invalid`, `edit_tag_argv0`.

It also mints six **apply-time** reason tokens, which ride a refusal's
detail and register in **no** category list:
`edit_anchor_unmatched`, `edit_anchor_ambiguous`, `edit_anchor_collision`,
`edit_anchor_unstable`, `edit_value_multiline`, `edit_clear_undeclared`.
The two sets are disjoint, and a consumer matching an apply-time token
against the load-category list will never find it. Lint cannot decide any
of them: whether an anchor still selects exactly one line is a property of
the **artifact at apply time**, not of the model. A model that lints clean
can still refuse to write.

##### Apply time

Every refusal is decided **before any byte is written**. Selection, the
cross-rule collision sweep and a post-rewrite re-anchor pass all run over
in-memory buffers, so a caller that sees one of these refusals knows the
artifact is untouched — it is exit 2, about the request, and re-running it
unchanged cannot help. The refusals are ordered: entry-level preconditions,
then `edit_value_multiline`, then `edit_clear_undeclared`, then per-rule
cardinality for every rule, then the collision sweep, then the re-anchor
pass.

The re-anchor pass is what stops a rewrite from quietly poisoning its
siblings. After the rewrite, EVERY rule of the entry — including one whose
key this invocation did not plan — runs its anchor again over the
post-edit buffer, and the pass asserts line **identity**, not cardinality:
a planned rule must still select its own rewritten line. A rule dropped
for being unplanned is precisely the one the invariant is about, because
the next invocation is the one that plans it.

Two apply-time properties are worth authoring against. A rewritten line
carries its own terminator, so CRLF and a missing final terminator survive
a rewrite, and a bare `\r`, NEL and U+2028 are line CONTENT rather than
line breaks. And a post-edit buffer equal to its input is not written at
all.

##### Read-back through the role's reader

A write entry requires `read_back = true`, and an `edit` writer's
read-back goes through the **reader bound to the same role** — the
carrier is a write-side choice and does not give the entry a reader of its
own. Where that reader is `command`-backed, the reader's own
preconditions are checked **before** the mutation rather than after it:
without the `--allow-commands` opt-in, or with a `{tag.<key>}` in the
reader's argv that this invocation left unbound or bound to a
`-`-prefixed value, the write refuses up front. Otherwise a caller would
be told the mutation "may have been applied and was not verified" for what
is purely a defect of the request.

Those three are refusals of the REQUEST and take the generic
request-refused code, naming the accessor. Refusals a line rule itself
minted take the distinct declared-line-edit code and report in
`findings[]`, one entry per subject — including an unbound `{tag.<key>}`
in a rule's own ANCHOR, which is a line edit and names the placeholder
rather than a reason token. See
[cli-output-contract.md](cli-output-contract.md), which fixes the envelope,
the three subject shapes a message can take, and both sets of six.

#### Gates

`[gate.<id>]` is the third accessor capability. It answers **allow, deny,
or indeterminate** — it reads nothing into the tag view and writes nothing.
A rule opts into one with a rule-level `gate` list:

```toml
[gate.change-window]
role = "release"
path = "release.window"
keys = ["phase"]
timeout = "5s"

[[rule]]
id = "begin"
gate = ["change-window"]
[rule.match.recognized]
in = ["build"]
[rule.guard.all.phase]
eq = "idle"
[rule.write]
phase = "building"
build-id = "pending"
```

Gates run **after** exact-one selection and before the plan is emitted.
That placement is the whole point: a gate never prunes a candidate the
model would otherwise have chosen, it denies a plan already chosen. Under
`flow resolve` a deny is the refusal `flow-gate-denied` — never a plan,
never a silent fall-through to a second row. `flow next` invokes no gate at
all unless `--evaluate-gates` is passed, and reports each id as
not-evaluated otherwise.

Naming a gate no `[gate.<id>]` block declares is refused as
`unknown_accessor`. An escape row may carry no gate list at all, even an
empty one.

### The root

`[initial]` declares the owned state a model starts from. Every
always-present owned key must be assigned here; one that is declared
always-present and omitted takes `graph-always-present-owned`.

```toml
[initial]
status = "draft"
```

A machine with no `[initial]` is rootless: lint reports
`graph-dangling-edge` against the model, because a transition graph with
no root has nothing to reach its rules from.

`[initial]` is not only a lint-time root. It is also the RUNTIME bootstrap
source, and `flow init-state` is what materializes it:

```console
$ intrastate flow init-state --model flow.toml --artifact state=./state.json
```

Materializing it is an EXPLICIT, PERSISTING act. No read verb, no artifact
load, and no accessor read path falls back to an `[initial]` value for a key
the artifact does not carry, so an un-seeded store is exactly what it looks
like: `flow next` reports every un-established owned key under
`unknown[].reason: absent`, and that report is where an operator meets the
wall `init-state` exists to remove. A cleared key stays absent for every
reader.

The scope is the FILE-BACKED write carrier — a `[write.<id>]` and
`[read.<id>]` pair declaring `path`. A model whose needed accessor is
edit-carried or command-backed is refused by `init-state`, because store
emptiness is undefined for a carrier with no JSON store; seed such a model
with explicit `flow set-state --write` instead.

Seeding is all-or-nothing over an EMPTY store: `init-state` seeds if and only
if every bound artifact carries no key, and then it seeds every `[initial]`
key. A store that already carries any key is a no-op success — nothing is
rewritten, nothing is repaired, and a cleared key is not resurrected. The
payload names the `[initial]` keys the store does not carry, so a torn or
post-clear state is visible; repairing one is an explicit `set-state`.

### Rules advance the state

An ordinary rule matches an outcome, guards on the current state, and
writes the next one:

```toml
[[rule]]
id = "submit"
[rule.match.recognized]
eq = "submit"
[rule.guard.all.status]
eq = "draft"
[rule.write]
status = "submitted"
```

`flow resolve --outcome submit` over `status = "draft"` selects this row
and returns the write as a **plan**. It applies nothing: `flow set-state`
is what writes, and nothing links the two calls.

A write **replaces**; it never merges. For a `set` key the array literal is
the whole new set, and on every other kind a multi-member value is refused
rather than truncated. Every key a `[rule.write]` block names must be an
owned tag — writing an observed or recognized one is `write_to_non_owned_tag`
— and a value outside its declared domain is refused at load, so the
declaration is never advisory on the path that persists.

#### Stepping a tag: `{ step = <n> }`

A retry counter or an escalation tier advances by one position per
transition. Rather than writing one rule per value, a write block may
assign the inline table `{ step = <n> }`, `n` a non-zero integer:

```toml
[[rule]]
id = "retry"
[rule.match.recognized]
eq = "retry"
[rule.guard.all.attempt]
lt = 5
[rule.write]
attempt = { step = 1 }
```

The loader expands the rule into one literal row per **admitted cell**: a
member of the tag's domain that satisfies every positive atom the rule
authors on that tag (`guard.all`, and `match` `eq`/`in`), each checked as
the runtime would. Above, cells `0..4` are admitted, so the rule loads as
`retry#0 … retry#4`, each guarding `eq = <cell>` and writing `cell + 1`. A
match `in` on the stepped tag narrows the cells rather than expanding
separately, and each row then MATCHES `eq = <cell>` instead of guarding it,
as it does under a match `eq` on the tag. The cell is always appended to the
row identity, even when only one is admitted. After loading, nothing distinguishes these rows from
hand-written ones.

The form is admitted only on an `int` declaring both `min` and `max`, or an
`enum` with a non-empty `domain`; on an `enum` the step moves `n` positions
through the domain. Everything else refuses at load under
`malformed_tag_declaration`: any other table shape, a zero or non-integer
step, another kind, an `int` whose width is not representable, an `enum`
domain that repeats a member or carries `#`, a rule admitting no cell, a
rule that both steps and clears one key, and — the **bound** — an admitted
cell whose stepped value leaves the domain (`rule retry write attempt: cell
9 steps to 10, which is above max 9`). `[initial]` and predicate literals
never take the form.

Four hazards are not visible from the form itself:

- An `enum` domain's authored **order** is the step order. Reordering a
  stepped domain changes the model, and no lint catches it.
- `unless` never excludes a cell from a step. An exclusion must be written
  as a positive `guard.all` atom; the bound refusal names any `unless` atom
  that failed to exclude the cell it reports.
- On an `enum`, the only atom that can exclude the terminal member is an
  `in` re-listing the domain minus that member.
- The admitted-cell count is the **lint** cost, not the load cost. Loading
  thousands of cells is fast; linting a few hundred can be slow enough that
  what you see is `lint` not returning, with nothing in-band to say why.
  The declared `min..max` width does not drive this — the admitted-cell
  count does — so narrow the rule's atoms to fix it.

#### Copying and comparing two tags

A tag that mirrors another — a published copy of a canonical value — would
otherwise take one rule per member to copy the value, and one more per
member to recognise that the two already agree. Two load-time forms write
that diagonal once: a write `{ from = "<tag>" }`, and the `guard.all`
comparisons `eq_tag` and `ne_tag`.

```toml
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
[rule.write]
mirror = { from = "status" }
```

As with a step, each rule expands into one literal row per **admitted
cell** — here a member of the SOURCE tag, `status`, that satisfies every
positive atom the rule authors on it; `unless` is not consulted. Each row
guards `status` `eq = <cell>` (a match `in` on the source narrows the cells
and each row then MATCHES `eq = <cell>`, as for a stepped tag), and the cell
is appended to the row identity: `flip#a`, `flip#b`, … Per cell:

- `mirror = { from = "status" }` writes the cell into `mirror`;
- `eq_tag = "status"` adds the `guard.all` atom `mirror` `eq = <cell>`;
- `ne_tag = "status"` adds the `guard.all` atom `mirror` `in` over every
  other member of `mirror`'s domain, since `guard.all` conjoins and there is
  no `ne` operator.

One rule's forms over one source share its cells, so a row reads one source
value throughout. No row carries `eq_tag` or `ne_tag`: lint, `graph` and
`flow` see only the literal rows, exactly as if they were written by hand.

The forms are fenced, and everything outside the fence refuses at load:

- Both tags are an `enum` with a non-empty `domain` or an `int` declaring
  both `min` and `max`, and both are the same kind. Neither is `recognized`,
  and a tag is never related to itself. An undeclared tag is `unknown_tag`.
- A `{ from }` source's domain must lie within the target's; the refusal is
  `malformed_tag_declaration` naming the first member or the bound outside
  it, as are a key both copied and cleared, a source the same rule steps,
  and a rule admitting no source cell. `{ from = "<clear>" }` is
  `reserved_tag_value`.
- `eq_tag` and `ne_tag` are admitted under `guard.all` only; under a match
  block or `guard.unless` they are `malformed_predicate_atom`, and so is an
  admitted source cell outside the compared tag's domain — narrow the source
  with a `guard.all` atom.
- There is no `lt_tag`, `in_tag` or other tag-operand form: those tokens
  stay unknown operators.

`ne_tag`'s `in` lists every other member of the compared tag, so over an
`int` it is as long as the declared width. As for a step, the admitted-cell
count is what lint pays for.

#### Removing an owned tag: `clear`

Absence from a write block never implies deletion. Removing an owned key is
a rule-level `clear` list, and normalization renders each named key as a
`<clear>` write:

```toml
[[rule]]
id = "ship-clean"
clear = ["build-id"]
[rule.match.recognized]
eq = "ship"
[rule.guard.all.phase]
eq = "building"
[rule.write]
phase = "shipped"
```

`clear` carries the same obligations a write does: an undeclared key is
`unknown_tag`, a non-owned one is `write_to_non_owned_tag`. A rule may
carry both blocks, as above, and the cleared keys join the written ones in
the plan's owned-key set.

`<clear>` is a **reserved TAG value**, refused in the three places a tag
value is authored: a `[rule.write]` block, `[initial]`, and any atom
literal. The `clear` list is the only way to produce it as a tag value,
and it surfaces the same way at the CLI: `flow set-state --clear <key>`,
never `--write key=<clear>`.

The reservation does not reach `[rule.emit]`. Emit keys are not TAG keys:
`[tags.<key>]` never declares one, nothing writes one, and their values
are never parsed or canonicalized. So `plan = "<clear>"` in an emit block
carries no clearing meaning there — it is the literal text, and it is
answered as that text.

Whether it LOADS is a separate question, and the model's own to answer. An
emit key MAY be declared in the top-level `[emit]` table
([below](#declaring-the-emit-vocabulary)); if `plan` is declared `enum`
over a domain that does not list `<clear>`, that row refuses at load as
`emit_value_out_of_domain`. Declare nothing and it loads, as it always
has.

Note the placement — `clear` is a rule-level key, so it precedes the first
`[rule.*]` sub-table. See
[rule-level keys](#rule-level-keys-and-where-they-go).

#### Deciding without advancing

A real flow is mixed. Some rows edit the record; the rows that refuse must
say *why* and change nothing. `advance = false` is how a state-machine rule
declares the second shape:

```toml
[[rule]]
id = "lock-no-gate"
advance = false
[rule.match.recognized]
eq = "lock"
[rule.guard.all.gate_written]
eq = "false"
[rule.emit]
op = "stopped:no-gate-written"
why = "the record carries no gate response"
```

`flow resolve --outcome lock` selects this row and answers with its `emit`
and the disposition the declaration assigns it, and with `writes` and
`next` both **empty**. There is nothing for `flow set-state --plan -` to
apply, so a refusal can never be reported as a successful write.

The marker is per rule, not per model: a sibling rule carrying
`[rule.write]` still advances, and one model both applies and refuses.

Four things make it a declaration rather than a loophole:

- It is **explicit**. A rule that simply omits `[rule.write]` is still
  `malformed_rule_shape` — an author who *forgot* the block gets the same
  refusal as before. Only the literal `advance = false` lifts it;
  `advance = true` restates the default and changes nothing.
- It requires `[rule.emit]`. A row that neither advances nor answers is
  inert — selectable, and contributing nothing a caller can branch on —
  so `malformed_rule_shape` refuses it.
- It refuses a `[rule.write]` block or a `clear` list on the same rule.
  Both would advance the state the marker says the row leaves alone.
- It refuses on an escape row (`malformed_escape_declaration`) and on a
  decision-table rule, where the class already fixes that nothing advances.

To graph lint the row is a **modeled self-loop**: it is an ordinary row
bound to an outcome, so it counts as an outgoing edge and its node is not
reported `graph-dead-end` — unlike an escape row, which is a resolver
rescue rather than a decision and never counts as progress. It changes no
owned value, so it satisfies a terminal predicate only if the *unchanged*
state already did, and it declares no failure class, so it never closes
coverage as `graph-coverage-closed-by-escape`.

Note the placement — `advance` is a rule-level key, so it precedes the
first `[rule.*]` sub-table. See
[rule-level keys](#rule-level-keys-and-where-they-go).

### Terminals are predicates, not state names

`terminal` lists the names of `[context.<name>]` blocks, and each block is
a predicate over owned tags:

```toml
terminal = ["approved", "rejected"]

[context.approved]
[context.approved.match.status]
eq = "approved"

[context.rejected]
[context.rejected.match.status]
eq = "rejected"
```

Naming a value directly — `terminal = ["approved"]` with no matching
`[context.approved]` — is refused at load as `unknown_context`. The
indirection buys expressiveness: a terminal can be a predicate over
several owned tags at once, which a bare state name cannot express.

A reachable non-terminal state with no outgoing rule is a
`graph-dead-end`: the machine can arrive somewhere it can never leave and
was never declared finished.

### Covering the state space

Coverage applies per outcome, as it does for a table. `submit` guarded on
`status = "draft"` accounts for one of `status`'s four values, so lint
refuses until the other three are covered. Two ways to close it:

- **Pin the remaining transitions.** If `submitted` should also accept
  `submit` as a no-op, author that row. Coverage is then *proved*.
- **Add an escape row for the outcome.** The request is legal but the
  state does not admit the transition, so it is rescued rather than
  refused.

```toml
[[rule]]
id = "submit-otherwise"
escape = ["no_match"]
[rule.match.recognized]
eq = "submit"
```

`flow resolve --outcome approve` over `status = "draft"` then selects
`approve-otherwise` and returns `escaped: true` with
`escape_class: "no_match"`, instead of refusing. The group takes the
`graph-coverage-closed-by-escape` advisory — informational, exit 0 — which
is how an author sees the model is leaning on a default rather than
enumerating.

## Authoring a decision table

A decision table's rows claim cells. Each row binds the outcome with a
`[rule.match.recognized]` atom and discriminates the cell with **guard**
atoms:

```toml
outcomes = ["decide"]

[model]
id = "pricing"
version = 1
class = "decision-table"

[tags.recognized]
provenance = "recognized"
kind = "enum"
single_valued = true
required = true

[tags.tier]
provenance = "observed"
kind = "enum"
domain = ["free", "paid"]
single_valued = true
required = true

[tags.region]
provenance = "observed"
kind = "enum"
domain = ["eu", "us"]
single_valued = true
required = true

[[rule]]
id = "free-eu"
[rule.match.recognized]
eq = "decide"
[rule.guard.all.tier]
eq = "free"
[rule.guard.all.region]
eq = "eu"
[rule.emit]
plan = "basic"
dpa = "required"
```

This snippet shows one row of the table's shape, not a complete model:
`tier × region` has four cells and only `free-eu` is claimed, so linting
it as written yields a blocking `graph-coverage-gap`. A real table covers
all four cells, whether with one row per cell or with rows whose guard
atoms pin fewer dimensions and so span several, and closes any remainder
with the escape row below.

`[rule.emit]` is the row's answer: a flat block of string values, returned
by `flow resolve` under the `emit` key. Its keys are not TAG keys —
`[tags.<key>]` never declares one, nothing writes them, and they take no
part in selection. They MAY carry their own declaration, in the top-level
`[emit]` table.

#### Declaring the emit vocabulary

Left undeclared, an emit block is free text: a misspelled key or a typo'd
value loads clean and is answered verbatim, because nothing knows what the
key was supposed to be. Declaring the vocabulary makes it a checked fact.

```toml
[emit.plan]
kind = "enum"
domain = ["basic", "pro"]

[emit.dpa]
kind = "enum"
[emit.dpa.domain]
gate = ["required"]
clear = ["none"]
```

`kind` is required and is one of `enum`, `bool`, `int`, `scalar`. `set` is
not admitted, because an emit value is one authored string rather than a
member sequence. Only an `enum` takes a `domain`; `scalar` admits any
value and is the documented escape hatch for a key you want ADMITTED but
not checked.

The `domain` key has two spellings. `domain = [...]` is a flat member
array. `[emit.<key>.domain]` is a sub-table whose keys are your own
disposition tokens and whose values are member arrays — the domain is the
union, each member carries the one disposition it is listed under, and
`flow resolve` surfaces that token in its `dispositions` object. intrastate
fixes no disposition vocabulary and never interprets a token.

Declaring is **opt-in and whole-model**. The trigger is the COUNT of
declared keys, so a model with no `[emit]` table — or a bare `[emit]` with
no sub-tables — behaves exactly as it does today and no new refusal is
reachable. Declare ONE key and the whole model is strict: every rule's
emit keys must be declared, on ordinary and escape rows alike.

Three refusals become reachable, all at load, so `intrastate lint` exits
nonzero and `flow resolve` answers `flow-model-invalid`:

- `malformed_emit_declaration` — the declaration itself is ill-formed: an
  unknown `kind`, an `enum` with no usable domain, an empty or duplicated
  member, a `domain` on a non-enum kind, an empty disposition token.
- `unknown_emit_key` — a rule emits a key `[emit]` does not declare.
- `emit_value_out_of_domain` — an authored value is outside its key's
  declared domain, is not a `bool` token, or is not an `int` literal.

An emit declaration is not a tag declaration: it takes no `provenance`, no
`min`/`max`/`elements`/`single_valued`/`required`, and a declared emit key
is still barred from match, guard, write, and accessor use. It is also
author-owned and unversioned — widen or narrow a domain by editing the
model, and nothing checks the edit against a history. A declared key no
rule emits, and a declared member no rule authors, are findings of no
tier.

`models/examples/pricing-decision-table.toml` and
`models/examples/routing-decision-table.toml` both ship declared; the
second is the partitioned-domain worked example.

### Discriminate with guard atoms, not `[rule.match.<key>]`

**A decision table's discriminating dimensions must be authored as
guard atoms — `[rule.guard.all.<key>]` or `[rule.guard.unless.<key>]` — not
as `[rule.match.<key>]`.** This is the one authoring choice that
lint cannot forgive quietly, and it is easy to get wrong because the two
blocks share a syntax and overlap on the operators most tables reach for:
`eq` and `in` are admitted in either. They are not interchangeable beyond
that overlap — a guard atom must satisfy the
[operator/kind matrix](#guard-and-match-atoms) while a match atom takes
only `eq` and `in`, over any kind — so a block swapped for the other can
turn from silently-accepted into a loader refusal depending on the
operator. The failure this section is about is the silent one.

The reason is what each block does to the coverage claim. A **match** atom
*scopes* the row group — it decides which rows are compared against one
another — and contributes **no dimension** to the product lint proves
exhaustiveness over. Only `guard.all` and `guard.unless` atoms collect as
dimensions. A table discriminated by match atoms therefore ranges over an
empty product, which any single row's coverage equals, so the group closes
clean **whether or not the table is complete** — a silent green over a
table with holes in it.

Lint refuses that silence for this class. A `decision-table` group whose
scoped product has zero participating dimensions takes
`graph-unprovable-coverage` carrying `reason = no-participating-dimension`,
naming the group and pointing at the guard-atom remedy. Over a
`state-machine` the same shape is legitimate and stays silent — a machine's
group may genuinely range over no guard dimension.

With the dimensions authored as guards, lint proves the table for real:
`graph-coverage-gap` reports, per unclosed failure-class arm, how many of
the product's cells are uncovered and over which dimensions; `graph-overlap`
names two rows that both claim one, and the table is only green when every
cell is claimed exactly once.

### The escape row: the "otherwise" idiom

An ordinary catch-all row overlaps every other row and yields
`flow-ambiguous-match`. The way to author a default is an **escape row**
rescuing `no_match`:

```toml
[[rule]]
id = "otherwise"
escape = ["no_match"]
[rule.match.recognized]
eq = "decide"
[rule.emit]
plan = "unclassified"
```

An escape row carries no write block, no `clear`, and no gate — but it may
carry its own `[rule.emit]`, and a plan it rescues returns that row's
answer with `escaped: true` and the `escape_class` that was rescued.

Two things to know about it:

- **Rescue is scoped per outcome.** A table over an N-outcome alphabet
  needs N escape rows — or one rule whose match block uses an `in` atom
  over the outcomes, which expands to N rows. An outcome with no rescue row
  is not silently defaulted: its group takes its ordinary
  `graph-coverage-gap`.
- **Closing by escape is reported.** A group whose coverage is closed by a
  bare escape row rather than proved over its declared domains takes the
  `graph-coverage-closed-by-escape` advisory. It is informational and does
  not fail the lint, but a bare green is deliberately not available: the
  advisory is how an author sees that the table leans on its default
  instead of enumerating.

## Invoking a decision table

A decision table declares no owned tag, so no reader is invoked and
`--artifact` is not required. The discriminating dimensions arrive as
`--tag`, and `--outcome` is required exactly as it is for a state machine:

```sh
intrastate flow resolve --model pricing.toml \
  --outcome decide --tag tier=free --tag region=eu --as=json
```

The answer is `rule` plus `emit`; `next`, `writes`, `clear`, `owned`, and
`readers` are all empty over this class. See
[cli-output-contract.md](cli-output-contract.md) for the payload.

### Passing a set-valued tag

A `set` tag's value crosses as a JSON array literal, and the model's
declaration is what tells the parser to expect one:

```sh
intrastate flow resolve --model triage.toml \
  --outcome triage --tag 'labels=["security"]' --tag severity=3 --as=json
```

**An undeclared tag is a pure carrier.** A `--tag` naming a key the model
does not declare is admitted verbatim — byte-preserved, array literals
included — and is never canonicalised, conformed, or kind-checked. It
echoes in the payload's `observed` field exactly as it was spelled on argv.
With no declaration there is no kind to check, so nothing about the value's
shape can refuse it.

This is what lets a caller pipe a **producer's whole tag output** through
one invocation without first declaring every key in it: the model declares
the keys its rules actually discriminate on, and the rest ride along as
inert context. The only refusals an undeclared key can reach are the flag
grammar (`--tag` takes `name=value`), the provenance guards
(`flow-tag-reserved`, `flow-tag-owned`, `flow-tag-duplicate`), and the
empty-value arm — `--tag x=` is `flow-tag-invalid` ("the tag `x` was given
an empty value"), because an empty observed value is indistinguishable from
unset whether or not a declaration exists.

Declaring a key is the opt-in tightening: admission then enforces that
declaration's kind and domain, and a `set` declaration is what makes an
array literal parse as a set — re-canonicalised on the wire (sorted,
duplicate-free, compact) rather than carried verbatim. A declared scalar
handed an array literal refuses `flow-tag-invalid` ("the tag `x` is not
set-valued"), and that message is now truthful: there is a declaration, and
it is what the message reports.

Declaring an unguarded tag costs the coverage product nothing — only guard
atoms contribute dimensions, so a declared-but-unguarded tag adds no cell to
prove. Declare one when you want its values held to a domain:

```toml
# received and ignored by the rules; declared so the array literal is
# parsed as a set and its members are held to `elements`
[tags.labels]
provenance = "observed"
kind = "set"
elements = ["security", "docs"]
required = true
```

The trade is that an undeclared key is carried **silently** — a misspelled
key is just another carrier, not an error. The diagnosis is the echo: every
carried key sits beside the declared ones in the same `observed` map, so a
stray spelling is visible in the payload.

## References

1. Mealy, G. H. (1955). "A method for synthesizing sequential circuits."
   *The Bell System Technical Journal*, 34(5), 1045–1079.
   doi:[10.1002/j.1538-7305.1955.tb03788.x](https://doi.org/10.1002/j.1538-7305.1955.tb03788.x)
2. Moore, E. F. (1956). "Gedanken-experiments on sequential machines." In
   C. E. Shannon & J. McCarthy (Eds.), *Automata Studies*, Annals of
   Mathematics Studies 34 (pp. 129–153). Princeton University Press.
   Reprinted De Gruyter, doi:10.1515/9781400882618-006.
3. Sipser, M. (2013). *Introduction to the Theory of Computation* (3rd
   ed.). Cengage Learning. Definition 1.5, p. 35; p. 36; Definition 1.37,
   p. 53.
4. Hopcroft, J. E., Motwani, R., & Ullman, J. D. (2007). *Introduction to
   Automata Theory, Languages, and Computation* (3rd ed.).
   Pearson/Addison-Wesley. §2.2, p. 45 (determinism); §2.2.3, p. 48
   (transition tables); p. 44 (inaccessible states); p. 67 (dead/trap
   states).
5. Dijkstra, E. W. (1975). "Guarded commands, nondeterminacy and formal
   derivation of programs." *Communications of the ACM*, 18(8), 453–457.
   doi:[10.1145/360933.360975](https://doi.org/10.1145/360933.360975)
6. Harel, D. (1987). "Statecharts: a visual formalism for complex
   systems." *Science of Computer Programming*, 8(3), 231–274.
   doi:[10.1016/0167-6423(87)90035-9](https://doi.org/10.1016/0167-6423(87)90035-9)
7. Vanthienen, J., & Dries, E. (1992). *Developments in Decision Tables:
   Evolution, Applications and a Proposed Standard.* Onderzoeksrapport
   9227, Katholieke Universiteit Leuven.
8. Kavanagh, T. F. (1960). "TABSOL: a fundamental concept for
   systems-oriented languages." In *Proceedings of the Eastern Joint
   IRE-AIEE-ACM Computer Conference*, 117–136.
   doi:[10.1145/1460512.1460522](https://doi.org/10.1145/1460512.1460522)
9. IBM (1962). *Decision Tables: A Systems Analysis and Documentation
   Technique.* IBM General Information Manual, form F20-8102.
10. CODASYL (1982). *A Modern Appraisal of Decision Tables: A CODASYL
    Report.* Report of the Decision Table Task Group. ACM. (The task group
    was initiated in 1973 and reported in 1982; the report is often
    misdated to the 1960s.)
11. Jorgensen, P. C. (2014). *Software Testing: A Craftsman's Approach*
    (4th ed.), Ch. 7 "Decision Table-Based Testing", pp. 117–131. CRC
    Press.
12. Reinwald, L. T., & Soland, R. M. (1966). "Conversion of limited-entry
    decision tables to optimal computer programs I: minimum average
    processing time." *Journal of the ACM*, 13(3), 339–358. (Part II:
    *JACM* 14(4), 1967, 742–755.)
13. King, P. J. H. (1968). "Ambiguity in limited entry decision tables."
    *Communications of the ACM*, 11(10), 680–684.
    doi:[10.1145/364096.364113](https://doi.org/10.1145/364096.364113)
14. Object Management Group (2024). *Decision Model and Notation (DMN),
    Version 1.5.* OMG document formal/24-01-01. §8.1, §8.2.4, §8.2.9,
    §8.2.11. <https://www.omg.org/spec/DMN/1.5/>

### Prior work in this project

The design research behind intrastate lives in the sibling
`state-machines` repository, whose `research/state-machines-research.md`
carries a reference list for the transition-system side — Harel, the
actor and CSP lineage, state-machine replication, and the
agent-as-state-machine literature.

That list has **no decision-table entries**. The design research was
state-machine-first, and the decision-table class arrived later without a
literature pass. The decision-table references above are therefore new
work rather than a restatement of that survey, which is also why the
FSM-versus-decision-table contrast below could not be sourced from it.

### A note on what is *not* cited

No source here contrasts decision tables with finite state machines
directly. The literatures developed separately — decision tables in
commercial data processing, state machines in automata theory and circuit
design — and the closest authoritative statement is DMN's, that decision
modeling "complements process modeling," which is a contrast with BPMN
process models rather than with FSMs. The framing in this document that
the two classes answer different questions is therefore intrastate's own,
not a claim borrowed from the literature.
