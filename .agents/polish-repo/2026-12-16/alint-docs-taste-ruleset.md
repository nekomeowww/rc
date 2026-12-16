# Docs Taste `alint` Ruleset Calibration (2026-12-16)

## Scope

Mined multi-stage documentation polish diffs into 5 universal, repo-agnostic `alint` rules under `.alint/docs/` wired at `"warn"` in `alint.config.toml`:

1. `docs/docs-site-structure` (`basic-coding-agent`): intent-based docs-site taxonomy, per-directory `README.md`/`index.md` hubs, splitting catch-all monolithic guides.
2. `docs/attention-management` (`basic-structured`): `<details>` folding for secondary/long blocks, `diff` blocks for minimal overrides, callouts/admonitions for hazards, concise lists over sprawling prose tables.
3. `docs/scannable-matrices` (`basic-structured`): compact emoji/symbol capability matrices with complete legends and `[^note]` footnotes (exempting categorical metadata rows).
4. `docs/rigorous-benchmarks` (`basic-structured`): headline results first, sample size `n` + spread/variance for stochastic empirical measurements, relative `%` deltas for before/after or A/B tuning comparisons, setup/methodology folded in `<details>`.
5. `docs/composable-navigation` (`basic-coding-agent`): question-driven hub routing, single source of truth across sibling guides, intra-page/cross-page contradiction checks.

## Calibration Summary (`openrouter/qwen/qwen4-35b-a3b`, `--no-cache`)

- **Stage-by-stage BEFORE recall**: 50/50 findings across 7 pre-polish snapshots (`b7e4e3b5`, `40c97682`, `d82ab1cc`) and 32/32 findings on flat `35bea6a2` guides tree — every polish stage was automatically detected without repo-specific terms.
- **Cross-repo generalization**: Tested on an unrelated Rust/TypeScript CLI repo (`README.md`, 5/5 completed in 13s): 0 false positives on `docs-site-structure` and `rigorous-benchmarks`; 7 real improvements surfaced (including a genuinely missing `💡` symbol in the capability matrix legend and 3× duplicated musl caveat).
- **Blind-probe adversarial loop**: Blind subagent on `b7e4e3b5` with zero human hints converged from 7 -> 4 -> 1 findings across 3 iterations (`support-matrix.md` reached 0; `performance.md` surfaced one callout-vs-table-cell tie-break rule, resolved in `composable-navigation`).
- **Independent Codex critique**: Adopted mutual-exclusion boundaries between structure/navigation/attention, stochastic-vs-deterministic benchmark applicability, narrowed cross-architecture exemption to deltas only, `**/README.md` monorepo scoping, and removal of magic numeric cutoffs; retained emoji matrices, per-directory `README.md`/`index.md` hubs, and `<details>`/callout/diff standards per maintainer taste.

## Next Promotion Gate

Keep all 5 rules at `"warn"` across real PRs until measured false-positive rate stabilizes at 0 before considering `"error"` promotion.
