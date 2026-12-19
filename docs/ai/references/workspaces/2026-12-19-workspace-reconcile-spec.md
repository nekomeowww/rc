# Workspace reconciliation refactor

**Status** — Historical proposal for incremental implementation and review. The initial scope covers the main Workspace reconciliation path and its tests. [ADR 0015](../../../adr/0015-controller-responsibilities.md) records the subsequent decisions on controller boundaries and status publication.

**Acceptance goal** — A maintainer reading a branch and its interfaces can identify the source of each input, the condition that determines the next step, every object the branch may create, reuse, update or delete, and where the pass ends. Opening an implementation should only be necessary to understand a query algorithm, a calculation or a write protocol.

This proposal revises the Workspace orchestration rules in the [earlier controller specification](2026-12-18-workspaces-controller-refactor-spec.md). It retains the existing stores, configuration snapshots, pure planning and `reconcilex` control flow. It drops the requirements for four predetermined value objects, a common feature callback pipeline and at most one status write per pass. Other controllers and independent defects retain their own decisions. Use the [shared glossary](../../../TERMS_AND_CONCEPTS.md) for domain terms.

## Problem

To answer “Will this Workspace create a new Home?”, a maintainer has to follow a chain of private functions and remember which steps have already modified `ResolvedWorkspace`. Reading the clone source's volume mode involves a query, an identity check and failure classification. Reporting that Home is being provisioned can also create PVCs for Prefix Environments. The function boundaries hide the resource operations that matter to the reader.

A zero value can mean either “not observed yet” or “confirmed absent.” If a dependency is missing, the controller can publish status before computing later fields. Copying the entire intermediate object into status makes it hard to tell which existing observations will survive.

Tests have the same navigation problem. Changing the Pod replacement rules requires searching several feature files for topology hash assertions. Grouping regressions by the audit that found them makes the relevant behavior hard to locate.

## Mental model

Treat a reconciliation pass as a request triggered by an external change. Read it like a CRUD handler. Find the object, derive the necessary values, decide locally and issue specific operations. Readers should be able to skip the calculation details and still predict what the request will do.

| Concept | Workspace example | Question the reader can answer |
| --- | --- | --- |
| Data sources and queries | Workspace, configuration snapshot, Pods and PVCs returned by stores | Which object did we read? When do we need a live check? What does absence mean? |
| Derived values, like computed properties | Image, volume mode, capabilities and topology derived from observations | Which inputs determine the result? Can this computation affect external state? |
| Response to change, like an effect | Local decisions and explicit writes in the current branch | What triggers each write? Can we continue if it fails? |
| View | Status, conditions and generations | What have we observed? What remains unknown? |
| Next trigger | Watch, retry, awaited event or delayed requeue | Which change permits progress? Is it safe to run again? |

The analogy describes responsibilities. Kubernetes caches can lag and a sequence of writes can succeed only in part. A successful write does not guarantee the next cached read will see it. Keep the live reads, durable checkpoints and fresh observations required for recovery. Avoid adding a reactive runtime, cross-pass memoization or nested reconcilers.

## User stories

1. As a maintainer, I can see each resource read and write in the branch so I can predict which objects a condition change affects.
2. As a maintainer, I can trace a local value from its source to its use and spot ordering dependencies before moving a step.
3. As a query caller, I can distinguish absence, identity conflicts and read failures so I can choose whether to wait, reject or retry.
4. As a configuration maintainer, I can define defaults, override precedence and validation once for both startup and reload.
5. As a storage maintainer, I can distinguish a new Home, an existing Home, a recoverable archive and a lost Home so an empty replacement cannot mask data loss.
6. As a Workspace user, I can keep using my existing Home after the default volume mode changes.
7. As a Workspace user, I can rely on the controller to resume an interrupted claim after restart without a second Pod competing for the same Home.
8. As a runtime maintainer, I can see when the controller selects and records an image so a failed status write cannot start the wrong image.
9. As a Worktree user, I can release access during suspension even while the dependency is being deleted.
10. As a status consumer, I can identify the input generation behind each condition and detect stale observations.
11. As a status maintainer, I can distinguish an unknown value, an observation and an explicit clear when reviewing an early return.
12. As a test author, I can add positive and negative cases for the same decision at one test entry point.
13. As a reviewer, I can verify recovery by observing the next reconciliation after a failure, even when the implementation changes.
14. As a release maintainer, I can verify the full lifecycle in an isolated Kind cluster with real watches, storage and runtime behavior.

## Design decisions

### Responsibilities

| Owner | Responsibility | Decision visible to the caller |
| --- | --- | --- |
| Query or store | Encapsulate indexes, selectors, name fallbacks, identity checks and cached versus live reads. Return objects or errors with defined meanings. | Whether absence means wait, create or reject |
| Model | Derive domain facts and reusable values from supplied observations. Use existing pure planners for complex constraints. | How to use the result and when to persist it |
| Configuration | Validate explicitly at load, reload or input-specific resolution. Own defaults and overrides. | Which resolved snapshot applies to this pass |
| Controller | Obtain local values, evaluate conditions, issue operations, publish results and choose the exit. | The branch itself shows the business order |
| Resource writer | Persist one change to one identified object with concurrency protection and a defined result. | When to write and whether the next operation can proceed after failure |

Reuse the Workspace model, runtime Pod and WarmPool stores, configuration modules and shared PVC utilities. These responsibilities do not require a separate package, interface or naming convention for every operation.

- **Keep simple work local.** Extract fields, apply simple fallbacks, evaluate booleans, assign values and make direct calls where they are used. A continuous business decision may take a long branch. Avoid splitting it solely to meet a line count or complexity target.
- **Avoid new private controller functions by default.** Keep required framework callbacks. For any other extraction, identify the independent contract or real duplication and explain which effects remain visible at the call site. Put complex queries and rules with the module that owns the data. Moving a procedural chain to another package requires the same scrutiny.
- **Design types around consumers.** Prefer a local variable for a single use. Group fields when a real consumer, such as a Pod builder or shared scheduling planner, needs them together. Identify each field's producer, consumers and early exits before removing it from the old type.
- **Compute once per pass.** Reuse the configuration snapshot and derived values. Read again when an observation must be refreshed or a write requires concurrency protection. Explain the reason at that point.

### Examples

**Clone source.** Decide first whether a new clone is needed. Use the actual volume mode of an existing Home. For a new clone, query the source PVC belonging to the specified Workspace Environment. Preserve distinct outcomes for a missing reference, temporary absence, conflicting ownership, a lost claim and deletion in progress. Read the mode directly from the verified object and apply the shared default. Configuration or the storage model checks compatibility with an explicit mode. The reader can locate the query, the input field and the rejection decision separately.

**Home creation.** Look up Home by its recorded identity. Reuse it when present. If absent, distinguish first creation, a recoverable archive and a lost recorded volume. Show the order of Home creation, Environment revision recording, optional Environment volume creation and return. If recording fails, stop before creating volumes that depend on that record. A StorageClass using `WaitForFirstConsumer` must allow consumer creation to proceed.

**Dependencies and Pod construction.** Worktree, credential and service queries each return the values their consumers need. Assemble Pod inputs at the point of use. If suspension can tolerate a particular Worktree deletion refusal, state the exception and the data still needed in that branch. Callers must never have to guess which fields of a partially populated result are valid after failure.

### Required invariants

1. **Expose writes.** Queries cannot create, adopt, mutate or delete resources. Pure calculations cannot access the cluster. Publishing status cannot create business resources. Show each affected object, partial success and recovery at the caller.
2. **Keep progress local.** Never carry undeclared intermediate results through context, callbacks, mutable parameters or a collection of new structs. Never invoke another reconciliation recursively to make progress. Preserve the error, stop, next-pass and delayed requeue semantics of `reconcilex`.
3. **Preserve planning and cleanup order.** Missing dependencies must allow stale reservations to be released and terminal runtimes to recover. Complete capability, placement and resource checks before claiming a WarmPool Pod or creating Home. Rejection must prevent those new resources while allowing required cleanup of existing resources.
4. **Protect identity and concurrency.** A matching name alone cannot establish UID and ownership. Cached absence cannot satisfy a required live check. Keep deletion preconditions, conflict handling, access fences and claim recovery. Follow the [PVC identity](../../../adr/0005-isolate-persistent-volume-claim-identities.md) and [Worktree ownership](../../../adr/0006-workspace-worktree-ownership.md) decisions.
5. **Preserve durable checkpoints.** Pod adoption, PVC transfer and Workspace status publication can each succeed independently. Resume the same operation after an interruption. Follow the [image upgrade decision](../../../adr/0011-workspace-image-upgrades.md) and keep prerequisite writes before the operations they protect.
6. **Make status ownership explicit.** Apply only the changes owned by this pass to the latest object. Preserve optimistic locking, other writers' fields, condition transitions and the generation actually processed. Never overwrite the entire object from an old snapshot. Each early return must account for fields retained, updated or cleared.
7. **Verify structural and behavioral changes separately.** Keep CRDs, defaults, reasons, retry policy, watches, resource topology and lifecycle behavior stable during migration. For a discrepancy, confirm the contract separately, reproduce the failure in a regression test and then fix it.

### Status question at the time of the proposal

Keep previous values for fields that have not been observed. Update a field when a change is observed and clear it explicitly when withdrawal is required. A zero value alone cannot express withdrawal.

Consider a Workspace with DataPlane enabled that adds a reference to a missing ConfigMap. Dependency rejection can precede both DataPlane evaluation and the manager configuration comparison. Record the Secret reference and Outdated condition in two consecutive passes, before and after rejection. Decide separately which historical facts remain valid and which information must be withdrawn. Keep the structural refactor independent of these decisions and cover each decision with a regression test.

[ADR 0015](../../../adr/0015-controller-responsibilities.md#status-on-a-missing-configmap) subsequently resolved both questions.

## Testing decisions

### Test boundaries

Drive the existing Reconcile entry point with a request, fake client and static configuration. Observe persisted objects, UIDs, ownership, conditions, return values and requeues. Follow the existing WarmPool claim recovery, terminal recovery retry, observed generation and runtime lifecycle tests. Intercept Kubernetes requests only to verify write order or simulate failure. Avoid assertions on private call counts, temporary variables or internal type layouts.

Test pure configuration, derived values and scheduling through the owning module's public behavior. Use envtest for real subresource writes, resource version conflicts, admission and watches. Use isolated Kind for actual Pods, mounted volumes and recovery.

### Minimum acceptance scenarios

| Scenario | Observable pass criteria |
| --- | --- |
| Incompatible capabilities with an available WarmPool candidate | Report the existing rejection reason, leave candidate ownership unchanged and create no Home. |
| Existing Home differs from new defaults | Reuse the same PVC and its actual mode without rereading a vanished clone source. |
| New clone source temporarily missing, owned by another object or lost | Preserve the respective wait, rejection and error classifications. Never create an incorrect clone. |
| Recorded Home missing | Recover from a usable archive. Otherwise leave the lost volume visible without creating an empty replacement. |
| Retry after failing to record an Environment revision | Stop at the failed checkpoint. Reuse existing objects on retry without duplicate volumes. |
| Status write fails after WarmPool adoption | Complete the claim on the same Pod and PVC on retry without starting a second runtime. |
| Terminal Pod, unfinished mount cleanup and missing dependency | Continue cleanup and retain writer protection until the old consumers are confirmed gone. |
| Suspension during Worktree deletion | Allow existing consumers to stop and preserve all other refusal semantics. |
| Early publication after a missing ConfigMap | Compare Ready, DataPlane, Outdated and generations across both passes against the agreed baseline. |
| Concurrent updates and repeated reconciliation | Preserve other writers' changes, never label old results with a new generation, and avoid duplicate creation or deletion of replacement objects. |

### Test organization

Group positive and negative cases by the decision they assert. Name each variation with `t.Run` or a table entry. Put scheduling, resource, service and mount cases that assert topology hash changes together. Keep resize tests that only use a hash to construct a Pod annotation with the resize tests. Preserve regression root causes when moving cases. Pure calculations, fake client tests, envtest and end-to-end tests may live separately.

### Required end-to-end acceptance on isolated Kind

1. Create a dedicated Kind cluster with a separate kubeconfig and the repository's CSI and end-to-end workflow. Verify the target before running anything. Never use a shared development or production cluster.
2. Start a Workspace with persistent Home. Wait for Ready at the current generation. Record the runtime Pod and Home PVC UIDs, then use Workspace Exec to write a recognizable marker into Home.
3. Request ordinary suspension and wait for confirmation. Verify that the old runtime exits and the Home PVC remains. Resume and wait for a new Ready runtime. Check the PVC UID and marker contents, and ensure that two runtimes never compete for that Home.
4. Trigger reconciliation again. Verify that the stable state creates no additional Pod or Home. Let real watches drive changes throughout the test. Direct controller calls cannot satisfy this requirement.
5. Report the test entry point, assertions and coverage gaps in the change description. Delete the dedicated cluster afterward. Mark this check incomplete if the environment is unavailable or the test is skipped. Fake clients and envtest cannot substitute for this check.

### Review checklist

- [ ] The branch and interfaces reveal input sources, conditions, external reads and writes, exits and next triggers.
- [ ] Each retained private controller abstraction has an independent contract or concrete reuse. No wrapper exists solely to shorten a function.
- [ ] Each value passed between steps has an identifiable producer and consumer. Every early return accounts for committed state and pending work.
- [ ] Compare observable behavior before and after the refactor for normal operation, rejection, interrupted recovery and repeated execution. Review behavior changes separately.
- [ ] Complete the relevant model tests, Reconcile tests, required envtest cases and isolated Kind acceptance.

## Out of scope

This proposal introduces no new reconciliation framework, reactive library, generic CRUD layer, common action enum, automated refactoring tool or lint gate. Function length, file count and private function count are not acceptance criteria. Rewriting other controllers, expanding platform capabilities and changing unconfirmed status behavior are outside this proposal.

## Suggested migration

Start with clone source and Home lookups. Capture existing behavior, move queries and calculations to the modules that own the data, then inline pure forwarding steps. Migrate mounts, credentials and services by consumer, shrinking `ResolvedWorkspace` field by field. Commit and verify each slice independently. Test grouping can land separately. Review the first slice as soon as it is ready.
