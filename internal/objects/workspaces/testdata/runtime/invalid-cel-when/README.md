# invalid-cel-when

A RuntimeDefinition has a `match.when` CEL expression that does not compile.
ADR 0016 makes such a definition not accepted: it is never a candidate, and
the Workspace lists it under `resolution.runtime.skipped` with the compile
error as the reason. The Workspace resolves with the built-in preset.

The RuntimeDefinition controller sets `Accepted=False` with the compile error
in its message. `definitions.yaml` carries that condition, and the skipped
reason is the condition message.

Before ADR 0016 the compile error was swallowed, the definition never matched,
and nothing reported the problem.
