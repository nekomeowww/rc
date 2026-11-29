---
name: alint-style-miner
description: Mine latent architectural and coding-style patterns from git commits, PRs, or code-review feedback into atomic `alint` TOML rules (`rule.alint.toml`), then recursively calibrate them against `before`/`after` snapshots using a small fast model (`alint --rule-concurrency 20`) until precision and recall converge. Use when the user wants to codify recurring code-review tastes, package-splitting conventions, or implicit architectural rules into automated `alint` rulesets.
---

# alint-style-miner

Distill implicit architectural taste from real refactorings or review comments into **repo-agnostic, atomic `alint` rules** (`rule.alint.toml`) that small fast models can enforce reliably across a codebase at high concurrency.

## Core Principles

1. **Encode latent patterns, not package names or patch answers**:
   - Describe *how to split packages, isolate boundaries, and extract primitives* — never hardcode a specific repo's internal package names or spoil the exact fix for one commit.
   - A well-written rule transfers across repositories (for example: separating server wiring from inline middleware configuration, separating handler business logic from wire error serialization, extracting hand-rolled concurrency mechanics into reusable primitives).
2. **One rule = one single-file observable smell**:
   - Small models (e.g., 35B MoE / flash models) excel at single-concern binary judgments with concrete local signals and explicit exclusions.
   - Never bundle 5 unrelated style preferences into one giant prompt, and never require cross-repository call-graph reasoning that isn't visible in the file under review.
3. **Always calibrate against real `before` / `after` ground truth**:
   - Every refactored commit provides a **positive sample** (`before`, must flag) and a **negative sample** (`after`, must pass), plus unrelated files as **negative controls** (must pass).
   - Never ship an uncalibrated rule.

## Workflow

### 1. Gather Inputs & Fan Out Rule Mining

Given a commit range (e.g., `base..HEAD`), PR list, or user review notes:

1. Group related commits by architectural concern (e.g., error boundaries, middleware extraction, concurrency primitives, fail-closed auth).
2. Spawn parallel read-only sub-agents (`research`), one per concern, to inspect `git show` diffs and return:
   - Proposed kebab-case rule name
   - The **latent architectural principle** (repo-agnostic)
   - Concrete **single-file observable smell signals**
   - **Explicit exclusions** (tests, the primitive/middleware/mapper packages themselves, stdlib/framework callbacks with fixed signatures, 1-line trivial wiring)
   - At least 1–2 real `(commit_before, commit_after, file_path)` calibration pairs plus 1 tricky negative control.

### 2. Draft Atomic `rule.alint.toml` Files

For each rule, write `<rules-dir>/<rule-name>/rule.alint.toml`:

```toml
name = "<rule-name>"
builtInAgent = "basic-structured"
instruction = """
You are reviewing a single <Language> source file for <one clear architectural concern>.

Principle:
<2-3 sentences stating the latent pattern without hardcoding repo-specific package names.>

Report a violation when this file does any of the following:
1. <Concrete local signal #1>
2. <Concrete local signal #2>

Anchor the finding on <exact line to anchor>. Suggest <abstract target shape without spoiling exact repo symbols>.

Do NOT report:
- <Explicit exclusion #1>
- <Explicit exclusion #2>
- Test files.

Judge only what this file shows. If an exclusion applies, return no finding.
"""
```

Wire the rules in `alint.config.toml` using group `files` / `ignores` (never `includeFiles` inside a rule) starting at `"warn"`.

### 3. Recursive Calibration Loop

Extract the `before` and `after` snapshots into a scratch directory (e.g., `before/<case>.<ext>` and `after/<case>.<ext>`), install the local plugin, and run `alint` with the target small model:

```sh
alint plugin install --config alint.config.toml
alint --config alint.config.toml \
  --model <fast-small-model> \
  --rule-concurrency 20 \
  --no-cache \
  --format json \
  before after > result.json
```

Evaluate the confusion matrix:

- **False Negative (`before` missed)**: Inspect why the small model missed it; sharpen the local observable signal without leaking the exact answer.
- **False Positive (`after` or negative control flagged)**: Add or tighten an explicit exclusion or `ignores` glob.
- Repeat until `before` recall = 100% and `after` / negative-control false positives = 0%.

### 4. Repo-Wide Generalization Check & Promotion

1. Run the calibrated rule against a sample of untouched files in the repository (`alint --model <model> --rule-concurrency 20 <dir>`).
2. Confirm any new findings are genuine latent-pattern improvement opportunities (which can then be delegated to sub-agents to propose fixes) rather than noise.
3. Land new rules in the repo's `alint.config.toml` at `"warn"` first; promote to `"error"` once proven quiet across real PRs.
