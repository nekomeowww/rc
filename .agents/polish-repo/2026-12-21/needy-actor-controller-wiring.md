# Needy ActorReconciler Post-Init APIReader Mutation & Coarse Workspace Watch

- **Date:** 2026-12-21
- **Commit / Permalink:** `58fe5ba6`
- **Files / Lines:** `internal/controllers/needy/actor_controller.go#L135-L185`, `internal/controllers/needy/actor_controller.go#L246-L354`
- **Friction Type:** `api-smell`

## Observation
`NewActorReconciler` constructs `r.kube` and `r.runner` before `SetupWithManager` assigns `r.apiReader = mgr.GetAPIReader()`, forcing `acquireExecutorLeases` and `releaseExecutorLeases` to construct throwaway `reconcilex.NewKube(...)` instances on every call. `waitingActors` watches every `Workspace` event with no predicate and enqueues all non-terminal Actors in the namespace, and `acquireExecutorLeases` returns unnamed `(reason, message, err)` tuples instead of `reconcilex.RetryableRejection`.

## Trigger Condition
Next `polish-repo` pass on `internal/controllers/needy` or when adding new Actor executor types.

## Candidate `alint` Rule / Refactor
Initialize `kube` with `WithLiveReader` consistently, pass a shared session into executor-lease helpers returning `reconcilex` rejections, and filter Workspace watch events with a predicate + executor index.
