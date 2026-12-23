# invalid-cel-when

A RuntimeDefinition has a `match.when` CEL expression that does not compile.
ADR 0016 makes such a definition not accepted: it is never a candidate, and
the Workspace lists it under `resolution.runtime.skipped` with the compile
error as the reason. The Workspace resolves with the built-in preset.

Until the RuntimeDefinition controller sets the `Accepted` condition, the
resolver's caller compiles the expression and treats a compile failure as not
accepted.

Before ADR 0016 the compile error was swallowed, the definition never matched,
and nothing reported the problem.
