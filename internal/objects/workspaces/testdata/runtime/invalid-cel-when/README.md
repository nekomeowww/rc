# invalid-cel-when

NOTICE: pins current behavior; ADR 0016 changes it.

A RuntimeDefinition has a `match.when` CEL expression that does not
compile. Today the compile error is swallowed, the definition never matches,
and nothing reports the problem.
