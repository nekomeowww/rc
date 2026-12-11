# Changelog

## [0.40.0](https://github.com/nekomeowww/rc/compare/v0.39.0...v0.40.0) (2026-12-11)


### Features

* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))

## [0.39.0](https://github.com/nekomeowww/rc/compare/v0.38.1...v0.39.0) (2026-12-10)


### Features

* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))

## [0.38.1](https://github.com/nekomeowww/rc/compare/v0.38.0...v0.38.1) (2026-12-10)


### Bug Fixes

* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))

## [0.38.0](https://github.com/nekomeowww/rc/compare/v0.37.0...v0.38.0) (2026-12-10)


### Features

* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))

## [0.37.0](https://github.com/nekomeowww/rc/compare/v0.36.1...v0.37.0) (2026-12-10)


### Features

* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))

## [0.36.1](https://github.com/nekomeowww/rc/compare/v0.36.0...v0.36.1) (2026-12-10)


### Bug Fixes

* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))

## [0.36.0](https://github.com/nekomeowww/rc/compare/v0.35.1...v0.36.0) (2026-12-10)


### Features

* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))


### Bug Fixes

* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))

## [0.35.1](https://github.com/nekomeowww/rc/compare/v0.35.0...v0.35.1) (2026-12-09)


### Bug Fixes

* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))

## [0.35.0](https://github.com/nekomeowww/rc/compare/v0.34.2...v0.35.0) (2026-12-09)


### Features

* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))


### Bug Fixes

* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
