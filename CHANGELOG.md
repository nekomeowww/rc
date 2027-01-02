# Changelog

## [0.68.0](https://github.com/nekomeowww/rc/compare/v0.67.1...v0.68.0) (2027-01-01)


### Features

* **managerconfig:** select Workspace storage and tolerations by OS ([#767](https://github.com/nekomeowww/rc/issues/767)) ([fa5ccda](https://github.com/nekomeowww/rc/commit/fa5ccda138d9b348fe9b7f96d12f69d53d730d91))

## [0.67.1](https://github.com/nekomeowww/rc/compare/v0.67.0...v0.67.1) (2026-12-31)


### Bug Fixes

* **deps:** update module github.com/onsi/ginkgo/v2 to v2.41.0 ([#757](https://github.com/nekomeowww/rc/issues/757)) ([0d57bde](https://github.com/nekomeowww/rc/commit/0d57bdee3effab50deeba06a1da90984beadb58d))
* **rc-node:** restore missing Worktree hot mounts after a node reboot ([#756](https://github.com/nekomeowww/rc/issues/756)) ([fdcc385](https://github.com/nekomeowww/rc/commit/fdcc385204647731fb2ec248c544de2b3ce4b3f0))


### Performance Improvements

* **sshserver:** enable packet allocator for SFTP server ([#760](https://github.com/nekomeowww/rc/issues/760)) ([8bb278c](https://github.com/nekomeowww/rc/commit/8bb278c8ca875e4b3414483405d0d2bfa98dfd34))

## [0.67.0](https://github.com/nekomeowww/rc/compare/v0.66.3...v0.67.0) (2026-12-30)


### Features

* **chart:** deploy rc-node from the Helm chart and document hot mounts ([#752](https://github.com/nekomeowww/rc/issues/752)) ([32bfeda](https://github.com/nekomeowww/rc/commit/32bfedad98b00d7b58de9584df42f61b880c8327))
* **rcnode:** add the rc-node hot-mount node plugin ([#750](https://github.com/nekomeowww/rc/issues/750)) ([a3e578b](https://github.com/nekomeowww/rc/commit/a3e578be4234d839bf0b65429954e302e0e5f10c))
* **safemount:** add fd-based mount primitives for tenant-writable paths ([#749](https://github.com/nekomeowww/rc/issues/749)) ([50ac5d8](https://github.com/nekomeowww/rc/commit/50ac5d8e7bd38e375f5bf415dd35de2ed656b971))
* **workspaces:** hot-mount Worktrees through carrier Pods and rc-node ([#751](https://github.com/nekomeowww/rc/issues/751)) ([4c2d2e9](https://github.com/nekomeowww/rc/commit/4c2d2e92f3695aac54373478f1730951b88e4779))


### Bug Fixes

* **docs:** point home footer guide link to get-started ([#739](https://github.com/nekomeowww/rc/issues/739)) ([4a35e07](https://github.com/nekomeowww/rc/commit/4a35e07b37ac9033f9dd61a18ed247db6c7de0a8))
* **rckube:** stop the user namespace probe child right after it starts ([#748](https://github.com/nekomeowww/rc/issues/748)) ([a99aefe](https://github.com/nekomeowww/rc/commit/a99aefe0925b889e4b0cd9988a0d265007760066))

## [0.66.3](https://github.com/nekomeowww/rc/compare/v0.66.2...v0.66.3) (2026-12-30)


### Bug Fixes

* **repositories,rcctl:** add worktree bootstrap retries, suspended unmount wait, and exec flag ordering ([#737](https://github.com/nekomeowww/rc/issues/737)) ([f70dc11](https://github.com/nekomeowww/rc/commit/f70dc114e9413324f1acdd816a3a970faf020ab8))
* **workspaces:** canonicalize Linux credential mount paths and detect SSH config conflicts ([#736](https://github.com/nekomeowww/rc/issues/736)) ([42b0547](https://github.com/nekomeowww/rc/commit/42b0547c0b111fd091adf505848a639f91c84680))

## [0.66.2](https://github.com/nekomeowww/rc/compare/v0.66.1...v0.66.2) (2026-12-29)


### Bug Fixes

* **repositories:** gate volume handoff on VolumeAttachment detach and add storage metrics ([#726](https://github.com/nekomeowww/rc/issues/726)) ([a77ead3](https://github.com/nekomeowww/rc/commit/a77ead3a90a17560a8664786db6d56b14584ffa1))
* **workspaces:** stage credentials as 0600 tmpfs with SSH config and harden Pod permissions ([#727](https://github.com/nekomeowww/rc/issues/727)) ([0b58ebd](https://github.com/nekomeowww/rc/commit/0b58ebd61c34af0a648ec469284408e713ba853a))

## [0.66.1](https://github.com/nekomeowww/rc/compare/v0.66.0...v0.66.1) (2026-12-29)


### Bug Fixes

* **home:** fit the landing story on small phones ([#717](https://github.com/nekomeowww/rc/issues/717)) ([abf2205](https://github.com/nekomeowww/rc/commit/abf220516ba097180b0967132ab0ce02b8cb1e06))
* **og:** skip Vue blocks when describing a page ([#720](https://github.com/nekomeowww/rc/issues/720)) ([2621051](https://github.com/nekomeowww/rc/commit/262105194cb35203e43f6a3cd42dadd15136165c))
* **workspaces:** support Block persistent Docker PVCs and per-Workspace tmpfs storage ([#712](https://github.com/nekomeowww/rc/issues/712)) ([ce8e520](https://github.com/nekomeowww/rc/commit/ce8e520723ecd255c16ebeaf9699c16bcee75298))

## [0.66.0](https://github.com/nekomeowww/rc/compare/v0.65.3...v0.66.0) (2026-12-29)


### Features

* **docs:** add the VitePress docs and landing site ([#701](https://github.com/nekomeowww/rc/issues/701)) ([643458c](https://github.com/nekomeowww/rc/commit/643458ca4f3407456363f4554cef3e24f74aaf81))
* **refdoc:** generate the CRD, CLI, Helm values, and metadata reference pages ([#699](https://github.com/nekomeowww/rc/issues/699)) ([c299b3a](https://github.com/nekomeowww/rc/commit/c299b3a04facaa5e779d3e53565a250c26fbcbdb))


### Bug Fixes

* **crddoc:** include array item constraints in CRD reference tables ([#704](https://github.com/nekomeowww/rc/issues/704)) ([114fa34](https://github.com/nekomeowww/rc/commit/114fa3495ebf8a5f61ee676a22ff4540a0bf05b1))
* **gateway:** enforce SPIFFE TLS handshake timeout ([#692](https://github.com/nekomeowww/rc/issues/692)) ([c38399c](https://github.com/nekomeowww/rc/commit/c38399ca8543d663197ccd2bd92206ca3a9e866c))
* **gateway:** key gRPC auth cache by full protobuf request ([#691](https://github.com/nekomeowww/rc/issues/691)) ([6493cbc](https://github.com/nekomeowww/rc/commit/6493cbcca29f1d8d94ea701cf031822b251cb7f3))
* **gateway:** use HTTP/1.1 ALPN for mTLS upgrade requests ([#690](https://github.com/nekomeowww/rc/issues/690)) ([8986213](https://github.com/nekomeowww/rc/commit/8986213888e9fa46d8514bba6ae7f20a066b8957))

## [0.65.3](https://github.com/nekomeowww/rc/compare/v0.65.2...v0.65.3) (2026-12-28)


### Bug Fixes

* **chart:** raise kata-clh-runtime-rs podFixed memory overhead to 1536Mi ([#687](https://github.com/nekomeowww/rc/issues/687)) ([2df1053](https://github.com/nekomeowww/rc/commit/2df1053608b5c1ca659ed52c435ca1f58bd266e5))
* **supervisor:** rebuild truncated bbolt history databases before writable open ([#686](https://github.com/nekomeowww/rc/issues/686)) ([6555f99](https://github.com/nekomeowww/rc/commit/6555f99717dc81e99075222fcc3b618b178d3671))

## [0.65.2](https://github.com/nekomeowww/rc/compare/v0.65.1...v0.65.2) (2026-12-27)


### Bug Fixes

* **ci:** use base benchmark tools for PRs that predate the suite ([#682](https://github.com/nekomeowww/rc/issues/682)) ([41eaeaa](https://github.com/nekomeowww/rc/commit/41eaeaa110a2c299f1f133d933f246fad829d6dd))
* **deps:** update module gonum.org/v1/gonum to v0.18.0 ([#681](https://github.com/nekomeowww/rc/issues/681)) ([a078187](https://github.com/nekomeowww/rc/commit/a078187eca2be6945dfb715fae1f93878dc3d316))
* **supervisor:** store process history in bbolt with fail-open recovery ([#674](https://github.com/nekomeowww/rc/issues/674)) ([2c0c133](https://github.com/nekomeowww/rc/commit/2c0c1333ddcfb47dac15cceba2a5f2711e26f8d4))

## [0.65.1](https://github.com/nekomeowww/rc/compare/v0.65.0...v0.65.1) (2026-12-27)


### Bug Fixes

* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.10.0 ([#679](https://github.com/nekomeowww/rc/issues/679)) ([23aedfa](https://github.com/nekomeowww/rc/commit/23aedfaa253771684e8af2b4aa2ba7bedc03b149))
* **deps:** update module github.com/prometheus/common to v0.75.0 ([#673](https://github.com/nekomeowww/rc/issues/673)) ([c0ca46f](https://github.com/nekomeowww/rc/commit/c0ca46f90ef1419eba6dafc9f29310b91ba6d5c5))
* **environments:** keep builds pending during automatic retry backoff ([#677](https://github.com/nekomeowww/rc/issues/677)) ([2405091](https://github.com/nekomeowww/rc/commit/2405091e73e182a4dc63f165d39ccf63e00679a3))

## [0.65.0](https://github.com/nekomeowww/rc/compare/v0.64.1...v0.65.0) (2026-12-26)


### Features

* **environments:** surface build Pod waiting reasons and live wait updates ([#667](https://github.com/nekomeowww/rc/issues/667)) ([921227c](https://github.com/nekomeowww/rc/commit/921227c18efae98fd2b3074b03149e0ff3f9cad6))
* **manager:** add configurable controller max-concurrent-reconciles and serialize kwok scale spec ([#669](https://github.com/nekomeowww/rc/issues/669)) ([cf5b9cf](https://github.com/nekomeowww/rc/commit/cf5b9cf84684ccbfdb353126bb3f2fc1a5abb67d))
* **managerconfig:** support defaults.workspace.automountServiceAccountToken ([#670](https://github.com/nekomeowww/rc/issues/670)) ([7670b99](https://github.com/nekomeowww/rc/commit/7670b99468c695ebc93eb0bc6e9467ff9efd978d))
* **metrics:** add workspace reason/archive telemetry and gateway error breakdown with trace/log attribution ([#664](https://github.com/nekomeowww/rc/issues/664)) ([2670e64](https://github.com/nekomeowww/rc/commit/2670e642c81b027051db62855338b10ad0bfaabc))
* **rckube:** prepare /dev/kmsg in privileged dockerd sidecars ([#666](https://github.com/nekomeowww/rc/issues/666)) ([078725a](https://github.com/nekomeowww/rc/commit/078725a77f09f2c640ae190b99241f05ca3d323b))


### Bug Fixes

* **workspaces:** distinguish native sidecars from one-shot initializers ([#668](https://github.com/nekomeowww/rc/issues/668)) ([683be53](https://github.com/nekomeowww/rc/commit/683be53660a6eda05c355f15d1a178c9be98a958))


### Performance Improvements

* **metrics:** bound OTel HTTP/RPC series cardinality and separate gateway scan/SSH-reject statuses ([#663](https://github.com/nekomeowww/rc/issues/663)) ([b19670e](https://github.com/nekomeowww/rc/commit/b19670e6347550720c63de2152e4d52eb3dbcf09))

## [0.64.1](https://github.com/nekomeowww/rc/compare/v0.64.0...v0.64.1) (2026-12-26)


### Bug Fixes

* bound rc-kube stop shares and guard archive and finalizer deletes ([#644](https://github.com/nekomeowww/rc/issues/644)) ([ecdbedd](https://github.com/nekomeowww/rc/commit/ecdbedd7a2a37dbb09177233de52ef4653c5291c))
* **controllers:** guard Docker PVC deletes, report unlabelable Secrets, use VolumeClaimLost ([#660](https://github.com/nekomeowww/rc/issues/660)) ([21c5056](https://github.com/nekomeowww/rc/commit/21c50566d41834eb1056e2409c1cb26e69f725a3))
* **gateway:** back off failing Accept loops and keep auth plugin errors ([#645](https://github.com/nekomeowww/rc/issues/645)) ([d0cd5de](https://github.com/nekomeowww/rc/commit/d0cd5de807d660095ae7b113aa232c081c13c804))
* **sshserver:** run remote commands with the login shell ([#657](https://github.com/nekomeowww/rc/issues/657)) ([c12096e](https://github.com/nekomeowww/rc/commit/c12096efcda0af9c656583ac472ef812a6bdc600))

## [0.64.0](https://github.com/nekomeowww/rc/compare/v0.63.2...v0.64.0) (2026-12-25)


### ⚠ BREAKING CHANGES

* reconcile with phase tables, resolve one RuntimeDefinition per workload, and run Pod Modules ([#636](https://github.com/nekomeowww/rc/issues/636))

### Bug Fixes

* **deps:** update module github.com/go-openapi/testify/v2 to v2.9.1 ([#642](https://github.com/nekomeowww/rc/issues/642)) ([405d792](https://github.com/nekomeowww/rc/commit/405d792066406e35bd4bb2b8f8c08a40ff8d925e))


### Code Refactoring

* reconcile with phase tables, resolve one RuntimeDefinition per workload, and run Pod Modules ([#636](https://github.com/nekomeowww/rc/issues/636)) ([405b1db](https://github.com/nekomeowww/rc/commit/405b1dbf204ea5e6e719486b75458cfaad322492))

## [0.63.2](https://github.com/nekomeowww/rc/compare/v0.63.1...v0.63.2) (2026-12-25)


### Bug Fixes

* **deps:** update module github.com/onsi/ginkgo/v2 to v2.40.0 ([#632](https://github.com/nekomeowww/rc/issues/632)) ([d00850c](https://github.com/nekomeowww/rc/commit/d00850c5ec186df32f332a0f2549bbd0d643f9e5))

## [0.63.1](https://github.com/nekomeowww/rc/compare/v0.63.0...v0.63.1) (2026-12-23)


### Bug Fixes

* **controller:** retain Worktree bootstrap Jobs until status is recorded ([#624](https://github.com/nekomeowww/rc/issues/624)) ([642f8b8](https://github.com/nekomeowww/rc/commit/642f8b8a81d2766e75f979cb62773fb64a7cf914))
* **reconcilex:** requeue optimistic status conflicts without replaying stale patches ([#626](https://github.com/nekomeowww/rc/issues/626)) ([d4a5670](https://github.com/nekomeowww/rc/commit/d4a5670e019b6e4a7f49407ed0a9a05a4f7194eb))
* **workspaces:** read the current Workspace before reconciling Pod events ([#625](https://github.com/nekomeowww/rc/issues/625)) ([788b3a7](https://github.com/nekomeowww/rc/commit/788b3a73ac7308cc35a4a0e8fbcc7699af1fc035))

## [0.63.0](https://github.com/nekomeowww/rc/compare/v0.62.1...v0.63.0) (2026-12-23)


### Features

* **workspaces:** support Windows Hyper-V Virtual Kubelet Workspaces without Home PVC ([#610](https://github.com/nekomeowww/rc/issues/610)) ([752859b](https://github.com/nekomeowww/rc/commit/752859b92ca80754034c604542498881ce99814d))


### Bug Fixes

* **workspaces:** skip device Secret mounts on Hyper-V VMs ([#623](https://github.com/nekomeowww/rc/issues/623)) ([4eedac7](https://github.com/nekomeowww/rc/commit/4eedac7da02479de61cbfd7429c0e9b14723226d))

## [0.62.1](https://github.com/nekomeowww/rc/compare/v0.62.0...v0.62.1) (2026-12-23)


### Bug Fixes

* **runtimedef:** restrict gVisor and runsc home volumes to Filesystem ([#617](https://github.com/nekomeowww/rc/issues/617)) ([786e1a6](https://github.com/nekomeowww/rc/commit/786e1a671f9bbdb2090486b71e5c778f44ee9fb0))
* **workspace:** cancel failed snapshot restores on suspend ([#618](https://github.com/nekomeowww/rc/issues/618)) ([666c7f6](https://github.com/nekomeowww/rc/commit/666c7f644efb1686fd405976e4834ddb2bf5ea75))
* **workspace:** preserve CSI snapshot volume mode during restore planning ([#619](https://github.com/nekomeowww/rc/issues/619)) ([f0c012b](https://github.com/nekomeowww/rc/commit/f0c012b285007bc4bba0b8f4eb9b9cc716463d8f))

## [0.62.0](https://github.com/nekomeowww/rc/compare/v0.61.3...v0.62.0) (2026-12-22)


### Features

* **rcctl:** add devices install with AppleDouble filtering and assisted signing ([#609](https://github.com/nekomeowww/rc/issues/609)) ([fa02497](https://github.com/nekomeowww/rc/commit/fa024977079021d6944cd02840872a28f4cb46d4))
* **workspaces,rcctl:** mount /run/rc/devices and add hardware-info ([#593](https://github.com/nekomeowww/rc/issues/593)) ([2c27ca5](https://github.com/nekomeowww/rc/commit/2c27ca5a8272ce0e3cf1c9309610ed19fed92d72))


### Bug Fixes

* **devices:** bootstrap com.apple.swcd on x86sim boot for Associated Domains ([#607](https://github.com/nekomeowww/rc/issues/607)) ([aa39d18](https://github.com/nekomeowww/rc/commit/aa39d187f713cb809ba5244b820a7eef4c73a40e))
* **device:** track active display stream connections in ActivityTracker ([#608](https://github.com/nekomeowww/rc/issues/608)) ([b9ca32f](https://github.com/nekomeowww/rc/commit/b9ca32f83203e96d8fcd63c9d2191945eeef2d2d))
* **enva:** write the fake builder tools once so a parallel test cannot exec one while it is open ([#611](https://github.com/nekomeowww/rc/issues/611)) ([4eea8f5](https://github.com/nekomeowww/rc/commit/4eea8f5f88278d052edcf341b83cc27994e1b50f))

## [0.61.3](https://github.com/nekomeowww/rc/compare/v0.61.2...v0.61.3) (2026-12-22)


### Bug Fixes

* **storagearchive:** make kopia restore resumable across read-only retry interruptions ([#604](https://github.com/nekomeowww/rc/issues/604)) ([7af8cdd](https://github.com/nekomeowww/rc/commit/7af8cdd2861d20d6190a1ebbc3aa20588e04847a))

## [0.61.2](https://github.com/nekomeowww/rc/compare/v0.61.1...v0.61.2) (2026-12-22)


### Bug Fixes

* **chart:** add VolumeSnapshot RBAC rule to Helm manager ClusterRole ([#601](https://github.com/nekomeowww/rc/issues/601)) ([196fe31](https://github.com/nekomeowww/rc/commit/196fe3105444802263005d8655205a9f61ab1696))
* **deps:** update module github.com/coder/websocket to v1.8.17 ([#538](https://github.com/nekomeowww/rc/issues/538)) ([9c097dc](https://github.com/nekomeowww/rc/commit/9c097dc35be3e82cbb095b68aefe94ce8528e904))
* **deps:** update onsi test dependencies ([#600](https://github.com/nekomeowww/rc/issues/600)) ([3db272c](https://github.com/nekomeowww/rc/commit/3db272cff65fb0aefeb5abe00a40ac2bd650f14c))
* **devices:** fix x86sim companion leak, transient start handling, symlink runtimes, and serve-device bind order ([#597](https://github.com/nekomeowww/rc/issues/597)) ([4d6c778](https://github.com/nekomeowww/rc/commit/4d6c77806a643059b5ed7444c80554e81073dcec))

## [0.61.1](https://github.com/nekomeowww/rc/compare/v0.61.0...v0.61.1) (2026-12-21)


### Bug Fixes

* **ci:** prevent digest artifact glob collision between runner and runner-wayland ([#594](https://github.com/nekomeowww/rc/issues/594)) ([33de2c5](https://github.com/nekomeowww/rc/commit/33de2c5c8c39b863f059afbbc89419bc1a278b42))

## [0.61.0](https://github.com/nekomeowww/rc/compare/v0.60.0...v0.61.0) (2026-12-21)


### Features

* **api:** add VolumeSnapshot archive fields to Workspace CRD ([#588](https://github.com/nekomeowww/rc/issues/588)) ([5459ed5](https://github.com/nekomeowww/rc/commit/5459ed5308237bbbb1ff33102f32343d2f505c17))
* **config,models:** add VolumeSnapshot managerconfig, codegen, and models ([#589](https://github.com/nekomeowww/rc/issues/589)) ([eef72b9](https://github.com/nekomeowww/rc/commit/eef72b9565122df4fb6a235634f2688def5a9d50))
* **devices,x86sim:** add pkg/x86sim CLI client, devicedef x86Sim model/runtimeBuild, and ios_x86sim driver ([#585](https://github.com/nekomeowww/rc/issues/585)) ([b2c3922](https://github.com/nekomeowww/rc/commit/b2c39221d22542dc4a3e4dba82a763dd2ef64c7b))
* **workspaces:** implement CSI VolumeSnapshot archive lifecycle in controller ([#590](https://github.com/nekomeowww/rc/issues/590)) ([b8bd962](https://github.com/nekomeowww/rc/commit/b8bd962124ecd56e1fe02c055a2d8f7af69e1ba1))

## [0.60.0](https://github.com/nekomeowww/rc/compare/v0.59.4...v0.60.0) (2026-12-21)


### Features

* **apis,metadata:** add Istio-style YAML Kubernetes label/annotation registry and Go/docs codegen ([#579](https://github.com/nekomeowww/rc/issues/579)) ([5b228b8](https://github.com/nekomeowww/rc/commit/5b228b8d1715d792bd41eeb19d18c6ba7ec55eb2))

## [0.59.4](https://github.com/nekomeowww/rc/compare/v0.59.3...v0.59.4) (2026-12-21)


### Bug Fixes

* **ci:** avoid unbound local variable in merge-manifest.sh EXIT trap ([#576](https://github.com/nekomeowww/rc/issues/576)) ([4e73b76](https://github.com/nekomeowww/rc/commit/4e73b768707c44cb58d0ad2cedeeb532bba1313f))

## [0.59.3](https://github.com/nekomeowww/rc/compare/v0.59.2...v0.59.3) (2026-12-21)


### Bug Fixes

* **workspaces,managerconfig:** lock adopted topology patch and add convergence/rollout TDD regression tests ([#573](https://github.com/nekomeowww/rc/issues/573)) ([a4a1abb](https://github.com/nekomeowww/rc/commit/a4a1abb45182404d3a232df920ea333d1d05261b))

## [0.59.2](https://github.com/nekomeowww/rc/compare/v0.59.1...v0.59.2) (2026-12-21)


### Bug Fixes

* **workspaces,repositories,rcctl:** fix Kata block mounts, Block environments, Exec GC, credential projection, and unmount waiter ([#566](https://github.com/nekomeowww/rc/issues/566)) ([10e4051](https://github.com/nekomeowww/rc/commit/10e40511dcd6145f79080ab869c2b6a1f28a81bc))
* **workspaces:** eliminate disruption windows and archive/terminating-PVC deadlocks ([#568](https://github.com/nekomeowww/rc/issues/568)) ([58fe5ba](https://github.com/nekomeowww/rc/commit/58fe5ba69b9bf099d8c6c66d615a6216cf5ebc9e))

## [0.59.1](https://github.com/nekomeowww/rc/compare/v0.59.0...v0.59.1) (2026-12-20)


### Bug Fixes

* **workspaces,reconcilex:** fix runtime replacement, finalizer cleanup, APIReader, captured image, and fact events ([#548](https://github.com/nekomeowww/rc/issues/548)) ([0fba880](https://github.com/nekomeowww/rc/commit/0fba880b0534fe63eb44ac6f940a9002c160829b))

## [0.59.0](https://github.com/nekomeowww/rc/compare/v0.58.0...v0.59.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71))
* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34))

### Features

* add doctor and safe prune commands ([#55](https://github.com/nekomeowww/rc/issues/55)) ([7444575](https://github.com/nekomeowww/rc/commit/74445755434df4406a9d76a0e890f03199cfdfd5))
* add JavaScript tooling to Codex image ([#11](https://github.com/nekomeowww/rc/issues/11)) ([dabce92](https://github.com/nekomeowww/rc/commit/dabce925e2da4fffd5ed46b0150d13cd82844e1f))
* add workspace execution retention and transcript cleanup ([#54](https://github.com/nekomeowww/rc/issues/54)) ([12b11f2](https://github.com/nekomeowww/rc/commit/12b11f2995765f12aaebd079737aaa937c34e62e))
* add workspace lifecycle retention ([#53](https://github.com/nekomeowww/rc/issues/53)) ([bcc37b3](https://github.com/nekomeowww/rc/commit/bcc37b356757d56509f4cf324ae1faa6f4ce8233))
* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **api:** add RuntimeDefinition CRD, Workspace DRA GPU fields, and RBAC ([#494](https://github.com/nekomeowww/rc/issues/494)) ([465acf8](https://github.com/nekomeowww/rc/commit/465acf8636cb9b86dbb7f882e21df542cb9e836a))
* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **apis,devicedef:** add pkg/k8s/devicedef and DeviceDefinition, Device, DeviceWarmPool CRDs ([#490](https://github.com/nekomeowww/rc/issues/490)) ([ed54723](https://github.com/nekomeowww/rc/commit/ed547234994affda28ecb33bb48d3126e0507c4b))
* **apis:** add datad device v1alpha1 lifecycle and hardware protobufs and Go SDK ([#496](https://github.com/nekomeowww/rc/issues/496)) ([989e953](https://github.com/nekomeowww/rc/commit/989e953aa9749e7c8f45207e23a6d84058f17226))
* **config:** resolve Workspace and Environment settings once per reconcile ([#527](https://github.com/nekomeowww/rc/issues/527)) ([a0023ce](https://github.com/nekomeowww/rc/commit/a0023ce53d23c6267f59af4ba9d30add4e26f2bd))
* **controllers:** add DeviceDefinition, Device, and DeviceWarmPool controllers and RBAC ([#498](https://github.com/nekomeowww/rc/issues/498)) ([834053f](https://github.com/nekomeowww/rc/commit/834053ffcc75b0e3c23cd57cbe4eb8d508a9b709))
* **credentials:** project native SSH config ([#3](https://github.com/nekomeowww/rc/issues/3)) ([404645a](https://github.com/nekomeowww/rc/commit/404645accd6f019374e01290378329dd008685b6))
* **datad:** add configurable CORS support to HTTP Data Plane Gateway ([#138](https://github.com/nekomeowww/rc/issues/138)) ([83916e0](https://github.com/nekomeowww/rc/commit/83916e020f868b9b26480dd4e67a64a7a1437ea3))
* **datad:** add mTLS SSH data plane, TLS SNI listener, and gRPC auth plugin ([#123](https://github.com/nekomeowww/rc/issues/123)) ([86f42d0](https://github.com/nekomeowww/rc/commit/86f42d0f5dab0d35a93ca6563566e73d69eae748))
* **datad:** add per-IP rate limiting and smooth bandwidth shaping to gateway ([#140](https://github.com/nekomeowww/rc/issues/140)) ([add04e0](https://github.com/nekomeowww/rc/commit/add04e0faf79af7fd229991c41355a2e90fa11d1))
* **datad:** unify external gRPC auth for SSH, execd, and E2B ([#137](https://github.com/nekomeowww/rc/issues/137)) ([80382f1](https://github.com/nekomeowww/rc/commit/80382f1fd8cf743fd8abf4f04ceb9de7dba45cca))
* **dataplane:** add execd & envd Workspace Data Plane, mTLS gateway, and SDK conformance E2E ([#100](https://github.com/nekomeowww/rc/issues/100)) ([835c20c](https://github.com/nekomeowww/rc/commit/835c20c6d9b7f270fb10f0d14e18f51f9986fefe))
* **dataplane:** replace self-managed CA with SPIFFE/SPIRE mTLS ([#284](https://github.com/nekomeowww/rc/issues/284)) ([a479116](https://github.com/nekomeowww/rc/commit/a47911649d85fab418393d1d5f080614c13eb0fe))
* **dataplane:** support SPIFFE Filesystem Delivery and PodCertificate projected volumes ([#349](https://github.com/nekomeowww/rc/issues/349)) ([0732265](https://github.com/nekomeowww/rc/commit/0732265a8872a6973b1ab499df475bc9cd922f8a))
* **detect:** add toolchain detection, shared formats, and tool managers ([#195](https://github.com/nekomeowww/rc/issues/195)) ([3fde345](https://github.com/nekomeowww/rc/commit/3fde34557b748ab2513581ad4a0ca382528d510e))
* **devcontainer:** model devcontainer.json and Dev Container Features ([#201](https://github.com/nekomeowww/rc/issues/201)) ([84aa347](https://github.com/nekomeowww/rc/commit/84aa34772f5d02e691d6394a907b462ee651f5f2))
* **devices:** add rc-kube lifecycle/hardware gRPC server and rcctl devices CLI ([#499](https://github.com/nekomeowww/rc/issues/499)) ([49e6d2b](https://github.com/nekomeowww/rc/commit/49e6d2b1938c759121013983fdada4bf46b9405d))
* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))
* **docker:** bump bundled @openai/codex to 0.177.3 ([#366](https://github.com/nekomeowww/rc/issues/366)) ([abe7273](https://github.com/nekomeowww/rc/commit/abe7273eb52143bbb6700ee4d2d1e436e67b7276))
* **enva:** add a tar package that extracts archives safely ([#215](https://github.com/nekomeowww/rc/issues/215)) ([618efb0](https://github.com/nekomeowww/rc/commit/618efb00f8c6d5b44523249a818fb6c6b19750fc))
* **enva:** add an OCI registry client ([#217](https://github.com/nekomeowww/rc/issues/217)) ([f7c1a43](https://github.com/nekomeowww/rc/commit/f7c1a433086c882f14d2bd2d123870d0695825d4))
* **enva:** add fspath, validated slash path values ([#254](https://github.com/nekomeowww/rc/issues/254)) ([2de9826](https://github.com/nekomeowww/rc/commit/2de9826414ea6f72dee5271e40b6bb66fa5830ed))
* **enva:** add helpers to redact secrets, copy files, and merge env ([#214](https://github.com/nekomeowww/rc/issues/214)) ([8a57347](https://github.com/nekomeowww/rc/commit/8a57347654be9560c3827186a9c895f84d1814db))
* **enva:** add the build report and progress events ([#216](https://github.com/nekomeowww/rc/issues/216)) ([e7404e8](https://github.com/nekomeowww/rc/commit/e7404e8782d177632ae02733d1f44cba497f3fd4))
* **enva:** add the steps, package installers, and overlay builders ([#219](https://github.com/nekomeowww/rc/issues/219)) ([c2cdc95](https://github.com/nekomeowww/rc/commit/c2cdc9525c67e72feee9b7d8e0756b80e845efb3))
* **enva:** build EnvSpecs in place in three stages ([#167](https://github.com/nekomeowww/rc/issues/167)) ([2b0ce12](https://github.com/nekomeowww/rc/commit/2b0ce120baf7d298efab33d8146603666cd60371))
* **enva:** fetch Dev Container Features from OCI registries ([#218](https://github.com/nekomeowww/rc/issues/218)) ([780eebc](https://github.com/nekomeowww/rc/commit/780eebc8e2e5bb26078b33c4ba1a8b9c0e4a7107))
* **enva:** install mise tools and mise overlays from their config files ([#233](https://github.com/nekomeowww/rc/issues/233)) ([9775085](https://github.com/nekomeowww/rc/commit/9775085291e3d28c0de13c3786a00083d3368973))
* **enva:** plan units with input digests and install them into given paths ([#240](https://github.com/nekomeowww/rc/issues/240)) ([283c536](https://github.com/nekomeowww/rc/commit/283c5363f79e0c30ea7da33165b4c1988cb43ef1))
* **enva:** propose an EnvSpec from the files an edit session changed ([#220](https://github.com/nekomeowww/rc/issues/220)) ([b9f5876](https://github.com/nekomeowww/rc/commit/b9f58763def116346294bf81d3190f9073255b15))
* **enva:** replay an EnvSpec on any host and describe runs with builder.Config ([#221](https://github.com/nekomeowww/rc/issues/221)) ([16ee8b0](https://github.com/nekomeowww/rc/commit/16ee8b0432ea2b40958c84e0614a8295f0284cdc))
* **envcache:** key environment cache units and lay out their artifacts ([#241](https://github.com/nekomeowww/rc/issues/241)) ([47cb973](https://github.com/nekomeowww/rc/commit/47cb97392506f25cc39ef01b35061483c1def4aa))
* **envd:** add E2B-compatible GET /metrics endpoint ([#381](https://github.com/nekomeowww/rc/issues/381)) ([979dc56](https://github.com/nekomeowww/rc/commit/979dc56cd676f3c5e72f5dea6b1da69f9ab0ffa3))
* **envspec:** add the EnvSpec v1 enums ([#196](https://github.com/nekomeowww/rc/issues/196)) ([628010e](https://github.com/nekomeowww/rc/commit/628010e21f945cd26aa91a406b7277ce796e9a07))
* **envspec:** add the EnvSpec v1 types and strict decoding ([#197](https://github.com/nekomeowww/rc/issues/197)) ([b6b30de](https://github.com/nekomeowww/rc/commit/b6b30deb839b210a2dd1b1016e79ab89aa20b7ee))
* **envspec:** build an EnvSpec from toolchain detection results ([#208](https://github.com/nekomeowww/rc/issues/208)) ([13b0085](https://github.com/nekomeowww/rc/commit/13b00854bcbb8b90bb5ac59d24bd07447749f632))
* **envspec:** compute EnvSpec build keys and content hashes ([#200](https://github.com/nekomeowww/rc/issues/200)) ([5ba148e](https://github.com/nekomeowww/rc/commit/5ba148e39af62295bdddae355a09b8193a644ee6))
* **envspec:** convert devcontainer.json into an EnvSpec ([#206](https://github.com/nekomeowww/rc/issues/206)) ([758622a](https://github.com/nekomeowww/rc/commit/758622a1d7429e1831f64f67af389ad9c3361531))
* **envspec:** export the EnvSpec v1 JSON Schema ([#198](https://github.com/nekomeowww/rc/issues/198)) ([1a40adb](https://github.com/nekomeowww/rc/commit/1a40adb4ed55873aa271eef35667fc5ff7ddcee6))
* **envspec:** validate EnvSpecs field by field ([#199](https://github.com/nekomeowww/rc/issues/199)) ([5a5c521](https://github.com/nekomeowww/rc/commit/5a5c5215b0fb281117eae9ba560d0eee5be71412))
* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71)) ([29d5fb7](https://github.com/nekomeowww/rc/commit/29d5fb7273ae62d7f6b744acf60c11c6578a3898))
* **fslayer:** capture root filesystem changes as an OCI layer ([#165](https://github.com/nekomeowww/rc/issues/165)) ([21f7460](https://github.com/nekomeowww/rc/commit/21f7460a6daa86e5bb4cda95c995ece31c7fbccb))
* **helm:** add official rc Helm chart (v0.52.2) ([#463](https://github.com/nekomeowww/rc/issues/463)) ([0285dfe](https://github.com/nekomeowww/rc/commit/0285dfe6b79154e2073c72c985eafbf16bf3fc30))
* **helm:** add optional community subcharts for NFD, Kata, SPIRE, and CSI ([#476](https://github.com/nekomeowww/rc/issues/476)) ([1b622e3](https://github.com/nekomeowww/rc/commit/1b622e31320452919acbefeee0ef9ccfc0a7d0d0))
* **images:** add Antigravity CLI (agy) runner image variant ([#155](https://github.com/nekomeowww/rc/issues/155)) ([8f544ad](https://github.com/nekomeowww/rc/commit/8f544ad5b3da643ed70422a1735c86bb49358fba))
* **images:** add block-archive image for ext4-block archive/restore ([#434](https://github.com/nekomeowww/rc/issues/434)) ([7d377e8](https://github.com/nekomeowww/rc/commit/7d377e8b70b10277b38a6a143c0131bab8e361b1))
* **images:** add Claude Code runner image variant ([#153](https://github.com/nekomeowww/rc/issues/153)) ([0cf507c](https://github.com/nekomeowww/rc/commit/0cf507c15726111cdd3fb5ca1161c951eaf719be))
* **images:** add native build toolchains ([#25](https://github.com/nekomeowww/rc/issues/25)) ([f052c91](https://github.com/nekomeowww/rc/commit/f052c916bfc9e982bf4eea007e8821c091a5ba17))
* **images:** add runner-agents image bundling Claude Code, Codex, and agy ([#190](https://github.com/nekomeowww/rc/issues/190)) ([508c38c](https://github.com/nekomeowww/rc/commit/508c38c9e28a589e96c6a40236645541229a521c))
* **images:** add tmux to the Linux runner images ([#89](https://github.com/nekomeowww/rc/issues/89)) ([d3bf630](https://github.com/nekomeowww/rc/commit/d3bf630c66a7f86a80a1a25b0513a6c6dbc32b33))
* **images:** add Wayland runner runtime ([#7](https://github.com/nekomeowww/rc/issues/7)) ([fa1651a](https://github.com/nekomeowww/rc/commit/fa1651a410d1b9fb7e1e08b87b1e83afdb48d70f))
* **images:** install agent-browser and Chromium in Linux workspace runners ([#389](https://github.com/nekomeowww/rc/issues/389)) ([56b5007](https://github.com/nekomeowww/rc/commit/56b50079a45f8a81edd066b6fd29700890fecade))
* **images:** install jq in the Linux workspace runners ([#382](https://github.com/nekomeowww/rc/issues/382)) ([c7b1fa4](https://github.com/nekomeowww/rc/commit/c7b1fa443768700c1e568143657dc89baa8cfb57))
* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))
* **images:** move Linux cache and pnpm store under /home/agent/.cache ([#375](https://github.com/nekomeowww/rc/issues/375)) ([cb791bd](https://github.com/nekomeowww/rc/commit/cb791bd396b168750eb1791a789fe2fe74d02ef3))
* isolate persistent volume claim identities ([#49](https://github.com/nekomeowww/rc/issues/49)) ([9d6872c](https://github.com/nekomeowww/rc/commit/9d6872cce809c6ac1396dda1eed4a60480d45e99))
* **jcs:** add RFC 8785 JSON canonicalization ([#194](https://github.com/nekomeowww/rc/issues/194)) ([f6f8c87](https://github.com/nekomeowww/rc/commit/f6f8c87c9555eff9e3aa68b294583340fd179f55))
* **k8s:** add runtimedef and resourceclaim packages and preserve podresize claims ([#483](https://github.com/nekomeowww/rc/issues/483)) ([297102c](https://github.com/nekomeowww/rc/commit/297102c90d81f5ddecf30a796a5c66c0a1f0ad65))
* make worktree clone storage recoverable ([#50](https://github.com/nekomeowww/rc/issues/50)) ([6bd3561](https://github.com/nekomeowww/rc/commit/6bd35613886037afa67c45b50616994dfd13ef8c))
* make Worktree lifecycle operations safe ([#14](https://github.com/nekomeowww/rc/issues/14)) ([b9649ae](https://github.com/nekomeowww/rc/commit/b9649ae01e2ba1417c23fd2321490837f9d6c9bf))
* manage generated worktree ownership ([#51](https://github.com/nekomeowww/rc/issues/51)) ([1d168a8](https://github.com/nekomeowww/rc/commit/1d168a8dba5bec69635b75b1796527bdee5c48bd))
* **manager:** add ConfigMap configuration with hot reload and Outdated propagation ([#395](https://github.com/nekomeowww/rc/issues/395)) ([d56268c](https://github.com/nekomeowww/rc/commit/d56268c41542477005335aee1a0cdcfbfa961ac2))
* **managerconfig,rcctl:** add resource-shaped defaults with when rules and rcctl flags ([#436](https://github.com/nekomeowww/rc/issues/436)) ([0f51dad](https://github.com/nekomeowww/rc/commit/0f51dad30bca547748ded2a00d406f94c9d5c472))
* **manager:** harden ConfigMap hot reload and add progressive rollouts ([#397](https://github.com/nekomeowww/rc/issues/397)) ([8c17514](https://github.com/nekomeowww/rc/commit/8c17514f1bb9aa3b0062f1eee53e6e037007c972))
* **manager:** support matchRuntimeClasses, rollouts.lxcfsDir, and CEL when rules ([#403](https://github.com/nekomeowww/rc/issues/403)) ([a7595c0](https://github.com/nekomeowww/rc/commit/a7595c0fc04275e93413f5e2be7ca7d882a5e06e))
* **metrics:** add OTel-compliant workspace and datad gateway metrics ([#263](https://github.com/nekomeowww/rc/issues/263)) ([616cdd0](https://github.com/nekomeowww/rc/commit/616cdd0936afa59e2ddd54c960a37fffaa7fad89))
* **needy:** add rc's needy helpers ([#92](https://github.com/nekomeowww/rc/issues/92)) ([8ce60c9](https://github.com/nekomeowww/rc/commit/8ce60c9a0076b3093769368eaa950c53189d70ee))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))
* **pkg:** add pkg/apierrors and execd/envd protocol error mappers ([#128](https://github.com/nekomeowww/rc/issues/128)) ([86706d8](https://github.com/nekomeowww/rc/commit/86706d8427dfb79d4eec912333f64b9afa1a3fb7))
* **pkg:** add pkg/echox generic Response wrapper and route Register ([#130](https://github.com/nekomeowww/rc/issues/130)) ([8e2e62d](https://github.com/nekomeowww/rc/commit/8e2e62d7ee30ec9fdad68b1d32edd15093ce1514))
* **pkg:** add pkg/syncx concurrency primitives (Semaphore, Queue, Poller) ([#129](https://github.com/nekomeowww/rc/issues/129)) ([438bed5](https://github.com/nekomeowww/rc/commit/438bed51df6749b427a9a84aa8e6c75f8d6c8a01))
* **rc-kube:** add cgroupfs OOM watcher and diagnostics CLI ([#380](https://github.com/nekomeowww/rc/issues/380)) ([3434b5a](https://github.com/nekomeowww/rc/commit/3434b5a872cf35fe08a56a6dd4b8bd0dd84a366b))
* **rc-kube:** apply and build environments, and snapshot edit sessions ([#225](https://github.com/nekomeowww/rc/issues/225)) ([c1b5361](https://github.com/nekomeowww/rc/commit/c1b536141252051b172cd0bb74d6cfc617681940))
* **rc-kube:** track managed service lifecycle and restart status ([#379](https://github.com/nekomeowww/rc/issues/379)) ([4d84d5b](https://github.com/nekomeowww/rc/commit/4d84d5b98677abc7788e1c16f70191c77a36c9d0))
* **rc-kube:** write activation scripts and rc-env for per-shell environment switching ([#224](https://github.com/nekomeowww/rc/issues/224)) ([2404777](https://github.com/nekomeowww/rc/commit/24047771b0cd725b703dd867a24f6b3f7d5ca665))
* **rcctl,workspaces:** add runtime class and resource claim flags and support zero DRA GPU cores ([#524](https://github.com/nekomeowww/rc/issues/524)) ([981242c](https://github.com/nekomeowww/rc/commit/981242ca26712254756f9cfe8277cae76ef4aefb))
* **rcctl:** add --label, Workspace CPU and memory flags, and multi-Worktree mounts ([#236](https://github.com/nekomeowww/rc/issues/236)) ([c76233e](https://github.com/nekomeowww/rc/commit/c76233ec43abf005c8d97694f636f5c486a68f20))
* **rcctl:** add cp for files and directories in a running Workspace ([#73](https://github.com/nekomeowww/rc/issues/73)) ([cd0bb27](https://github.com/nekomeowww/rc/commit/cd0bb27828345a4fa4baf04ee73c18de27253b45))
* **rcctl:** add npm registry shortcut ([#24](https://github.com/nekomeowww/rc/issues/24)) ([0b4db26](https://github.com/nekomeowww/rc/commit/0b4db26715ab91b3e7e1e1696f42f8f4aa32a561))
* **rcctl:** create mountless workspaces without selectors ([#1](https://github.com/nekomeowww/rc/issues/1)) ([2389c8c](https://github.com/nekomeowww/rc/commit/2389c8cefaf9c7e0e3be741006f996737619fb7d))
* **rcctl:** improve resource output ([#13](https://github.com/nekomeowww/rc/issues/13)) ([e5129f5](https://github.com/nekomeowww/rc/commit/e5129f5531d7122422a6aea68c9aab6563cb6a03))
* **rcctl:** list processes from each running supervisor ([#70](https://github.com/nekomeowww/rc/issues/70)) ([e9f415e](https://github.com/nekomeowww/rc/commit/e9f415e1fa5f264319cd78fee755d4d7442fe0c2))
* **rcctl:** list, get, and show WorkspaceEnvironments; default create's StorageClass ([#231](https://github.com/nekomeowww/rc/issues/231)) ([08b5a9f](https://github.com/nekomeowww/rc/commit/08b5a9f5d3b68ea4aeb034c95b7ef048ef825ee9))
* **rcctl:** review and commit the files of edit sessions, build Environments from EnvSpecs, and create multi-environment Workspaces ([#227](https://github.com/nekomeowww/rc/issues/227)) ([9a6f60f](https://github.com/nekomeowww/rc/commit/9a6f60f10f7e98406f77818267861beebe277f51))
* **rcctl:** support GPU resource flags ([#2](https://github.com/nekomeowww/rc/issues/2)) ([8077fd4](https://github.com/nekomeowww/rc/commit/8077fd478d1cf8ed980a97a28b5eb945ac186d7b))
* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **rckube:** add enva stacking, env export, JSON output, and error hints ([#281](https://github.com/nekomeowww/rc/issues/281)) ([0fffa91](https://github.com/nekomeowww/rc/commit/0fffa91aa87c4f3813372adb030fcaf02566813c))
* **rckube:** record process history in the supervisor ([#69](https://github.com/nekomeowww/rc/issues/69)) ([57d7440](https://github.com/nekomeowww/rc/commit/57d7440717fb37afab66ca1cc328a2fecd933c20))
* **rckube:** replace rc-env shell function with enva CLI ([#279](https://github.com/nekomeowww/rc/issues/279)) ([f2ced7b](https://github.com/nekomeowww/rc/commit/f2ced7b7d178431148cf810425fdb8e46123b2ba))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34)) ([40475e3](https://github.com/nekomeowww/rc/commit/40475e36a883cf033e7a67f7ce27f756580d2b50))
* **repositories:** add explicit Repository sync ([#44](https://github.com/nekomeowww/rc/issues/44)) ([50f37df](https://github.com/nekomeowww/rc/commit/50f37dfcdc5e6979ee31c68c1d2ec8cc3055a61a))
* **repositories:** name failed submodules and add failurePolicy Continue ([#66](https://github.com/nekomeowww/rc/issues/66)) ([3cc21b8](https://github.com/nekomeowww/rc/commit/3cc21b81c385014b46d7d360563d07ceb67f13ce))
* run needy Actors and executor Workspaces from the manager ([#96](https://github.com/nekomeowww/rc/issues/96)) ([45f498d](https://github.com/nekomeowww/rc/commit/45f498df6b60906d2b29d5386e10b645513ec6fb))
* **runner:** include GitHub CLI ([#40](https://github.com/nekomeowww/rc/issues/40)) ([60dbf8c](https://github.com/nekomeowww/rc/commit/60dbf8cceeab1836abef19e879e8a32bcb5bc3a4))
* **runner:** include LobeHub CLI ([5456961](https://github.com/nekomeowww/rc/commit/5456961735ce15cc80db0d51417a25f915d3e3ec))
* **runner:** include Playwright Chromium dependencies ([17769f9](https://github.com/nekomeowww/rc/commit/17769f9d223086354d04886f650d3e6bb97bc0f5))
* **skills:** add rc workflow skills ([#21](https://github.com/nekomeowww/rc/issues/21)) ([29f0483](https://github.com/nekomeowww/rc/commit/29f0483f159a9c692e92a530d7d360334a35683e))
* support Windows repository and worktree mounts ([#33](https://github.com/nekomeowww/rc/issues/33)) ([f392f92](https://github.com/nekomeowww/rc/commit/f392f92e8d6d33df66730ba57438903108413c1c))
* **telemetry:** add OpenTelemetry SDK, traceparent, Echo v5, otelhttp, and otelgrpc integration ([#260](https://github.com/nekomeowww/rc/issues/260)) ([be76008](https://github.com/nekomeowww/rc/commit/be760083dbc2a5f2a3b661ba31985e58066fcd22))
* **tlsmux:** support pre-TLS plaintext SSH multiplexing on unified port ([#146](https://github.com/nekomeowww/rc/issues/146)) ([0a4157b](https://github.com/nekomeowww/rc/commit/0a4157b4a43cd268750400d774f0ce9f321fea09))
* **toolchains:** detect language toolchains ported from railpack and new-dockerfile ([#207](https://github.com/nekomeowww/rc/issues/207)) ([54a642a](https://github.com/nekomeowww/rc/commit/54a642a3679737d6473b6487aa2c037b002e06ef))
* **workspaces:** add Darwin runtime platform support ([#28](https://github.com/nekomeowww/rc/issues/28)) ([ca2c944](https://github.com/nekomeowww/rc/commit/ca2c94475add8a9b6aceb84f36afa4cc75eb80a7))
* **workspaces:** add DRA GPU reconciler, CNCF CDI DinD generator, and KWOK E2E ([#486](https://github.com/nekomeowww/rc/issues/486)) ([a9857a3](https://github.com/nekomeowww/rc/commit/a9857a3eed6c669a4e3f7af398025d0b373e9dd3))
* **workspaces:** add multi-environment Workspaces and EnvSpec-defined Environments to the API ([#222](https://github.com/nekomeowww/rc/issues/222)) ([9e173ec](https://github.com/nekomeowww/rc/commit/9e173ec8515ac52806c1dd9ac72e6f0af3d144eb))
* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** add PodLevelResources and WorkspaceWarmPool support ([#420](https://github.com/nekomeowww/rc/issues/420)) ([d0fa3b4](https://github.com/nekomeowww/rc/commit/d0fa3b4e85732b31a67cb24342c09c238908c2f6))
* **workspaces:** add the Actor resource ([#95](https://github.com/nekomeowww/rc/issues/95)) ([2ab117d](https://github.com/nekomeowww/rc/commit/2ab117d40f12504b31279e30f97344935fd67f59))
* **workspaces:** add Windows runtime platform support ([#18](https://github.com/nekomeowww/rc/issues/18)) ([75171af](https://github.com/nekomeowww/rc/commit/75171af6a774ba86546abbe48dd3f0b56a6e2ad3))
* **workspaces:** attach credentials during creation ([#5](https://github.com/nekomeowww/rc/issues/5)) ([f228d75](https://github.com/nekomeowww/rc/commit/f228d75635f70c408e048c9b1cbce0b7d6f48acb))
* **workspaces:** expose archive & runtime image/pull/env/resource options ([#390](https://github.com/nekomeowww/rc/issues/390)) ([df45314](https://github.com/nekomeowww/rc/commit/df453149d260c9bb7c86aab3b7e7ee9463ce265e))
* **workspaces:** hide the Kubernetes environment without a token ([#84](https://github.com/nekomeowww/rc/issues/84)) ([9605d5e](https://github.com/nekomeowww/rc/commit/9605d5ef3f693394d906894f2faae304df1de97a))
* **workspaces:** hot mount Linux Worktrees by default ([#46](https://github.com/nekomeowww/rc/issues/46)) ([dcc03d4](https://github.com/nekomeowww/rc/commit/dcc03d47edc75f0077e40d49c9e55870b44d50f3))
* **workspaces:** inject rc-kube from the controller ([#85](https://github.com/nekomeowww/rc/issues/85)) ([5f03fe9](https://github.com/nekomeowww/rc/commit/5f03fe90aaf48570e412d8e16d0cd42cd9cdf1ce))
* **workspaces:** let a Workspace serve as a needy executor ([#93](https://github.com/nekomeowww/rc/issues/93)) ([d1ad5c5](https://github.com/nekomeowww/rc/commit/d1ad5c5ee23aeb50d779b45e2a25f1299008f2ee))
* **workspaces:** mount LXCFS files into Linux runtime Pods ([#83](https://github.com/nekomeowww/rc/issues/83)) ([d830208](https://github.com/nekomeowww/rc/commit/d8302080c39e366858ecdd19ffbee9d3785c0a07))
* **workspaces:** mount several environments and activate them per shell ([#228](https://github.com/nekomeowww/rc/issues/228)) ([0664bb4](https://github.com/nekomeowww/rc/commit/0664bb431f4dcd90352e2bfad60a745a0b89e1b5))
* **workspaces:** move blank Workspaces to a changed image at the next start ([#87](https://github.com/nekomeowww/rc/issues/87)) ([ab870be](https://github.com/nekomeowww/rc/commit/ab870becf76dd194ce8f83d4b13b48b3dcf53424))
* **workspaces:** optional network integration for needy ([#97](https://github.com/nekomeowww/rc/issues/97)) ([1ce6190](https://github.com/nekomeowww/rc/commit/1ce619071a5811c188e65b474f7df3c518eac541))
* **workspaces:** persist needy daemon synced files and merge baselines on state PVC ([#143](https://github.com/nekomeowww/rc/issues/143)) ([987476f](https://github.com/nekomeowww/rc/commit/987476f74896565e6eabe85bb18231769d948684))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))
* **workspaces:** record WorkspaceEnvironment revisions, build them from spec.envSpec, and add the env-tools image ([#226](https://github.com/nekomeowww/rc/issues/226)) ([a133c1a](https://github.com/nekomeowww/rc/commit/a133c1a74ff2d0c6163d5f4d5715d8aee2a9c09e))
* **workspaces:** run a needy daemon for each namespace's executors ([#94](https://github.com/nekomeowww/rc/issues/94)) ([43b1878](https://github.com/nekomeowww/rc/commit/43b1878beabdbbc453e5a1deff6cb4f7caeecc15))
* **workspaces:** runtime activity, maxRunDuration, resident services, Pod metadata, and AdmissionRejected ([#78](https://github.com/nekomeowww/rc/issues/78)) ([d596d67](https://github.com/nekomeowww/rc/commit/d596d67aff7d36327665a56a1663c8841ef1cd07))
* **workspaces:** streamline generated workspace startup ([f57e197](https://github.com/nekomeowww/rc/commit/f57e1970f8d1617ebb37adf79b854bf4569620dc))
* **workspaces:** support Block-mode home PVC (virtio-blk) via podvolume & blockdev ([#385](https://github.com/nekomeowww/rc/issues/385)) ([235d9b1](https://github.com/nekomeowww/rc/commit/235d9b1acca018a41056b033be060495e7438ec0))
* **workspaces:** support detached credential processes ([d61a4ee](https://github.com/nekomeowww/rc/commit/d61a4ee66fc7c23588a59e04779f07d977ad1917))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))
* **workspaces:** watch RuntimeDefinition CRD, add Sysbox DinD and WarmPool parity ([#485](https://github.com/nekomeowww/rc/issues/485)) ([017ee71](https://github.com/nekomeowww/rc/commit/017ee71594c36414d16e22ef45e2089508ed16bb))
* **worktrees:** show age in kubectl output ([#15](https://github.com/nekomeowww/rc/issues/15)) ([b7fcc96](https://github.com/nekomeowww/rc/commit/b7fcc96304b2b1171630238080c6e7dbdbcfcfc7))


### Bug Fixes

* **archive:** bound Kopia metadata cache, disable file logs, and expose tmpfs/cache config ([#431](https://github.com/nekomeowww/rc/issues/431)) ([49461bb](https://github.com/nekomeowww/rc/commit/49461bbe6f0bbbef9a2fa3f7bd09934fe9a0012f))
* **ci:** use distinct concurrency groups in reusable image release workflows ([#157](https://github.com/nekomeowww/rc/issues/157)) ([7a9f8c8](https://github.com/nekomeowww/rc/commit/7a9f8c80453d6ed6635e6a643229ee5337073887))
* **cli:** allow owner to mount deferred Worktrees ([#42](https://github.com/nekomeowww/rc/issues/42)) ([c64b463](https://github.com/nekomeowww/rc/commit/c64b463d7397845196c0a05a629453715d2d7810))
* **controller:** preserve ready worktrees after job cleanup ([#39](https://github.com/nekomeowww/rc/issues/39)) ([9f64cc1](https://github.com/nekomeowww/rc/commit/9f64cc1a46f60b3bae8c905f2a4a54fc71e4119d))
* **controller:** prevent CreationTimestamp fallback in workspace start duration metrics ([#274](https://github.com/nekomeowww/rc/issues/274)) ([d02cdc2](https://github.com/nekomeowww/rc/commit/d02cdc29df65cfadccc68e7321c4a399d83ed228))
* **credentials:** preserve private projection permissions ([#4](https://github.com/nekomeowww/rc/issues/4)) ([92b7dc0](https://github.com/nekomeowww/rc/commit/92b7dc0c81209bb1a43234cf02f44db2101643ae))
* **deps:** migrate cel-go import path to cel.dev/cel-go v0.32.0 ([#405](https://github.com/nekomeowww/rc/issues/405)) ([f51119b](https://github.com/nekomeowww/rc/commit/f51119b921a7184a9f74f4eb061bd25d2336a1e0))
* **deps:** update aws-sdk-go-v2 monorepo ([#424](https://github.com/nekomeowww/rc/issues/424)) ([9f5380b](https://github.com/nekomeowww/rc/commit/9f5380b406bd71060bc621647059cc6a2c634904))
* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update deps.dev/util/semver digest to d305aa4 ([#359](https://github.com/nekomeowww/rc/issues/359)) ([5ad1871](https://github.com/nekomeowww/rc/commit/5ad1871f2bf12d86f34647f2dddc94f8f86025b4))
* **deps:** update github.com/tailscale/hujson digest to 8cf2fc3 ([#422](https://github.com/nekomeowww/rc/issues/422)) ([501dfc7](https://github.com/nekomeowww/rc/commit/501dfc73a11a077f23ca4342ee93751a6c3be6d5))
* **deps:** update go patch dependencies ([#355](https://github.com/nekomeowww/rc/issues/355)) ([d9a8492](https://github.com/nekomeowww/rc/commit/d9a84927d2f038688a9b023b2a8c05ea237b044f))
* **deps:** update go patch dependencies ([#392](https://github.com/nekomeowww/rc/issues/392)) ([7b8fd8f](https://github.com/nekomeowww/rc/commit/7b8fd8f0f0deffe32b27af14d1f4e97e729fd507))
* **deps:** update go patch dependencies ([#467](https://github.com/nekomeowww/rc/issues/467)) ([89e590c](https://github.com/nekomeowww/rc/commit/89e590c3699cc29520fd9e9ad62e18cfb6a442a0))
* **deps:** update go patch dependencies ([#508](https://github.com/nekomeowww/rc/issues/508)) ([972aa25](https://github.com/nekomeowww/rc/commit/972aa257da2af68c98b7b41995a137d65f83532d))
* **deps:** update golang.org/x dependencies ([#356](https://github.com/nekomeowww/rc/issues/356)) ([0bd19c1](https://github.com/nekomeowww/rc/commit/0bd19c132eb8e2a8f297360e9d7c55754f89fc01))
* **deps:** update grpc and protobuf dependencies ([#357](https://github.com/nekomeowww/rc/issues/357)) ([7fac8a7](https://github.com/nekomeowww/rc/commit/7fac8a772b749e8c9f19e78ef98046044527855e))
* **deps:** update k8s.io/utils digest to 0fdc4ec ([#373](https://github.com/nekomeowww/rc/issues/373)) ([c3cb36d](https://github.com/nekomeowww/rc/commit/c3cb36d92e5cc71a8360bbd22354127a3670a0f5))
* **deps:** update k8s.io/utils digest to 229abab ([#262](https://github.com/nekomeowww/rc/issues/262)) ([fd3a503](https://github.com/nekomeowww/rc/commit/fd3a503cd78264586a5c25e5796dc48ac0eb89f4))
* **deps:** update kubernetes dependencies to v0.38.0 ([#509](https://github.com/nekomeowww/rc/issues/509)) ([068eb7f](https://github.com/nekomeowww/rc/commit/068eb7ff398a1a9d7a0e42cfca3033a0c6c180ed))
* **deps:** update module cel.dev/cel-go to v0.33.4 ([#409](https://github.com/nekomeowww/rc/issues/409)) ([75a1a84](https://github.com/nekomeowww/rc/commit/75a1a84a40199927252b18cd2386d4fca584014b))
* **deps:** update module github.com/aws/aws-sdk-go-v2 to v1.51.0 ([#454](https://github.com/nekomeowww/rc/issues/454)) ([344afc7](https://github.com/nekomeowww/rc/commit/344afc79710136fff70a2d87278566c4ef288d08))
* **deps:** update module github.com/aws/aws-sdk-go-v2/service/s3 to v1.119.0 ([#428](https://github.com/nekomeowww/rc/issues/428)) ([5b2ca39](https://github.com/nekomeowww/rc/commit/5b2ca394cbe69bb954778e1dd96019c13fe5b215))
* **deps:** update module github.com/docker/cli to v29.10.1+incompatible ([#230](https://github.com/nekomeowww/rc/issues/230)) ([e6e7dfa](https://github.com/nekomeowww/rc/commit/e6e7dfa66d6ce82b8b75f638274cc7aa1a3e9b5d))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.4 ([#154](https://github.com/nekomeowww/rc/issues/154)) ([274b431](https://github.com/nekomeowww/rc/commit/274b431ff7067c26cb2e9d5568dd0c24961931d0))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update module github.com/labstack/echo/v5 to v5.5.0 ([#413](https://github.com/nekomeowww/rc/issues/413)) ([b5f9b2b](https://github.com/nekomeowww/rc/commit/b5f9b2b791203eee2ebefe5886ad7842df98a1a8))
* **deps:** update module github.com/moby/sys/mountinfo to v0.8.0 ([#358](https://github.com/nekomeowww/rc/issues/358)) ([80349e5](https://github.com/nekomeowww/rc/commit/80349e5989bf4fee188d1d0268332090ba139ac1))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.35.0 ([#158](https://github.com/nekomeowww/rc/issues/158)) ([d95f3b9](https://github.com/nekomeowww/rc/commit/d95f3b9143f6bb6000b4e24a4cc919b92d4fb890))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.37.0 ([#414](https://github.com/nekomeowww/rc/issues/414)) ([c659b99](https://github.com/nekomeowww/rc/commit/c659b9967cd593a1814b76c0e70ef4909c0ba525))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.38.0 ([#455](https://github.com/nekomeowww/rc/issues/455)) ([c82f8ea](https://github.com/nekomeowww/rc/commit/c82f8ea2b9d5e762f45483ce1c6c381f44def4de))
* **deps:** update module github.com/onsi/gomega to v1.46.0 ([#510](https://github.com/nekomeowww/rc/issues/510)) ([4d898d9](https://github.com/nekomeowww/rc/commit/4d898d978dd284e76f78016e40fb85df72024c57))
* **deps:** update module github.com/spiffe/go-spiffe/v2 to v2.11.0 ([#456](https://github.com/nekomeowww/rc/issues/456)) ([9613d4c](https://github.com/nekomeowww/rc/commit/9613d4cdcdc99635eaedc47da3e8b3a815a60534))
* **deps:** update module golang.org/x/crypto to v0.59.0 ([#127](https://github.com/nekomeowww/rc/issues/127)) ([b3e558e](https://github.com/nekomeowww/rc/commit/b3e558e0cf97a1039f54ad0ac271575b134dbf33))
* **deps:** update module golang.org/x/crypto to v0.60.0 ([#242](https://github.com/nekomeowww/rc/issues/242)) ([6a4e49f](https://github.com/nekomeowww/rc/commit/6a4e49f0e89e736b7a55a41bdd25ad3666d6007a))
* **deps:** update module golang.org/x/crypto to v0.62.0 ([#457](https://github.com/nekomeowww/rc/issues/457)) ([a8637a3](https://github.com/nekomeowww/rc/commit/a8637a3a4c99e5d88d253f74845c5b6d9c4eb080))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **deps:** update opentelemetry-go monorepo to v1.48.0 ([#265](https://github.com/nekomeowww/rc/issues/265)) ([de172b7](https://github.com/nekomeowww/rc/commit/de172b7971074efa407f4fe185e3a44d8636671e))
* **deps:** update opentelemetry-go-contrib monorepo to v0.73.0 ([#266](https://github.com/nekomeowww/rc/issues/266)) ([606a9d1](https://github.com/nekomeowww/rc/commit/606a9d18115d5c315925b57cc53a396bf9b64944))
* **devices:** wire DRA GPU templates, rc-kube injection, PVC recreate guard, x86sim CLI, and OTel metrics ([#519](https://github.com/nekomeowww/rc/issues/519)) ([60c6a73](https://github.com/nekomeowww/rc/commit/60c6a73935b19d562c9f0acb3397060b23945362))
* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))
* **docker:** install pinned gh .deb from GitHub Releases instead of rolling APT repo ([#360](https://github.com/nekomeowww/rc/issues/360)) ([583e15a](https://github.com/nekomeowww/rc/commit/583e15a1c16b63b272755bb640d7d16e32e0d806))
* **enva:** avoid ETXTBSY flake in install tests ([#256](https://github.com/nekomeowww/rc/issues/256)) ([bf98c35](https://github.com/nekomeowww/rc/commit/bf98c35f06b5dbc2aadc7c7063fa7e943d99601f))
* **enva:** detect what the benchmark repositories declare ([#235](https://github.com/nekomeowww/rc/issues/235)) ([0526100](https://github.com/nekomeowww/rc/commit/0526100e3ac20e44aec5d62df8167ad88beec80a))
* **enva:** restore benchmark fixtures and keep Renovate out of testdata ([#249](https://github.com/nekomeowww/rc/issues/249)) ([2eadf6f](https://github.com/nekomeowww/rc/commit/2eadf6fd06432e7dffaef02657d318d71bf2af28))
* **exec:** pipe stdin to end of file and never lose or repeat output ([#74](https://github.com/nekomeowww/rc/issues/74)) ([734b9fc](https://github.com/nekomeowww/rc/commit/734b9fcca547a75743a196786700fb09de919264))
* **gateway,helm:** support --spiffe-credential-dir for PodCertificate mode ([#513](https://github.com/nekomeowww/rc/issues/513)) ([9cff162](https://github.com/nekomeowww/rc/commit/9cff162bff08e986f4396f138c5f0cfe29552dc9))
* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))
* **helm:** register HTTP chart repositories before dependency build ([#502](https://github.com/nekomeowww/rc/issues/502)) ([9fca7d0](https://github.com/nekomeowww/rc/commit/9fca7d034006c0bf43e35726518049cd53897de0))
* **images:** allow images/packages/** in .dockerignore ([#290](https://github.com/nekomeowww/rc/issues/290)) ([c9152da](https://github.com/nekomeowww/rc/commit/c9152dad9a28e75121bd5cf7b083dbcf5bfabb72))
* **images:** correct Python 3.14.10 Windows installer SHA-256 ([2f4811a](https://github.com/nekomeowww/rc/commit/2f4811a30450873aec6c5c45094293ff7b3f48e2))
* **images:** decode byte[] responses when reading upstream SHA-256 lists on Windows ([56a4c2a](https://github.com/nekomeowww/rc/commit/56a4c2ae51c6203f1b944026f8ef3ccd212896f3))
* **images:** harden Windows runtime and local caches ([#32](https://github.com/nekomeowww/rc/issues/32)) ([e112eb0](https://github.com/nekomeowww/rc/commit/e112eb0af250881bd249576b53cf4ae2c68c7866))
* **images:** make Windows runner build compatible with LTSC 2025 ([cfeb0ac](https://github.com/nekomeowww/rc/commit/cfeb0ac0cd45ee9df934a2d25cb7f61b1105fe47))
* **images:** ship sftp-server in the Linux runner images ([#99](https://github.com/nekomeowww/rc/issues/99)) ([08351ab](https://github.com/nekomeowww/rc/commit/08351ab2532ba4eb83751116e2ffed07870f0fbb))
* **metrics:** avoid recording stale Ready=False LastTransitionTime as suspend duration ([#435](https://github.com/nekomeowww/rc/issues/435)) ([faeadcc](https://github.com/nekomeowww/rc/commit/faeadcc3008d71d345d13af15e1b1fe24e916af6))
* **needy:** unify manager config snapshot and add Actor-to-Executor wake lease ([#479](https://github.com/nekomeowww/rc/issues/479)) ([a050065](https://github.com/nekomeowww/rc/commit/a0500650532e8f4a7b9f7768deb7e37f695e03cf))
* **paths:** eliminate cross-OS path traversal and slash/filepath confusion with fspath ([#257](https://github.com/nekomeowww/rc/issues/257)) ([699011b](https://github.com/nekomeowww/rc/commit/699011b6bde0453fbea6de0d0aef3aba6478a9e2))
* persist Codex pnpm store outside worktrees ([#12](https://github.com/nekomeowww/rc/issues/12)) ([d794ed3](https://github.com/nekomeowww/rc/commit/d794ed3be93839763accff07d35c3b3f893f373c))
* **platform:** pre-create home mount parent dirs as runner user ([#362](https://github.com/nekomeowww/rc/issues/362)) ([a117a84](https://github.com/nekomeowww/rc/commit/a117a8427d024f36452891c1348abfdd58d1dae1))
* raise execution history limit to 15000 ([#56](https://github.com/nekomeowww/rc/issues/56)) ([9acf0fd](https://github.com/nekomeowww/rc/commit/9acf0fd3465e77917df486b47f14d9ef489a8d0f))
* **rc-kube:** treat missing activation.json as empty in enva ([#520](https://github.com/nekomeowww/rc/issues/520)) ([849a59f](https://github.com/nekomeowww/rc/commit/849a59f9a1a4a5f06b1a6e1b1813bb3c8c23471b))
* **rc-kube:** use absolute paths in TestSessionIgnore on Windows ([#252](https://github.com/nekomeowww/rc/issues/252)) ([2b7e07e](https://github.com/nekomeowww/rc/commit/2b7e07e42761ce9ab90411d6740b20f9bfdf7e5a))
* **rcctl:** retry Workspace mount updates that conflict with other writers ([#243](https://github.com/nekomeowww/rc/issues/243)) ([a1fb5a0](https://github.com/nekomeowww/rc/commit/a1fb5a021d4b82d76a948faa16be1a931f21e4b5))
* **rcctl:** support workspace mount access modes ([#23](https://github.com/nekomeowww/rc/issues/23)) ([b3b544b](https://github.com/nekomeowww/rc/commit/b3b544b3a9c9058fef22b87e632e97541581a3fe))
* **rcctl:** treat DockerVolumeProvisioning and Restoring as transient readiness reasons ([#443](https://github.com/nekomeowww/rc/issues/443)) ([e1a79ef](https://github.com/nekomeowww/rc/commit/e1a79ef42b4044da162b92f26baead1ecdc1a261))
* **rckube,datad:** eliminate shutdown and PTY resize races ([#136](https://github.com/nekomeowww/rc/issues/136)) ([37aab0f](https://github.com/nekomeowww/rc/commit/37aab0f97bdc9243409934b3b3a0c9ecdb64574d))
* **rckube,datad:** prevent Data Plane backpressure byte drops and bound heap log retention ([#448](https://github.com/nekomeowww/rc/issues/448)) ([e13547a](https://github.com/nekomeowww/rc/commit/e13547a384f2bdf2f7decd6cf021814abff962a2))
* **rckube:** handle Windows SSH and process startup failures ([#20](https://github.com/nekomeowww/rc/issues/20)) ([4dda1cd](https://github.com/nekomeowww/rc/commit/4dda1cde199b9d26783a7bcf77ce4bfcb27abca5))
* **rckube:** keep lossless attach output when the reader is slow at exit ([#86](https://github.com/nekomeowww/rc/issues/86)) ([42b8b8f](https://github.com/nekomeowww/rc/commit/42b8b8f4e62300c0054cdb3cc0f9a07b4709cb35))
* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))
* recover terminal workspace runtimes ([#52](https://github.com/nekomeowww/rc/issues/52)) ([36beda4](https://github.com/nekomeowww/rc/commit/36beda43e7a373ab44645844a07d2697bc526101))
* **release:** avoid Windows quoting and cache export failures ([71a6136](https://github.com/nekomeowww/rc/commit/71a6136135ce3b47ad79df703b2e2c3ab9f93886))
* **release:** link controller image to repository ([db789ff](https://github.com/nekomeowww/rc/commit/db789ff28d798df942622ec63fe246c524dbdefd))
* **release:** publish Wayland runner image ([#8](https://github.com/nekomeowww/rc/issues/8)) ([ef2565c](https://github.com/nekomeowww/rc/commit/ef2565ca427f3d1a7a54cc3f9ff6fa5fcc73a36e))
* **repositories:** fail Worktrees and RepositoryExecs fast on a failed Repository ([#65](https://github.com/nekomeowww/rc/issues/65)) ([2e3e700](https://github.com/nekomeowww/rc/commit/2e3e700a904c8e47210bab4fd2d475d0ee91a1f1))
* **repositories:** fetch only the parent before updating submodules ([#77](https://github.com/nekomeowww/rc/issues/77)) ([304aea3](https://github.com/nekomeowww/rc/commit/304aea387d94702ab0169de130c7f68042c59927))
* **repositories:** grow the filesystem of a Worktree cloned larger than its Repository ([#244](https://github.com/nekomeowww/rc/issues/244)) ([5abc0ce](https://github.com/nekomeowww/rc/commit/5abc0ce5191715550d848156f6601b80f14bb0aa))
* **repositories:** retry transient clone failures and recover from failed or recreated Repositories ([#237](https://github.com/nekomeowww/rc/issues/237)) ([c42c4da](https://github.com/nekomeowww/rc/commit/c42c4da8b0b5a94069a74f5ee7277d9c2b21c92f))
* **runner-wayland:** patch xdpw SHM capture ([#9](https://github.com/nekomeowww/rc/issues/9)) ([757d441](https://github.com/nekomeowww/rc/commit/757d44162fbe07aeb0ba20e6650a7ba1d3d916b0))
* **runner-wayland:** scan readable DRM render nodes and honor WLR_RENDERER ([#482](https://github.com/nekomeowww/rc/issues/482)) ([39606e3](https://github.com/nekomeowww/rc/commit/39606e35270f8730fc4b66c1394a4d3291e2fe2f))
* **runtime:** format block-mode docker storage in rc-kube initContainer ([#521](https://github.com/nekomeowww/rc/issues/521)) ([2d97e2f](https://github.com/nekomeowww/rc/commit/2d97e2f430ed96791aff6c2a28b4e5e04e3291ff))
* **runtime:** reap orphan descendants when serving as PID 1 ([#43](https://github.com/nekomeowww/rc/issues/43)) ([bd95318](https://github.com/nekomeowww/rc/commit/bd953183a7f1b355b7460e55bfadd9a62aa3921b))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
* **telemetry:** default service.instance.id to uuid.NewString() ([#277](https://github.com/nekomeowww/rc/issues/277)) ([849f8f4](https://github.com/nekomeowww/rc/commit/849f8f4de236eb88dfd159272d737e0e2766a84e))
* **tests:** satisfy workspace credential lint ([#6](https://github.com/nekomeowww/rc/issues/6)) ([6e520f5](https://github.com/nekomeowww/rc/commit/6e520f557236d02d4a01e687045ce7ba4d53e0d8))
* **tlsmux:** fast-path h2 and http/1.1 ALPN to raw tls.Conn for HTTP/2 support ([#147](https://github.com/nekomeowww/rc/issues/147)) ([19bfe90](https://github.com/nekomeowww/rc/commit/19bfe9044fc3414499c1cd2eafd90d1aebe59493))
* **warmpool:** apply manager config rollouts and support Block home PVCs ([#450](https://github.com/nekomeowww/rc/issues/450)) ([501793a](https://github.com/nekomeowww/rc/commit/501793a9fb6b6bdf5390a2a8cbb3e8ddfb6383f9))
* **workspaces,datad:** widen start timeout to 1h and track in-flight dataplane activity ([#383](https://github.com/nekomeowww/rc/issues/383)) ([7ac0887](https://github.com/nekomeowww/rc/commit/7ac0887d8ac7af8b89000ced5faedf6c877c4ed7))
* **workspaces,rcplatform,enva:** fix env convergence, Windows env merge, and shell quoting ([#267](https://github.com/nekomeowww/rc/issues/267)) ([df47065](https://github.com/nekomeowww/rc/commit/df470656b9b46fff683568475133f22568926936))
* **workspaces:** auto-fallback default storage volumeMode to RuntimeDefinition capabilities ([#522](https://github.com/nekomeowww/rc/issues/522)) ([4ef14c5](https://github.com/nekomeowww/rc/commit/4ef14c5d53e4b97b336be3f17ac31ef491b17379))
* **workspaces:** back off repeated hot Worktree mount helper exits ([#462](https://github.com/nekomeowww/rc/issues/462)) ([6c9d7ef](https://github.com/nekomeowww/rc/commit/6c9d7ef3b17bb7fe9bf03287cfba24d8c6f26ef0))
* **workspaces:** delete exec environment Secrets after start and exclude CLAUDE_CODE_* ([#64](https://github.com/nekomeowww/rc/issues/64)) ([466b324](https://github.com/nekomeowww/rc/commit/466b32463ee3715895c923905b5a71e88268544c))
* **workspaces:** do not count a cold start as idle time ([#81](https://github.com/nekomeowww/rc/issues/81)) ([edeab99](https://github.com/nekomeowww/rc/commit/edeab997acd861aa68aaef6c6f77e5796ce6b9e3))
* **workspaces:** harden start metrics, archive recovery, and unschedulable archive toleration ([#384](https://github.com/nekomeowww/rc/issues/384)) ([ea094b5](https://github.com/nekomeowww/rc/commit/ea094b59a4eb996d26e9169c83c1f7630acf4696))
* **workspaces:** include darwin in unsupported OS message and refresh Windows worker docs ([#60](https://github.com/nekomeowww/rc/issues/60)) ([bf0e847](https://github.com/nekomeowww/rc/commit/bf0e8479355e57578e950eb05ea148370576b0a7))
* **workspaces:** keep helper Pod PVC volumes RW to avoid XFS RO race ([#364](https://github.com/nekomeowww/rc/issues/364)) ([66eec0a](https://github.com/nekomeowww/rc/commit/66eec0adaffb6ee85ac9d461a805f3b49d2055c0))
* **workspaces:** list a Workspace's executions through the target index ([#58](https://github.com/nekomeowww/rc/issues/58)) ([c7dd84e](https://github.com/nekomeowww/rc/commit/c7dd84ea8bb8f7a923a725b8390282ce60eff1ac))
* **workspaces:** make archive STS sessionDuration configurable and auto-refresh expiring restore creds ([#411](https://github.com/nekomeowww/rc/issues/411)) ([975c035](https://github.com/nekomeowww/rc/commit/975c0353e98714fad0dc3a10533f77eb7bec2cc2))
* **workspaces:** map GPU requests to the controller's resource names and report unschedulable runtimes ([#245](https://github.com/nekomeowww/rc/issues/245)) ([10ca913](https://github.com/nekomeowww/rc/commit/10ca91330597b37f52eaef505a725e0fcc3fdd4b))
* **workspaces:** preserve Get NotFound error when creating Data Plane Secrets ([#103](https://github.com/nekomeowww/rc/issues/103)) ([4855c66](https://github.com/nekomeowww/rc/commit/4855c6677f9ce327b10c90212df59832aa18e33c))
* **workspaces:** remount hot Worktrees whose helper Pod exited ([#247](https://github.com/nekomeowww/rc/issues/247)) ([edd0f75](https://github.com/nekomeowww/rc/commit/edd0f7550a1ae7fc70cb57f2b2650b6cba3231bc))
* **workspaces:** replace Kata runtime Pods instead of in-place resize ([#408](https://github.com/nekomeowww/rc/issues/408)) ([8294cf5](https://github.com/nekomeowww/rc/commit/8294cf515ffa874b57b9cad77a106341a0d92df0))
* **workspaces:** report the generation a Workspace reconcile read ([#238](https://github.com/nekomeowww/rc/issues/238)) ([61dddeb](https://github.com/nekomeowww/rc/commit/61dddebd5fb395cdbae65971a83bed2ed93fcae2))
* **workspaces:** report WaitForFirstConsumer home storage instead of hanging ([#68](https://github.com/nekomeowww/rc/issues/68)) ([dbd90ff](https://github.com/nekomeowww/rc/commit/dbd90ffa8822c81d4a66b42f2ba541dbae692dd7))
* **workspaces:** require explicit temporary runs ([#16](https://github.com/nekomeowww/rc/issues/16)) ([7d16a48](https://github.com/nekomeowww/rc/commit/7d16a480cbbe421164cc182db741baabc8c9ea17))
* **workspaces:** respect home PVC storage class when claiming warm pool pods ([#469](https://github.com/nekomeowww/rc/issues/469)) ([9170707](https://github.com/nekomeowww/rc/commit/917070776cab2434b5ac8d8be5883b3fd788ea59))
* **workspaces:** skip S3 archive on unbound PVCs and stop counting transient Unschedulable as start failure ([#344](https://github.com/nekomeowww/rc/issues/344)) ([c0b20a1](https://github.com/nekomeowww/rc/commit/c0b20a171d2603785fb0a1cc1a3b3ef1f98400f8))
* **workspaces:** skip S3 archive when suspending in Restoring state ([#371](https://github.com/nekomeowww/rc/issues/371)) ([e6bf279](https://github.com/nekomeowww/rc/commit/e6bf27928ac2259f847884fae293a40513b075dc))
* **workspaces:** treat an unanswered activity query as activity, not idleness ([#393](https://github.com/nekomeowww/rc/issues/393)) ([a376d48](https://github.com/nekomeowww/rc/commit/a376d4816879b11264db9be79be53fafabdc056d))
* **worktrees:** restore missing fi in checkout script ([#447](https://github.com/nekomeowww/rc/issues/447)) ([63b9750](https://github.com/nekomeowww/rc/commit/63b9750c4f76fce4c70c3768e75ed8a4bdfaa7cc))


### Performance Improvements

* **docker,workspaces:** cut first-docker boot to ~2.2s and warm wake by ~4-5s ([#347](https://github.com/nekomeowww/rc/issues/347)) ([f32fd4a](https://github.com/nekomeowww/rc/commit/f32fd4aefe1df78c2cb1650116d4e271acdd10ce))
* **exec:** return as soon as the process exits and stop serializing reconciles ([#75](https://github.com/nekomeowww/rc/issues/75)) ([53e355f](https://github.com/nekomeowww/rc/commit/53e355faa7a2b1573af3f5493747a605cb74f7ae))
* **platform:** use Kubernetes ImageVolume for rc-kube binary injection ([#459](https://github.com/nekomeowww/rc/issues/459)) ([0e9d0fe](https://github.com/nekomeowww/rc/commit/0e9d0feebe5c95155334abe9adca24f0c9002142))
* **pods:** disable service links on archive helpers and set OnRootMismatch on needy ([#449](https://github.com/nekomeowww/rc/issues/449)) ([150daa9](https://github.com/nekomeowww/rc/commit/150daa9a74b41b80f20a78320cc4f8be066c1ead))
* **rcctl:** share one connection and skip API discovery ([#79](https://github.com/nekomeowww/rc/issues/79)) ([a35c626](https://github.com/nekomeowww/rc/commit/a35c626124f832a4b40c7635d4dd764fe20ca73e))
* **workspaces:** add progressive ext4-block archive and restore format ([#419](https://github.com/nekomeowww/rc/issues/419)) ([a6a779e](https://github.com/nekomeowww/rc/commit/a6a779e000611d06fe7de04f64a539f8d9d3e344))
* **workspaces:** eliminate warm-wake exec probes, lazy DinD startup gating, and blockdev forks ([#418](https://github.com/nekomeowww/rc/issues/418)) ([5841cbb](https://github.com/nekomeowww/rc/commit/5841cbbeecd9af8166c4e746a19d6702d33ac779))
* **workspaces:** kopia tmpfs/cache tuning and progressive standalone runc restore Job ([#416](https://github.com/nekomeowww/rc/issues/416)) ([78bdd43](https://github.com/nekomeowww/rc/commit/78bdd43ce9b0489f007f9d9e29eeabaea6955c29))
* **workspaces:** optimize warm-wake and DinD startup latency ([#417](https://github.com/nekomeowww/rc/issues/417)) ([43128a9](https://github.com/nekomeowww/rc/commit/43128a97dc4db363d382a96883cffd048f7ba1ad))
* **worktrees:** initialize checkouts in cloned roots ([#45](https://github.com/nekomeowww/rc/issues/45)) ([691d40a](https://github.com/nekomeowww/rc/commit/691d40afcd93e2e8299e4cfa1810c49ac4ed4666))


### Code Refactoring

* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57)) ([b69d714](https://github.com/nekomeowww/rc/commit/b69d714e641de24d0c1ebf1c341525a4b00859be))

## [0.58.0](https://github.com/nekomeowww/rc/compare/v0.57.0...v0.58.0) (2026-12-18)


### ⚠ BREAKING CHANGES

* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71))
* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34))

### Features

* add doctor and safe prune commands ([#55](https://github.com/nekomeowww/rc/issues/55)) ([7444575](https://github.com/nekomeowww/rc/commit/74445755434df4406a9d76a0e890f03199cfdfd5))
* add JavaScript tooling to Codex image ([#11](https://github.com/nekomeowww/rc/issues/11)) ([dabce92](https://github.com/nekomeowww/rc/commit/dabce925e2da4fffd5ed46b0150d13cd82844e1f))
* add workspace execution retention and transcript cleanup ([#54](https://github.com/nekomeowww/rc/issues/54)) ([12b11f2](https://github.com/nekomeowww/rc/commit/12b11f2995765f12aaebd079737aaa937c34e62e))
* add workspace lifecycle retention ([#53](https://github.com/nekomeowww/rc/issues/53)) ([bcc37b3](https://github.com/nekomeowww/rc/commit/bcc37b356757d56509f4cf324ae1faa6f4ce8233))
* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **api:** add RuntimeDefinition CRD, Workspace DRA GPU fields, and RBAC ([#494](https://github.com/nekomeowww/rc/issues/494)) ([465acf8](https://github.com/nekomeowww/rc/commit/465acf8636cb9b86dbb7f882e21df542cb9e836a))
* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **apis,devicedef:** add pkg/k8s/devicedef and DeviceDefinition, Device, DeviceWarmPool CRDs ([#490](https://github.com/nekomeowww/rc/issues/490)) ([ed54723](https://github.com/nekomeowww/rc/commit/ed547234994affda28ecb33bb48d3126e0507c4b))
* **apis:** add datad device v1alpha1 lifecycle and hardware protobufs and Go SDK ([#496](https://github.com/nekomeowww/rc/issues/496)) ([989e953](https://github.com/nekomeowww/rc/commit/989e953aa9749e7c8f45207e23a6d84058f17226))
* **config:** resolve Workspace and Environment settings once per reconcile ([#527](https://github.com/nekomeowww/rc/issues/527)) ([a0023ce](https://github.com/nekomeowww/rc/commit/a0023ce53d23c6267f59af4ba9d30add4e26f2bd))
* **controllers:** add DeviceDefinition, Device, and DeviceWarmPool controllers and RBAC ([#498](https://github.com/nekomeowww/rc/issues/498)) ([834053f](https://github.com/nekomeowww/rc/commit/834053ffcc75b0e3c23cd57cbe4eb8d508a9b709))
* **credentials:** project native SSH config ([#3](https://github.com/nekomeowww/rc/issues/3)) ([404645a](https://github.com/nekomeowww/rc/commit/404645accd6f019374e01290378329dd008685b6))
* **datad:** add configurable CORS support to HTTP Data Plane Gateway ([#138](https://github.com/nekomeowww/rc/issues/138)) ([83916e0](https://github.com/nekomeowww/rc/commit/83916e020f868b9b26480dd4e67a64a7a1437ea3))
* **datad:** add mTLS SSH data plane, TLS SNI listener, and gRPC auth plugin ([#123](https://github.com/nekomeowww/rc/issues/123)) ([86f42d0](https://github.com/nekomeowww/rc/commit/86f42d0f5dab0d35a93ca6563566e73d69eae748))
* **datad:** add per-IP rate limiting and smooth bandwidth shaping to gateway ([#140](https://github.com/nekomeowww/rc/issues/140)) ([add04e0](https://github.com/nekomeowww/rc/commit/add04e0faf79af7fd229991c41355a2e90fa11d1))
* **datad:** unify external gRPC auth for SSH, execd, and E2B ([#137](https://github.com/nekomeowww/rc/issues/137)) ([80382f1](https://github.com/nekomeowww/rc/commit/80382f1fd8cf743fd8abf4f04ceb9de7dba45cca))
* **dataplane:** add execd & envd Workspace Data Plane, mTLS gateway, and SDK conformance E2E ([#100](https://github.com/nekomeowww/rc/issues/100)) ([835c20c](https://github.com/nekomeowww/rc/commit/835c20c6d9b7f270fb10f0d14e18f51f9986fefe))
* **dataplane:** replace self-managed CA with SPIFFE/SPIRE mTLS ([#284](https://github.com/nekomeowww/rc/issues/284)) ([a479116](https://github.com/nekomeowww/rc/commit/a47911649d85fab418393d1d5f080614c13eb0fe))
* **dataplane:** support SPIFFE Filesystem Delivery and PodCertificate projected volumes ([#349](https://github.com/nekomeowww/rc/issues/349)) ([0732265](https://github.com/nekomeowww/rc/commit/0732265a8872a6973b1ab499df475bc9cd922f8a))
* **detect:** add toolchain detection, shared formats, and tool managers ([#195](https://github.com/nekomeowww/rc/issues/195)) ([3fde345](https://github.com/nekomeowww/rc/commit/3fde34557b748ab2513581ad4a0ca382528d510e))
* **devcontainer:** model devcontainer.json and Dev Container Features ([#201](https://github.com/nekomeowww/rc/issues/201)) ([84aa347](https://github.com/nekomeowww/rc/commit/84aa34772f5d02e691d6394a907b462ee651f5f2))
* **devices:** add rc-kube lifecycle/hardware gRPC server and rcctl devices CLI ([#499](https://github.com/nekomeowww/rc/issues/499)) ([49e6d2b](https://github.com/nekomeowww/rc/commit/49e6d2b1938c759121013983fdada4bf46b9405d))
* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))
* **docker:** bump bundled @openai/codex to 0.177.3 ([#366](https://github.com/nekomeowww/rc/issues/366)) ([abe7273](https://github.com/nekomeowww/rc/commit/abe7273eb52143bbb6700ee4d2d1e436e67b7276))
* **enva:** add a tar package that extracts archives safely ([#215](https://github.com/nekomeowww/rc/issues/215)) ([618efb0](https://github.com/nekomeowww/rc/commit/618efb00f8c6d5b44523249a818fb6c6b19750fc))
* **enva:** add an OCI registry client ([#217](https://github.com/nekomeowww/rc/issues/217)) ([f7c1a43](https://github.com/nekomeowww/rc/commit/f7c1a433086c882f14d2bd2d123870d0695825d4))
* **enva:** add fspath, validated slash path values ([#254](https://github.com/nekomeowww/rc/issues/254)) ([2de9826](https://github.com/nekomeowww/rc/commit/2de9826414ea6f72dee5271e40b6bb66fa5830ed))
* **enva:** add helpers to redact secrets, copy files, and merge env ([#214](https://github.com/nekomeowww/rc/issues/214)) ([8a57347](https://github.com/nekomeowww/rc/commit/8a57347654be9560c3827186a9c895f84d1814db))
* **enva:** add the build report and progress events ([#216](https://github.com/nekomeowww/rc/issues/216)) ([e7404e8](https://github.com/nekomeowww/rc/commit/e7404e8782d177632ae02733d1f44cba497f3fd4))
* **enva:** add the steps, package installers, and overlay builders ([#219](https://github.com/nekomeowww/rc/issues/219)) ([c2cdc95](https://github.com/nekomeowww/rc/commit/c2cdc9525c67e72feee9b7d8e0756b80e845efb3))
* **enva:** build EnvSpecs in place in three stages ([#167](https://github.com/nekomeowww/rc/issues/167)) ([2b0ce12](https://github.com/nekomeowww/rc/commit/2b0ce120baf7d298efab33d8146603666cd60371))
* **enva:** fetch Dev Container Features from OCI registries ([#218](https://github.com/nekomeowww/rc/issues/218)) ([780eebc](https://github.com/nekomeowww/rc/commit/780eebc8e2e5bb26078b33c4ba1a8b9c0e4a7107))
* **enva:** install mise tools and mise overlays from their config files ([#233](https://github.com/nekomeowww/rc/issues/233)) ([9775085](https://github.com/nekomeowww/rc/commit/9775085291e3d28c0de13c3786a00083d3368973))
* **enva:** plan units with input digests and install them into given paths ([#240](https://github.com/nekomeowww/rc/issues/240)) ([283c536](https://github.com/nekomeowww/rc/commit/283c5363f79e0c30ea7da33165b4c1988cb43ef1))
* **enva:** propose an EnvSpec from the files an edit session changed ([#220](https://github.com/nekomeowww/rc/issues/220)) ([b9f5876](https://github.com/nekomeowww/rc/commit/b9f58763def116346294bf81d3190f9073255b15))
* **enva:** replay an EnvSpec on any host and describe runs with builder.Config ([#221](https://github.com/nekomeowww/rc/issues/221)) ([16ee8b0](https://github.com/nekomeowww/rc/commit/16ee8b0432ea2b40958c84e0614a8295f0284cdc))
* **envcache:** key environment cache units and lay out their artifacts ([#241](https://github.com/nekomeowww/rc/issues/241)) ([47cb973](https://github.com/nekomeowww/rc/commit/47cb97392506f25cc39ef01b35061483c1def4aa))
* **envd:** add E2B-compatible GET /metrics endpoint ([#381](https://github.com/nekomeowww/rc/issues/381)) ([979dc56](https://github.com/nekomeowww/rc/commit/979dc56cd676f3c5e72f5dea6b1da69f9ab0ffa3))
* **envspec:** add the EnvSpec v1 enums ([#196](https://github.com/nekomeowww/rc/issues/196)) ([628010e](https://github.com/nekomeowww/rc/commit/628010e21f945cd26aa91a406b7277ce796e9a07))
* **envspec:** add the EnvSpec v1 types and strict decoding ([#197](https://github.com/nekomeowww/rc/issues/197)) ([b6b30de](https://github.com/nekomeowww/rc/commit/b6b30deb839b210a2dd1b1016e79ab89aa20b7ee))
* **envspec:** build an EnvSpec from toolchain detection results ([#208](https://github.com/nekomeowww/rc/issues/208)) ([13b0085](https://github.com/nekomeowww/rc/commit/13b00854bcbb8b90bb5ac59d24bd07447749f632))
* **envspec:** compute EnvSpec build keys and content hashes ([#200](https://github.com/nekomeowww/rc/issues/200)) ([5ba148e](https://github.com/nekomeowww/rc/commit/5ba148e39af62295bdddae355a09b8193a644ee6))
* **envspec:** convert devcontainer.json into an EnvSpec ([#206](https://github.com/nekomeowww/rc/issues/206)) ([758622a](https://github.com/nekomeowww/rc/commit/758622a1d7429e1831f64f67af389ad9c3361531))
* **envspec:** export the EnvSpec v1 JSON Schema ([#198](https://github.com/nekomeowww/rc/issues/198)) ([1a40adb](https://github.com/nekomeowww/rc/commit/1a40adb4ed55873aa271eef35667fc5ff7ddcee6))
* **envspec:** validate EnvSpecs field by field ([#199](https://github.com/nekomeowww/rc/issues/199)) ([5a5c521](https://github.com/nekomeowww/rc/commit/5a5c5215b0fb281117eae9ba560d0eee5be71412))
* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71)) ([29d5fb7](https://github.com/nekomeowww/rc/commit/29d5fb7273ae62d7f6b744acf60c11c6578a3898))
* **fslayer:** capture root filesystem changes as an OCI layer ([#165](https://github.com/nekomeowww/rc/issues/165)) ([21f7460](https://github.com/nekomeowww/rc/commit/21f7460a6daa86e5bb4cda95c995ece31c7fbccb))
* **helm:** add official rc Helm chart (v0.52.2) ([#463](https://github.com/nekomeowww/rc/issues/463)) ([0285dfe](https://github.com/nekomeowww/rc/commit/0285dfe6b79154e2073c72c985eafbf16bf3fc30))
* **helm:** add optional community subcharts for NFD, Kata, SPIRE, and CSI ([#476](https://github.com/nekomeowww/rc/issues/476)) ([1b622e3](https://github.com/nekomeowww/rc/commit/1b622e31320452919acbefeee0ef9ccfc0a7d0d0))
* **images:** add Antigravity CLI (agy) runner image variant ([#155](https://github.com/nekomeowww/rc/issues/155)) ([8f544ad](https://github.com/nekomeowww/rc/commit/8f544ad5b3da643ed70422a1735c86bb49358fba))
* **images:** add block-archive image for ext4-block archive/restore ([#434](https://github.com/nekomeowww/rc/issues/434)) ([7d377e8](https://github.com/nekomeowww/rc/commit/7d377e8b70b10277b38a6a143c0131bab8e361b1))
* **images:** add Claude Code runner image variant ([#153](https://github.com/nekomeowww/rc/issues/153)) ([0cf507c](https://github.com/nekomeowww/rc/commit/0cf507c15726111cdd3fb5ca1161c951eaf719be))
* **images:** add native build toolchains ([#25](https://github.com/nekomeowww/rc/issues/25)) ([f052c91](https://github.com/nekomeowww/rc/commit/f052c916bfc9e982bf4eea007e8821c091a5ba17))
* **images:** add runner-agents image bundling Claude Code, Codex, and agy ([#190](https://github.com/nekomeowww/rc/issues/190)) ([508c38c](https://github.com/nekomeowww/rc/commit/508c38c9e28a589e96c6a40236645541229a521c))
* **images:** add tmux to the Linux runner images ([#89](https://github.com/nekomeowww/rc/issues/89)) ([d3bf630](https://github.com/nekomeowww/rc/commit/d3bf630c66a7f86a80a1a25b0513a6c6dbc32b33))
* **images:** add Wayland runner runtime ([#7](https://github.com/nekomeowww/rc/issues/7)) ([fa1651a](https://github.com/nekomeowww/rc/commit/fa1651a410d1b9fb7e1e08b87b1e83afdb48d70f))
* **images:** install agent-browser and Chromium in Linux workspace runners ([#389](https://github.com/nekomeowww/rc/issues/389)) ([56b5007](https://github.com/nekomeowww/rc/commit/56b50079a45f8a81edd066b6fd29700890fecade))
* **images:** install jq in the Linux workspace runners ([#382](https://github.com/nekomeowww/rc/issues/382)) ([c7b1fa4](https://github.com/nekomeowww/rc/commit/c7b1fa443768700c1e568143657dc89baa8cfb57))
* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))
* **images:** move Linux cache and pnpm store under /home/agent/.cache ([#375](https://github.com/nekomeowww/rc/issues/375)) ([cb791bd](https://github.com/nekomeowww/rc/commit/cb791bd396b168750eb1791a789fe2fe74d02ef3))
* isolate persistent volume claim identities ([#49](https://github.com/nekomeowww/rc/issues/49)) ([9d6872c](https://github.com/nekomeowww/rc/commit/9d6872cce809c6ac1396dda1eed4a60480d45e99))
* **jcs:** add RFC 8785 JSON canonicalization ([#194](https://github.com/nekomeowww/rc/issues/194)) ([f6f8c87](https://github.com/nekomeowww/rc/commit/f6f8c87c9555eff9e3aa68b294583340fd179f55))
* **k8s:** add runtimedef and resourceclaim packages and preserve podresize claims ([#483](https://github.com/nekomeowww/rc/issues/483)) ([297102c](https://github.com/nekomeowww/rc/commit/297102c90d81f5ddecf30a796a5c66c0a1f0ad65))
* make worktree clone storage recoverable ([#50](https://github.com/nekomeowww/rc/issues/50)) ([6bd3561](https://github.com/nekomeowww/rc/commit/6bd35613886037afa67c45b50616994dfd13ef8c))
* make Worktree lifecycle operations safe ([#14](https://github.com/nekomeowww/rc/issues/14)) ([b9649ae](https://github.com/nekomeowww/rc/commit/b9649ae01e2ba1417c23fd2321490837f9d6c9bf))
* manage generated worktree ownership ([#51](https://github.com/nekomeowww/rc/issues/51)) ([1d168a8](https://github.com/nekomeowww/rc/commit/1d168a8dba5bec69635b75b1796527bdee5c48bd))
* **manager:** add ConfigMap configuration with hot reload and Outdated propagation ([#395](https://github.com/nekomeowww/rc/issues/395)) ([d56268c](https://github.com/nekomeowww/rc/commit/d56268c41542477005335aee1a0cdcfbfa961ac2))
* **managerconfig,rcctl:** add resource-shaped defaults with when rules and rcctl flags ([#436](https://github.com/nekomeowww/rc/issues/436)) ([0f51dad](https://github.com/nekomeowww/rc/commit/0f51dad30bca547748ded2a00d406f94c9d5c472))
* **manager:** harden ConfigMap hot reload and add progressive rollouts ([#397](https://github.com/nekomeowww/rc/issues/397)) ([8c17514](https://github.com/nekomeowww/rc/commit/8c17514f1bb9aa3b0062f1eee53e6e037007c972))
* **manager:** support matchRuntimeClasses, rollouts.lxcfsDir, and CEL when rules ([#403](https://github.com/nekomeowww/rc/issues/403)) ([a7595c0](https://github.com/nekomeowww/rc/commit/a7595c0fc04275e93413f5e2be7ca7d882a5e06e))
* **metrics:** add OTel-compliant workspace and datad gateway metrics ([#263](https://github.com/nekomeowww/rc/issues/263)) ([616cdd0](https://github.com/nekomeowww/rc/commit/616cdd0936afa59e2ddd54c960a37fffaa7fad89))
* **needy:** add rc's needy helpers ([#92](https://github.com/nekomeowww/rc/issues/92)) ([8ce60c9](https://github.com/nekomeowww/rc/commit/8ce60c9a0076b3093769368eaa950c53189d70ee))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))
* **pkg:** add pkg/apierrors and execd/envd protocol error mappers ([#128](https://github.com/nekomeowww/rc/issues/128)) ([86706d8](https://github.com/nekomeowww/rc/commit/86706d8427dfb79d4eec912333f64b9afa1a3fb7))
* **pkg:** add pkg/echox generic Response wrapper and route Register ([#130](https://github.com/nekomeowww/rc/issues/130)) ([8e2e62d](https://github.com/nekomeowww/rc/commit/8e2e62d7ee30ec9fdad68b1d32edd15093ce1514))
* **pkg:** add pkg/syncx concurrency primitives (Semaphore, Queue, Poller) ([#129](https://github.com/nekomeowww/rc/issues/129)) ([438bed5](https://github.com/nekomeowww/rc/commit/438bed51df6749b427a9a84aa8e6c75f8d6c8a01))
* **rc-kube:** add cgroupfs OOM watcher and diagnostics CLI ([#380](https://github.com/nekomeowww/rc/issues/380)) ([3434b5a](https://github.com/nekomeowww/rc/commit/3434b5a872cf35fe08a56a6dd4b8bd0dd84a366b))
* **rc-kube:** apply and build environments, and snapshot edit sessions ([#225](https://github.com/nekomeowww/rc/issues/225)) ([c1b5361](https://github.com/nekomeowww/rc/commit/c1b536141252051b172cd0bb74d6cfc617681940))
* **rc-kube:** track managed service lifecycle and restart status ([#379](https://github.com/nekomeowww/rc/issues/379)) ([4d84d5b](https://github.com/nekomeowww/rc/commit/4d84d5b98677abc7788e1c16f70191c77a36c9d0))
* **rc-kube:** write activation scripts and rc-env for per-shell environment switching ([#224](https://github.com/nekomeowww/rc/issues/224)) ([2404777](https://github.com/nekomeowww/rc/commit/24047771b0cd725b703dd867a24f6b3f7d5ca665))
* **rcctl,workspaces:** add runtime class and resource claim flags and support zero DRA GPU cores ([#524](https://github.com/nekomeowww/rc/issues/524)) ([981242c](https://github.com/nekomeowww/rc/commit/981242ca26712254756f9cfe8277cae76ef4aefb))
* **rcctl:** add --label, Workspace CPU and memory flags, and multi-Worktree mounts ([#236](https://github.com/nekomeowww/rc/issues/236)) ([c76233e](https://github.com/nekomeowww/rc/commit/c76233ec43abf005c8d97694f636f5c486a68f20))
* **rcctl:** add cp for files and directories in a running Workspace ([#73](https://github.com/nekomeowww/rc/issues/73)) ([cd0bb27](https://github.com/nekomeowww/rc/commit/cd0bb27828345a4fa4baf04ee73c18de27253b45))
* **rcctl:** add npm registry shortcut ([#24](https://github.com/nekomeowww/rc/issues/24)) ([0b4db26](https://github.com/nekomeowww/rc/commit/0b4db26715ab91b3e7e1e1696f42f8f4aa32a561))
* **rcctl:** create mountless workspaces without selectors ([#1](https://github.com/nekomeowww/rc/issues/1)) ([2389c8c](https://github.com/nekomeowww/rc/commit/2389c8cefaf9c7e0e3be741006f996737619fb7d))
* **rcctl:** improve resource output ([#13](https://github.com/nekomeowww/rc/issues/13)) ([e5129f5](https://github.com/nekomeowww/rc/commit/e5129f5531d7122422a6aea68c9aab6563cb6a03))
* **rcctl:** list processes from each running supervisor ([#70](https://github.com/nekomeowww/rc/issues/70)) ([e9f415e](https://github.com/nekomeowww/rc/commit/e9f415e1fa5f264319cd78fee755d4d7442fe0c2))
* **rcctl:** list, get, and show WorkspaceEnvironments; default create's StorageClass ([#231](https://github.com/nekomeowww/rc/issues/231)) ([08b5a9f](https://github.com/nekomeowww/rc/commit/08b5a9f5d3b68ea4aeb034c95b7ef048ef825ee9))
* **rcctl:** review and commit the files of edit sessions, build Environments from EnvSpecs, and create multi-environment Workspaces ([#227](https://github.com/nekomeowww/rc/issues/227)) ([9a6f60f](https://github.com/nekomeowww/rc/commit/9a6f60f10f7e98406f77818267861beebe277f51))
* **rcctl:** support GPU resource flags ([#2](https://github.com/nekomeowww/rc/issues/2)) ([8077fd4](https://github.com/nekomeowww/rc/commit/8077fd478d1cf8ed980a97a28b5eb945ac186d7b))
* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **rckube:** add enva stacking, env export, JSON output, and error hints ([#281](https://github.com/nekomeowww/rc/issues/281)) ([0fffa91](https://github.com/nekomeowww/rc/commit/0fffa91aa87c4f3813372adb030fcaf02566813c))
* **rckube:** record process history in the supervisor ([#69](https://github.com/nekomeowww/rc/issues/69)) ([57d7440](https://github.com/nekomeowww/rc/commit/57d7440717fb37afab66ca1cc328a2fecd933c20))
* **rckube:** replace rc-env shell function with enva CLI ([#279](https://github.com/nekomeowww/rc/issues/279)) ([f2ced7b](https://github.com/nekomeowww/rc/commit/f2ced7b7d178431148cf810425fdb8e46123b2ba))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34)) ([40475e3](https://github.com/nekomeowww/rc/commit/40475e36a883cf033e7a67f7ce27f756580d2b50))
* **repositories:** add explicit Repository sync ([#44](https://github.com/nekomeowww/rc/issues/44)) ([50f37df](https://github.com/nekomeowww/rc/commit/50f37dfcdc5e6979ee31c68c1d2ec8cc3055a61a))
* **repositories:** name failed submodules and add failurePolicy Continue ([#66](https://github.com/nekomeowww/rc/issues/66)) ([3cc21b8](https://github.com/nekomeowww/rc/commit/3cc21b81c385014b46d7d360563d07ceb67f13ce))
* run needy Actors and executor Workspaces from the manager ([#96](https://github.com/nekomeowww/rc/issues/96)) ([45f498d](https://github.com/nekomeowww/rc/commit/45f498df6b60906d2b29d5386e10b645513ec6fb))
* **runner:** include GitHub CLI ([#40](https://github.com/nekomeowww/rc/issues/40)) ([60dbf8c](https://github.com/nekomeowww/rc/commit/60dbf8cceeab1836abef19e879e8a32bcb5bc3a4))
* **runner:** include LobeHub CLI ([5456961](https://github.com/nekomeowww/rc/commit/5456961735ce15cc80db0d51417a25f915d3e3ec))
* **runner:** include Playwright Chromium dependencies ([17769f9](https://github.com/nekomeowww/rc/commit/17769f9d223086354d04886f650d3e6bb97bc0f5))
* **skills:** add rc workflow skills ([#21](https://github.com/nekomeowww/rc/issues/21)) ([29f0483](https://github.com/nekomeowww/rc/commit/29f0483f159a9c692e92a530d7d360334a35683e))
* support Windows repository and worktree mounts ([#33](https://github.com/nekomeowww/rc/issues/33)) ([f392f92](https://github.com/nekomeowww/rc/commit/f392f92e8d6d33df66730ba57438903108413c1c))
* **telemetry:** add OpenTelemetry SDK, traceparent, Echo v5, otelhttp, and otelgrpc integration ([#260](https://github.com/nekomeowww/rc/issues/260)) ([be76008](https://github.com/nekomeowww/rc/commit/be760083dbc2a5f2a3b661ba31985e58066fcd22))
* **tlsmux:** support pre-TLS plaintext SSH multiplexing on unified port ([#146](https://github.com/nekomeowww/rc/issues/146)) ([0a4157b](https://github.com/nekomeowww/rc/commit/0a4157b4a43cd268750400d774f0ce9f321fea09))
* **toolchains:** detect language toolchains ported from railpack and new-dockerfile ([#207](https://github.com/nekomeowww/rc/issues/207)) ([54a642a](https://github.com/nekomeowww/rc/commit/54a642a3679737d6473b6487aa2c037b002e06ef))
* **workspaces:** add Darwin runtime platform support ([#28](https://github.com/nekomeowww/rc/issues/28)) ([ca2c944](https://github.com/nekomeowww/rc/commit/ca2c94475add8a9b6aceb84f36afa4cc75eb80a7))
* **workspaces:** add DRA GPU reconciler, CNCF CDI DinD generator, and KWOK E2E ([#486](https://github.com/nekomeowww/rc/issues/486)) ([a9857a3](https://github.com/nekomeowww/rc/commit/a9857a3eed6c669a4e3f7af398025d0b373e9dd3))
* **workspaces:** add multi-environment Workspaces and EnvSpec-defined Environments to the API ([#222](https://github.com/nekomeowww/rc/issues/222)) ([9e173ec](https://github.com/nekomeowww/rc/commit/9e173ec8515ac52806c1dd9ac72e6f0af3d144eb))
* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** add PodLevelResources and WorkspaceWarmPool support ([#420](https://github.com/nekomeowww/rc/issues/420)) ([d0fa3b4](https://github.com/nekomeowww/rc/commit/d0fa3b4e85732b31a67cb24342c09c238908c2f6))
* **workspaces:** add the Actor resource ([#95](https://github.com/nekomeowww/rc/issues/95)) ([2ab117d](https://github.com/nekomeowww/rc/commit/2ab117d40f12504b31279e30f97344935fd67f59))
* **workspaces:** add Windows runtime platform support ([#18](https://github.com/nekomeowww/rc/issues/18)) ([75171af](https://github.com/nekomeowww/rc/commit/75171af6a774ba86546abbe48dd3f0b56a6e2ad3))
* **workspaces:** attach credentials during creation ([#5](https://github.com/nekomeowww/rc/issues/5)) ([f228d75](https://github.com/nekomeowww/rc/commit/f228d75635f70c408e048c9b1cbce0b7d6f48acb))
* **workspaces:** expose archive & runtime image/pull/env/resource options ([#390](https://github.com/nekomeowww/rc/issues/390)) ([df45314](https://github.com/nekomeowww/rc/commit/df453149d260c9bb7c86aab3b7e7ee9463ce265e))
* **workspaces:** hide the Kubernetes environment without a token ([#84](https://github.com/nekomeowww/rc/issues/84)) ([9605d5e](https://github.com/nekomeowww/rc/commit/9605d5ef3f693394d906894f2faae304df1de97a))
* **workspaces:** hot mount Linux Worktrees by default ([#46](https://github.com/nekomeowww/rc/issues/46)) ([dcc03d4](https://github.com/nekomeowww/rc/commit/dcc03d47edc75f0077e40d49c9e55870b44d50f3))
* **workspaces:** inject rc-kube from the controller ([#85](https://github.com/nekomeowww/rc/issues/85)) ([5f03fe9](https://github.com/nekomeowww/rc/commit/5f03fe90aaf48570e412d8e16d0cd42cd9cdf1ce))
* **workspaces:** let a Workspace serve as a needy executor ([#93](https://github.com/nekomeowww/rc/issues/93)) ([d1ad5c5](https://github.com/nekomeowww/rc/commit/d1ad5c5ee23aeb50d779b45e2a25f1299008f2ee))
* **workspaces:** mount LXCFS files into Linux runtime Pods ([#83](https://github.com/nekomeowww/rc/issues/83)) ([d830208](https://github.com/nekomeowww/rc/commit/d8302080c39e366858ecdd19ffbee9d3785c0a07))
* **workspaces:** mount several environments and activate them per shell ([#228](https://github.com/nekomeowww/rc/issues/228)) ([0664bb4](https://github.com/nekomeowww/rc/commit/0664bb431f4dcd90352e2bfad60a745a0b89e1b5))
* **workspaces:** move blank Workspaces to a changed image at the next start ([#87](https://github.com/nekomeowww/rc/issues/87)) ([ab870be](https://github.com/nekomeowww/rc/commit/ab870becf76dd194ce8f83d4b13b48b3dcf53424))
* **workspaces:** optional network integration for needy ([#97](https://github.com/nekomeowww/rc/issues/97)) ([1ce6190](https://github.com/nekomeowww/rc/commit/1ce619071a5811c188e65b474f7df3c518eac541))
* **workspaces:** persist needy daemon synced files and merge baselines on state PVC ([#143](https://github.com/nekomeowww/rc/issues/143)) ([987476f](https://github.com/nekomeowww/rc/commit/987476f74896565e6eabe85bb18231769d948684))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))
* **workspaces:** record WorkspaceEnvironment revisions, build them from spec.envSpec, and add the env-tools image ([#226](https://github.com/nekomeowww/rc/issues/226)) ([a133c1a](https://github.com/nekomeowww/rc/commit/a133c1a74ff2d0c6163d5f4d5715d8aee2a9c09e))
* **workspaces:** run a needy daemon for each namespace's executors ([#94](https://github.com/nekomeowww/rc/issues/94)) ([43b1878](https://github.com/nekomeowww/rc/commit/43b1878beabdbbc453e5a1deff6cb4f7caeecc15))
* **workspaces:** runtime activity, maxRunDuration, resident services, Pod metadata, and AdmissionRejected ([#78](https://github.com/nekomeowww/rc/issues/78)) ([d596d67](https://github.com/nekomeowww/rc/commit/d596d67aff7d36327665a56a1663c8841ef1cd07))
* **workspaces:** streamline generated workspace startup ([f57e197](https://github.com/nekomeowww/rc/commit/f57e1970f8d1617ebb37adf79b854bf4569620dc))
* **workspaces:** support Block-mode home PVC (virtio-blk) via podvolume & blockdev ([#385](https://github.com/nekomeowww/rc/issues/385)) ([235d9b1](https://github.com/nekomeowww/rc/commit/235d9b1acca018a41056b033be060495e7438ec0))
* **workspaces:** support detached credential processes ([d61a4ee](https://github.com/nekomeowww/rc/commit/d61a4ee66fc7c23588a59e04779f07d977ad1917))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))
* **workspaces:** watch RuntimeDefinition CRD, add Sysbox DinD and WarmPool parity ([#485](https://github.com/nekomeowww/rc/issues/485)) ([017ee71](https://github.com/nekomeowww/rc/commit/017ee71594c36414d16e22ef45e2089508ed16bb))
* **worktrees:** show age in kubectl output ([#15](https://github.com/nekomeowww/rc/issues/15)) ([b7fcc96](https://github.com/nekomeowww/rc/commit/b7fcc96304b2b1171630238080c6e7dbdbcfcfc7))


### Bug Fixes

* **archive:** bound Kopia metadata cache, disable file logs, and expose tmpfs/cache config ([#431](https://github.com/nekomeowww/rc/issues/431)) ([49461bb](https://github.com/nekomeowww/rc/commit/49461bbe6f0bbbef9a2fa3f7bd09934fe9a0012f))
* **ci:** use distinct concurrency groups in reusable image release workflows ([#157](https://github.com/nekomeowww/rc/issues/157)) ([7a9f8c8](https://github.com/nekomeowww/rc/commit/7a9f8c80453d6ed6635e6a643229ee5337073887))
* **cli:** allow owner to mount deferred Worktrees ([#42](https://github.com/nekomeowww/rc/issues/42)) ([c64b463](https://github.com/nekomeowww/rc/commit/c64b463d7397845196c0a05a629453715d2d7810))
* **controller:** preserve ready worktrees after job cleanup ([#39](https://github.com/nekomeowww/rc/issues/39)) ([9f64cc1](https://github.com/nekomeowww/rc/commit/9f64cc1a46f60b3bae8c905f2a4a54fc71e4119d))
* **controller:** prevent CreationTimestamp fallback in workspace start duration metrics ([#274](https://github.com/nekomeowww/rc/issues/274)) ([d02cdc2](https://github.com/nekomeowww/rc/commit/d02cdc29df65cfadccc68e7321c4a399d83ed228))
* **credentials:** preserve private projection permissions ([#4](https://github.com/nekomeowww/rc/issues/4)) ([92b7dc0](https://github.com/nekomeowww/rc/commit/92b7dc0c81209bb1a43234cf02f44db2101643ae))
* **deps:** migrate cel-go import path to cel.dev/cel-go v0.32.0 ([#405](https://github.com/nekomeowww/rc/issues/405)) ([f51119b](https://github.com/nekomeowww/rc/commit/f51119b921a7184a9f74f4eb061bd25d2336a1e0))
* **deps:** update aws-sdk-go-v2 monorepo ([#424](https://github.com/nekomeowww/rc/issues/424)) ([9f5380b](https://github.com/nekomeowww/rc/commit/9f5380b406bd71060bc621647059cc6a2c634904))
* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update deps.dev/util/semver digest to d305aa4 ([#359](https://github.com/nekomeowww/rc/issues/359)) ([5ad1871](https://github.com/nekomeowww/rc/commit/5ad1871f2bf12d86f34647f2dddc94f8f86025b4))
* **deps:** update github.com/tailscale/hujson digest to 8cf2fc3 ([#422](https://github.com/nekomeowww/rc/issues/422)) ([501dfc7](https://github.com/nekomeowww/rc/commit/501dfc73a11a077f23ca4342ee93751a6c3be6d5))
* **deps:** update go patch dependencies ([#355](https://github.com/nekomeowww/rc/issues/355)) ([d9a8492](https://github.com/nekomeowww/rc/commit/d9a84927d2f038688a9b023b2a8c05ea237b044f))
* **deps:** update go patch dependencies ([#392](https://github.com/nekomeowww/rc/issues/392)) ([7b8fd8f](https://github.com/nekomeowww/rc/commit/7b8fd8f0f0deffe32b27af14d1f4e97e729fd507))
* **deps:** update go patch dependencies ([#467](https://github.com/nekomeowww/rc/issues/467)) ([89e590c](https://github.com/nekomeowww/rc/commit/89e590c3699cc29520fd9e9ad62e18cfb6a442a0))
* **deps:** update go patch dependencies ([#508](https://github.com/nekomeowww/rc/issues/508)) ([972aa25](https://github.com/nekomeowww/rc/commit/972aa257da2af68c98b7b41995a137d65f83532d))
* **deps:** update golang.org/x dependencies ([#356](https://github.com/nekomeowww/rc/issues/356)) ([0bd19c1](https://github.com/nekomeowww/rc/commit/0bd19c132eb8e2a8f297360e9d7c55754f89fc01))
* **deps:** update grpc and protobuf dependencies ([#357](https://github.com/nekomeowww/rc/issues/357)) ([7fac8a7](https://github.com/nekomeowww/rc/commit/7fac8a772b749e8c9f19e78ef98046044527855e))
* **deps:** update k8s.io/utils digest to 0fdc4ec ([#373](https://github.com/nekomeowww/rc/issues/373)) ([c3cb36d](https://github.com/nekomeowww/rc/commit/c3cb36d92e5cc71a8360bbd22354127a3670a0f5))
* **deps:** update k8s.io/utils digest to 229abab ([#262](https://github.com/nekomeowww/rc/issues/262)) ([fd3a503](https://github.com/nekomeowww/rc/commit/fd3a503cd78264586a5c25e5796dc48ac0eb89f4))
* **deps:** update kubernetes dependencies to v0.38.0 ([#509](https://github.com/nekomeowww/rc/issues/509)) ([068eb7f](https://github.com/nekomeowww/rc/commit/068eb7ff398a1a9d7a0e42cfca3033a0c6c180ed))
* **deps:** update module cel.dev/cel-go to v0.33.4 ([#409](https://github.com/nekomeowww/rc/issues/409)) ([75a1a84](https://github.com/nekomeowww/rc/commit/75a1a84a40199927252b18cd2386d4fca584014b))
* **deps:** update module github.com/aws/aws-sdk-go-v2 to v1.51.0 ([#454](https://github.com/nekomeowww/rc/issues/454)) ([344afc7](https://github.com/nekomeowww/rc/commit/344afc79710136fff70a2d87278566c4ef288d08))
* **deps:** update module github.com/aws/aws-sdk-go-v2/service/s3 to v1.119.0 ([#428](https://github.com/nekomeowww/rc/issues/428)) ([5b2ca39](https://github.com/nekomeowww/rc/commit/5b2ca394cbe69bb954778e1dd96019c13fe5b215))
* **deps:** update module github.com/docker/cli to v29.10.1+incompatible ([#230](https://github.com/nekomeowww/rc/issues/230)) ([e6e7dfa](https://github.com/nekomeowww/rc/commit/e6e7dfa66d6ce82b8b75f638274cc7aa1a3e9b5d))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.4 ([#154](https://github.com/nekomeowww/rc/issues/154)) ([274b431](https://github.com/nekomeowww/rc/commit/274b431ff7067c26cb2e9d5568dd0c24961931d0))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update module github.com/labstack/echo/v5 to v5.5.0 ([#413](https://github.com/nekomeowww/rc/issues/413)) ([b5f9b2b](https://github.com/nekomeowww/rc/commit/b5f9b2b791203eee2ebefe5886ad7842df98a1a8))
* **deps:** update module github.com/moby/sys/mountinfo to v0.8.0 ([#358](https://github.com/nekomeowww/rc/issues/358)) ([80349e5](https://github.com/nekomeowww/rc/commit/80349e5989bf4fee188d1d0268332090ba139ac1))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.35.0 ([#158](https://github.com/nekomeowww/rc/issues/158)) ([d95f3b9](https://github.com/nekomeowww/rc/commit/d95f3b9143f6bb6000b4e24a4cc919b92d4fb890))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.37.0 ([#414](https://github.com/nekomeowww/rc/issues/414)) ([c659b99](https://github.com/nekomeowww/rc/commit/c659b9967cd593a1814b76c0e70ef4909c0ba525))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.38.0 ([#455](https://github.com/nekomeowww/rc/issues/455)) ([c82f8ea](https://github.com/nekomeowww/rc/commit/c82f8ea2b9d5e762f45483ce1c6c381f44def4de))
* **deps:** update module github.com/onsi/gomega to v1.46.0 ([#510](https://github.com/nekomeowww/rc/issues/510)) ([4d898d9](https://github.com/nekomeowww/rc/commit/4d898d978dd284e76f78016e40fb85df72024c57))
* **deps:** update module github.com/spiffe/go-spiffe/v2 to v2.11.0 ([#456](https://github.com/nekomeowww/rc/issues/456)) ([9613d4c](https://github.com/nekomeowww/rc/commit/9613d4cdcdc99635eaedc47da3e8b3a815a60534))
* **deps:** update module golang.org/x/crypto to v0.59.0 ([#127](https://github.com/nekomeowww/rc/issues/127)) ([b3e558e](https://github.com/nekomeowww/rc/commit/b3e558e0cf97a1039f54ad0ac271575b134dbf33))
* **deps:** update module golang.org/x/crypto to v0.60.0 ([#242](https://github.com/nekomeowww/rc/issues/242)) ([6a4e49f](https://github.com/nekomeowww/rc/commit/6a4e49f0e89e736b7a55a41bdd25ad3666d6007a))
* **deps:** update module golang.org/x/crypto to v0.62.0 ([#457](https://github.com/nekomeowww/rc/issues/457)) ([a8637a3](https://github.com/nekomeowww/rc/commit/a8637a3a4c99e5d88d253f74845c5b6d9c4eb080))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **deps:** update opentelemetry-go monorepo to v1.48.0 ([#265](https://github.com/nekomeowww/rc/issues/265)) ([de172b7](https://github.com/nekomeowww/rc/commit/de172b7971074efa407f4fe185e3a44d8636671e))
* **deps:** update opentelemetry-go-contrib monorepo to v0.73.0 ([#266](https://github.com/nekomeowww/rc/issues/266)) ([606a9d1](https://github.com/nekomeowww/rc/commit/606a9d18115d5c315925b57cc53a396bf9b64944))
* **devices:** wire DRA GPU templates, rc-kube injection, PVC recreate guard, x86sim CLI, and OTel metrics ([#519](https://github.com/nekomeowww/rc/issues/519)) ([60c6a73](https://github.com/nekomeowww/rc/commit/60c6a73935b19d562c9f0acb3397060b23945362))
* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))
* **docker:** install pinned gh .deb from GitHub Releases instead of rolling APT repo ([#360](https://github.com/nekomeowww/rc/issues/360)) ([583e15a](https://github.com/nekomeowww/rc/commit/583e15a1c16b63b272755bb640d7d16e32e0d806))
* **enva:** avoid ETXTBSY flake in install tests ([#256](https://github.com/nekomeowww/rc/issues/256)) ([bf98c35](https://github.com/nekomeowww/rc/commit/bf98c35f06b5dbc2aadc7c7063fa7e943d99601f))
* **enva:** detect what the benchmark repositories declare ([#235](https://github.com/nekomeowww/rc/issues/235)) ([0526100](https://github.com/nekomeowww/rc/commit/0526100e3ac20e44aec5d62df8167ad88beec80a))
* **enva:** restore benchmark fixtures and keep Renovate out of testdata ([#249](https://github.com/nekomeowww/rc/issues/249)) ([2eadf6f](https://github.com/nekomeowww/rc/commit/2eadf6fd06432e7dffaef02657d318d71bf2af28))
* **exec:** pipe stdin to end of file and never lose or repeat output ([#74](https://github.com/nekomeowww/rc/issues/74)) ([734b9fc](https://github.com/nekomeowww/rc/commit/734b9fcca547a75743a196786700fb09de919264))
* **gateway,helm:** support --spiffe-credential-dir for PodCertificate mode ([#513](https://github.com/nekomeowww/rc/issues/513)) ([9cff162](https://github.com/nekomeowww/rc/commit/9cff162bff08e986f4396f138c5f0cfe29552dc9))
* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))
* **helm:** register HTTP chart repositories before dependency build ([#502](https://github.com/nekomeowww/rc/issues/502)) ([9fca7d0](https://github.com/nekomeowww/rc/commit/9fca7d034006c0bf43e35726518049cd53897de0))
* **images:** allow images/packages/** in .dockerignore ([#290](https://github.com/nekomeowww/rc/issues/290)) ([c9152da](https://github.com/nekomeowww/rc/commit/c9152dad9a28e75121bd5cf7b083dbcf5bfabb72))
* **images:** correct Python 3.14.10 Windows installer SHA-256 ([2f4811a](https://github.com/nekomeowww/rc/commit/2f4811a30450873aec6c5c45094293ff7b3f48e2))
* **images:** decode byte[] responses when reading upstream SHA-256 lists on Windows ([56a4c2a](https://github.com/nekomeowww/rc/commit/56a4c2ae51c6203f1b944026f8ef3ccd212896f3))
* **images:** harden Windows runtime and local caches ([#32](https://github.com/nekomeowww/rc/issues/32)) ([e112eb0](https://github.com/nekomeowww/rc/commit/e112eb0af250881bd249576b53cf4ae2c68c7866))
* **images:** make Windows runner build compatible with LTSC 2025 ([cfeb0ac](https://github.com/nekomeowww/rc/commit/cfeb0ac0cd45ee9df934a2d25cb7f61b1105fe47))
* **images:** ship sftp-server in the Linux runner images ([#99](https://github.com/nekomeowww/rc/issues/99)) ([08351ab](https://github.com/nekomeowww/rc/commit/08351ab2532ba4eb83751116e2ffed07870f0fbb))
* **metrics:** avoid recording stale Ready=False LastTransitionTime as suspend duration ([#435](https://github.com/nekomeowww/rc/issues/435)) ([faeadcc](https://github.com/nekomeowww/rc/commit/faeadcc3008d71d345d13af15e1b1fe24e916af6))
* **needy:** unify manager config snapshot and add Actor-to-Executor wake lease ([#479](https://github.com/nekomeowww/rc/issues/479)) ([a050065](https://github.com/nekomeowww/rc/commit/a0500650532e8f4a7b9f7768deb7e37f695e03cf))
* **paths:** eliminate cross-OS path traversal and slash/filepath confusion with fspath ([#257](https://github.com/nekomeowww/rc/issues/257)) ([699011b](https://github.com/nekomeowww/rc/commit/699011b6bde0453fbea6de0d0aef3aba6478a9e2))
* persist Codex pnpm store outside worktrees ([#12](https://github.com/nekomeowww/rc/issues/12)) ([d794ed3](https://github.com/nekomeowww/rc/commit/d794ed3be93839763accff07d35c3b3f893f373c))
* **platform:** pre-create home mount parent dirs as runner user ([#362](https://github.com/nekomeowww/rc/issues/362)) ([a117a84](https://github.com/nekomeowww/rc/commit/a117a8427d024f36452891c1348abfdd58d1dae1))
* raise execution history limit to 15000 ([#56](https://github.com/nekomeowww/rc/issues/56)) ([9acf0fd](https://github.com/nekomeowww/rc/commit/9acf0fd3465e77917df486b47f14d9ef489a8d0f))
* **rc-kube:** treat missing activation.json as empty in enva ([#520](https://github.com/nekomeowww/rc/issues/520)) ([849a59f](https://github.com/nekomeowww/rc/commit/849a59f9a1a4a5f06b1a6e1b1813bb3c8c23471b))
* **rc-kube:** use absolute paths in TestSessionIgnore on Windows ([#252](https://github.com/nekomeowww/rc/issues/252)) ([2b7e07e](https://github.com/nekomeowww/rc/commit/2b7e07e42761ce9ab90411d6740b20f9bfdf7e5a))
* **rcctl:** make terminal resize portable ([9b64a93](https://github.com/nekomeowww/rc/commit/9b64a935e58f49344a0d0b4fb41156aaa967939f))
* **rcctl:** retry Workspace mount updates that conflict with other writers ([#243](https://github.com/nekomeowww/rc/issues/243)) ([a1fb5a0](https://github.com/nekomeowww/rc/commit/a1fb5a021d4b82d76a948faa16be1a931f21e4b5))
* **rcctl:** support workspace mount access modes ([#23](https://github.com/nekomeowww/rc/issues/23)) ([b3b544b](https://github.com/nekomeowww/rc/commit/b3b544b3a9c9058fef22b87e632e97541581a3fe))
* **rcctl:** treat DockerVolumeProvisioning and Restoring as transient readiness reasons ([#443](https://github.com/nekomeowww/rc/issues/443)) ([e1a79ef](https://github.com/nekomeowww/rc/commit/e1a79ef42b4044da162b92f26baead1ecdc1a261))
* **rckube,datad:** eliminate shutdown and PTY resize races ([#136](https://github.com/nekomeowww/rc/issues/136)) ([37aab0f](https://github.com/nekomeowww/rc/commit/37aab0f97bdc9243409934b3b3a0c9ecdb64574d))
* **rckube,datad:** prevent Data Plane backpressure byte drops and bound heap log retention ([#448](https://github.com/nekomeowww/rc/issues/448)) ([e13547a](https://github.com/nekomeowww/rc/commit/e13547a384f2bdf2f7decd6cf021814abff962a2))
* **rckube:** handle Windows SSH and process startup failures ([#20](https://github.com/nekomeowww/rc/issues/20)) ([4dda1cd](https://github.com/nekomeowww/rc/commit/4dda1cde199b9d26783a7bcf77ce4bfcb27abca5))
* **rckube:** keep lossless attach output when the reader is slow at exit ([#86](https://github.com/nekomeowww/rc/issues/86)) ([42b8b8f](https://github.com/nekomeowww/rc/commit/42b8b8f4e62300c0054cdb3cc0f9a07b4709cb35))
* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))
* recover terminal workspace runtimes ([#52](https://github.com/nekomeowww/rc/issues/52)) ([36beda4](https://github.com/nekomeowww/rc/commit/36beda43e7a373ab44645844a07d2697bc526101))
* **release:** avoid Windows quoting and cache export failures ([71a6136](https://github.com/nekomeowww/rc/commit/71a6136135ce3b47ad79df703b2e2c3ab9f93886))
* **release:** link controller image to repository ([db789ff](https://github.com/nekomeowww/rc/commit/db789ff28d798df942622ec63fe246c524dbdefd))
* **release:** publish Wayland runner image ([#8](https://github.com/nekomeowww/rc/issues/8)) ([ef2565c](https://github.com/nekomeowww/rc/commit/ef2565ca427f3d1a7a54cc3f9ff6fa5fcc73a36e))
* **repositories:** fail Worktrees and RepositoryExecs fast on a failed Repository ([#65](https://github.com/nekomeowww/rc/issues/65)) ([2e3e700](https://github.com/nekomeowww/rc/commit/2e3e700a904c8e47210bab4fd2d475d0ee91a1f1))
* **repositories:** fetch only the parent before updating submodules ([#77](https://github.com/nekomeowww/rc/issues/77)) ([304aea3](https://github.com/nekomeowww/rc/commit/304aea387d94702ab0169de130c7f68042c59927))
* **repositories:** grow the filesystem of a Worktree cloned larger than its Repository ([#244](https://github.com/nekomeowww/rc/issues/244)) ([5abc0ce](https://github.com/nekomeowww/rc/commit/5abc0ce5191715550d848156f6601b80f14bb0aa))
* **repositories:** retry transient clone failures and recover from failed or recreated Repositories ([#237](https://github.com/nekomeowww/rc/issues/237)) ([c42c4da](https://github.com/nekomeowww/rc/commit/c42c4da8b0b5a94069a74f5ee7277d9c2b21c92f))
* **runner-wayland:** patch xdpw SHM capture ([#9](https://github.com/nekomeowww/rc/issues/9)) ([757d441](https://github.com/nekomeowww/rc/commit/757d44162fbe07aeb0ba20e6650a7ba1d3d916b0))
* **runner-wayland:** scan readable DRM render nodes and honor WLR_RENDERER ([#482](https://github.com/nekomeowww/rc/issues/482)) ([39606e3](https://github.com/nekomeowww/rc/commit/39606e35270f8730fc4b66c1394a4d3291e2fe2f))
* **runtime:** format block-mode docker storage in rc-kube initContainer ([#521](https://github.com/nekomeowww/rc/issues/521)) ([2d97e2f](https://github.com/nekomeowww/rc/commit/2d97e2f430ed96791aff6c2a28b4e5e04e3291ff))
* **runtime:** reap orphan descendants when serving as PID 1 ([#43](https://github.com/nekomeowww/rc/issues/43)) ([bd95318](https://github.com/nekomeowww/rc/commit/bd953183a7f1b355b7460e55bfadd9a62aa3921b))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
* **telemetry:** default service.instance.id to uuid.NewString() ([#277](https://github.com/nekomeowww/rc/issues/277)) ([849f8f4](https://github.com/nekomeowww/rc/commit/849f8f4de236eb88dfd159272d737e0e2766a84e))
* **tests:** satisfy workspace credential lint ([#6](https://github.com/nekomeowww/rc/issues/6)) ([6e520f5](https://github.com/nekomeowww/rc/commit/6e520f557236d02d4a01e687045ce7ba4d53e0d8))
* **tlsmux:** fast-path h2 and http/1.1 ALPN to raw tls.Conn for HTTP/2 support ([#147](https://github.com/nekomeowww/rc/issues/147)) ([19bfe90](https://github.com/nekomeowww/rc/commit/19bfe9044fc3414499c1cd2eafd90d1aebe59493))
* **warmpool:** apply manager config rollouts and support Block home PVCs ([#450](https://github.com/nekomeowww/rc/issues/450)) ([501793a](https://github.com/nekomeowww/rc/commit/501793a9fb6b6bdf5390a2a8cbb3e8ddfb6383f9))
* **workspaces,datad:** widen start timeout to 1h and track in-flight dataplane activity ([#383](https://github.com/nekomeowww/rc/issues/383)) ([7ac0887](https://github.com/nekomeowww/rc/commit/7ac0887d8ac7af8b89000ced5faedf6c877c4ed7))
* **workspaces,rcplatform,enva:** fix env convergence, Windows env merge, and shell quoting ([#267](https://github.com/nekomeowww/rc/issues/267)) ([df47065](https://github.com/nekomeowww/rc/commit/df470656b9b46fff683568475133f22568926936))
* **workspaces:** auto-fallback default storage volumeMode to RuntimeDefinition capabilities ([#522](https://github.com/nekomeowww/rc/issues/522)) ([4ef14c5](https://github.com/nekomeowww/rc/commit/4ef14c5d53e4b97b336be3f17ac31ef491b17379))
* **workspaces:** back off repeated hot Worktree mount helper exits ([#462](https://github.com/nekomeowww/rc/issues/462)) ([6c9d7ef](https://github.com/nekomeowww/rc/commit/6c9d7ef3b17bb7fe9bf03287cfba24d8c6f26ef0))
* **workspaces:** delete exec environment Secrets after start and exclude CLAUDE_CODE_* ([#64](https://github.com/nekomeowww/rc/issues/64)) ([466b324](https://github.com/nekomeowww/rc/commit/466b32463ee3715895c923905b5a71e88268544c))
* **workspaces:** do not count a cold start as idle time ([#81](https://github.com/nekomeowww/rc/issues/81)) ([edeab99](https://github.com/nekomeowww/rc/commit/edeab997acd861aa68aaef6c6f77e5796ce6b9e3))
* **workspaces:** harden start metrics, archive recovery, and unschedulable archive toleration ([#384](https://github.com/nekomeowww/rc/issues/384)) ([ea094b5](https://github.com/nekomeowww/rc/commit/ea094b59a4eb996d26e9169c83c1f7630acf4696))
* **workspaces:** include darwin in unsupported OS message and refresh Windows worker docs ([#60](https://github.com/nekomeowww/rc/issues/60)) ([bf0e847](https://github.com/nekomeowww/rc/commit/bf0e8479355e57578e950eb05ea148370576b0a7))
* **workspaces:** keep helper Pod PVC volumes RW to avoid XFS RO race ([#364](https://github.com/nekomeowww/rc/issues/364)) ([66eec0a](https://github.com/nekomeowww/rc/commit/66eec0adaffb6ee85ac9d461a805f3b49d2055c0))
* **workspaces:** list a Workspace's executions through the target index ([#58](https://github.com/nekomeowww/rc/issues/58)) ([c7dd84e](https://github.com/nekomeowww/rc/commit/c7dd84ea8bb8f7a923a725b8390282ce60eff1ac))
* **workspaces:** make archive STS sessionDuration configurable and auto-refresh expiring restore creds ([#411](https://github.com/nekomeowww/rc/issues/411)) ([975c035](https://github.com/nekomeowww/rc/commit/975c0353e98714fad0dc3a10533f77eb7bec2cc2))
* **workspaces:** map GPU requests to the controller's resource names and report unschedulable runtimes ([#245](https://github.com/nekomeowww/rc/issues/245)) ([10ca913](https://github.com/nekomeowww/rc/commit/10ca91330597b37f52eaef505a725e0fcc3fdd4b))
* **workspaces:** preserve Get NotFound error when creating Data Plane Secrets ([#103](https://github.com/nekomeowww/rc/issues/103)) ([4855c66](https://github.com/nekomeowww/rc/commit/4855c6677f9ce327b10c90212df59832aa18e33c))
* **workspaces:** remount hot Worktrees whose helper Pod exited ([#247](https://github.com/nekomeowww/rc/issues/247)) ([edd0f75](https://github.com/nekomeowww/rc/commit/edd0f7550a1ae7fc70cb57f2b2650b6cba3231bc))
* **workspaces:** replace Kata runtime Pods instead of in-place resize ([#408](https://github.com/nekomeowww/rc/issues/408)) ([8294cf5](https://github.com/nekomeowww/rc/commit/8294cf515ffa874b57b9cad77a106341a0d92df0))
* **workspaces:** report the generation a Workspace reconcile read ([#238](https://github.com/nekomeowww/rc/issues/238)) ([61dddeb](https://github.com/nekomeowww/rc/commit/61dddebd5fb395cdbae65971a83bed2ed93fcae2))
* **workspaces:** report WaitForFirstConsumer home storage instead of hanging ([#68](https://github.com/nekomeowww/rc/issues/68)) ([dbd90ff](https://github.com/nekomeowww/rc/commit/dbd90ffa8822c81d4a66b42f2ba541dbae692dd7))
* **workspaces:** require explicit temporary runs ([#16](https://github.com/nekomeowww/rc/issues/16)) ([7d16a48](https://github.com/nekomeowww/rc/commit/7d16a480cbbe421164cc182db741baabc8c9ea17))
* **workspaces:** respect home PVC storage class when claiming warm pool pods ([#469](https://github.com/nekomeowww/rc/issues/469)) ([9170707](https://github.com/nekomeowww/rc/commit/917070776cab2434b5ac8d8be5883b3fd788ea59))
* **workspaces:** skip S3 archive on unbound PVCs and stop counting transient Unschedulable as start failure ([#344](https://github.com/nekomeowww/rc/issues/344)) ([c0b20a1](https://github.com/nekomeowww/rc/commit/c0b20a171d2603785fb0a1cc1a3b3ef1f98400f8))
* **workspaces:** skip S3 archive when suspending in Restoring state ([#371](https://github.com/nekomeowww/rc/issues/371)) ([e6bf279](https://github.com/nekomeowww/rc/commit/e6bf27928ac2259f847884fae293a40513b075dc))
* **workspaces:** treat an unanswered activity query as activity, not idleness ([#393](https://github.com/nekomeowww/rc/issues/393)) ([a376d48](https://github.com/nekomeowww/rc/commit/a376d4816879b11264db9be79be53fafabdc056d))
* **worktrees:** restore missing fi in checkout script ([#447](https://github.com/nekomeowww/rc/issues/447)) ([63b9750](https://github.com/nekomeowww/rc/commit/63b9750c4f76fce4c70c3768e75ed8a4bdfaa7cc))


### Performance Improvements

* **docker,workspaces:** cut first-docker boot to ~2.2s and warm wake by ~4-5s ([#347](https://github.com/nekomeowww/rc/issues/347)) ([f32fd4a](https://github.com/nekomeowww/rc/commit/f32fd4aefe1df78c2cb1650116d4e271acdd10ce))
* **exec:** return as soon as the process exits and stop serializing reconciles ([#75](https://github.com/nekomeowww/rc/issues/75)) ([53e355f](https://github.com/nekomeowww/rc/commit/53e355faa7a2b1573af3f5493747a605cb74f7ae))
* **platform:** use Kubernetes ImageVolume for rc-kube binary injection ([#459](https://github.com/nekomeowww/rc/issues/459)) ([0e9d0fe](https://github.com/nekomeowww/rc/commit/0e9d0feebe5c95155334abe9adca24f0c9002142))
* **pods:** disable service links on archive helpers and set OnRootMismatch on needy ([#449](https://github.com/nekomeowww/rc/issues/449)) ([150daa9](https://github.com/nekomeowww/rc/commit/150daa9a74b41b80f20a78320cc4f8be066c1ead))
* **rcctl:** share one connection and skip API discovery ([#79](https://github.com/nekomeowww/rc/issues/79)) ([a35c626](https://github.com/nekomeowww/rc/commit/a35c626124f832a4b40c7635d4dd764fe20ca73e))
* **workspaces:** add progressive ext4-block archive and restore format ([#419](https://github.com/nekomeowww/rc/issues/419)) ([a6a779e](https://github.com/nekomeowww/rc/commit/a6a779e000611d06fe7de04f64a539f8d9d3e344))
* **workspaces:** eliminate warm-wake exec probes, lazy DinD startup gating, and blockdev forks ([#418](https://github.com/nekomeowww/rc/issues/418)) ([5841cbb](https://github.com/nekomeowww/rc/commit/5841cbbeecd9af8166c4e746a19d6702d33ac779))
* **workspaces:** kopia tmpfs/cache tuning and progressive standalone runc restore Job ([#416](https://github.com/nekomeowww/rc/issues/416)) ([78bdd43](https://github.com/nekomeowww/rc/commit/78bdd43ce9b0489f007f9d9e29eeabaea6955c29))
* **workspaces:** optimize warm-wake and DinD startup latency ([#417](https://github.com/nekomeowww/rc/issues/417)) ([43128a9](https://github.com/nekomeowww/rc/commit/43128a97dc4db363d382a96883cffd048f7ba1ad))
* **worktrees:** initialize checkouts in cloned roots ([#45](https://github.com/nekomeowww/rc/issues/45)) ([691d40a](https://github.com/nekomeowww/rc/commit/691d40afcd93e2e8299e4cfa1810c49ac4ed4666))


### Code Refactoring

* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57)) ([b69d714](https://github.com/nekomeowww/rc/commit/b69d714e641de24d0c1ebf1c341525a4b00859be))

## [0.57.0](https://github.com/nekomeowww/rc/compare/v0.56.0...v0.57.0) (2026-12-18)


### Features

* **config:** resolve Workspace and Environment settings once per reconcile ([#527](https://github.com/nekomeowww/rc/issues/527)) ([a0023ce](https://github.com/nekomeowww/rc/commit/a0023ce53d23c6267f59af4ba9d30add4e26f2bd))
* **rcctl,workspaces:** add runtime class and resource claim flags and support zero DRA GPU cores ([#524](https://github.com/nekomeowww/rc/issues/524)) ([981242c](https://github.com/nekomeowww/rc/commit/981242ca26712254756f9cfe8277cae76ef4aefb))


### Bug Fixes

* **devices:** wire DRA GPU templates, rc-kube injection, PVC recreate guard, x86sim CLI, and OTel metrics ([#519](https://github.com/nekomeowww/rc/issues/519)) ([60c6a73](https://github.com/nekomeowww/rc/commit/60c6a73935b19d562c9f0acb3397060b23945362))
* **rc-kube:** treat missing activation.json as empty in enva ([#520](https://github.com/nekomeowww/rc/issues/520)) ([849a59f](https://github.com/nekomeowww/rc/commit/849a59f9a1a4a5f06b1a6e1b1813bb3c8c23471b))
* **runtime:** format block-mode docker storage in rc-kube initContainer ([#521](https://github.com/nekomeowww/rc/issues/521)) ([2d97e2f](https://github.com/nekomeowww/rc/commit/2d97e2f430ed96791aff6c2a28b4e5e04e3291ff))
* **workspaces:** auto-fallback default storage volumeMode to RuntimeDefinition capabilities ([#522](https://github.com/nekomeowww/rc/issues/522)) ([4ef14c5](https://github.com/nekomeowww/rc/commit/4ef14c5d53e4b97b336be3f17ac31ef491b17379))

## [0.56.0](https://github.com/nekomeowww/rc/compare/v0.55.0...v0.56.0) (2026-12-17)


### Features

* **api:** add RuntimeDefinition CRD, Workspace DRA GPU fields, and RBAC ([#494](https://github.com/nekomeowww/rc/issues/494)) ([465acf8](https://github.com/nekomeowww/rc/commit/465acf8636cb9b86dbb7f882e21df542cb9e836a))
* **apis,devicedef:** add pkg/k8s/devicedef and DeviceDefinition, Device, DeviceWarmPool CRDs ([#490](https://github.com/nekomeowww/rc/issues/490)) ([ed54723](https://github.com/nekomeowww/rc/commit/ed547234994affda28ecb33bb48d3126e0507c4b))
* **apis:** add datad device v1alpha1 lifecycle and hardware protobufs and Go SDK ([#496](https://github.com/nekomeowww/rc/issues/496)) ([989e953](https://github.com/nekomeowww/rc/commit/989e953aa9749e7c8f45207e23a6d84058f17226))
* **controllers:** add DeviceDefinition, Device, and DeviceWarmPool controllers and RBAC ([#498](https://github.com/nekomeowww/rc/issues/498)) ([834053f](https://github.com/nekomeowww/rc/commit/834053ffcc75b0e3c23cd57cbe4eb8d508a9b709))
* **devices:** add rc-kube lifecycle/hardware gRPC server and rcctl devices CLI ([#499](https://github.com/nekomeowww/rc/issues/499)) ([49e6d2b](https://github.com/nekomeowww/rc/commit/49e6d2b1938c759121013983fdada4bf46b9405d))
* **k8s:** add runtimedef and resourceclaim packages and preserve podresize claims ([#483](https://github.com/nekomeowww/rc/issues/483)) ([297102c](https://github.com/nekomeowww/rc/commit/297102c90d81f5ddecf30a796a5c66c0a1f0ad65))
* **workspaces:** add DRA GPU reconciler, CNCF CDI DinD generator, and KWOK E2E ([#486](https://github.com/nekomeowww/rc/issues/486)) ([a9857a3](https://github.com/nekomeowww/rc/commit/a9857a3eed6c669a4e3f7af398025d0b373e9dd3))
* **workspaces:** watch RuntimeDefinition CRD, add Sysbox DinD and WarmPool parity ([#485](https://github.com/nekomeowww/rc/issues/485)) ([017ee71](https://github.com/nekomeowww/rc/commit/017ee71594c36414d16e22ef45e2089508ed16bb))


### Bug Fixes

* **deps:** update go patch dependencies ([#508](https://github.com/nekomeowww/rc/issues/508)) ([972aa25](https://github.com/nekomeowww/rc/commit/972aa257da2af68c98b7b41995a137d65f83532d))
* **deps:** update kubernetes dependencies to v0.38.0 ([#509](https://github.com/nekomeowww/rc/issues/509)) ([068eb7f](https://github.com/nekomeowww/rc/commit/068eb7ff398a1a9d7a0e42cfca3033a0c6c180ed))
* **deps:** update module github.com/onsi/gomega to v1.46.0 ([#510](https://github.com/nekomeowww/rc/issues/510)) ([4d898d9](https://github.com/nekomeowww/rc/commit/4d898d978dd284e76f78016e40fb85df72024c57))
* **helm:** register HTTP chart repositories before dependency build ([#502](https://github.com/nekomeowww/rc/issues/502)) ([9fca7d0](https://github.com/nekomeowww/rc/commit/9fca7d034006c0bf43e35726518049cd53897de0))

## [0.55.0](https://github.com/nekomeowww/rc/compare/v0.54.0...v0.55.0) (2026-12-17)


### Features

* **helm:** add optional community subcharts for NFD, Kata, SPIRE, and CSI ([#476](https://github.com/nekomeowww/rc/issues/476)) ([1b622e3](https://github.com/nekomeowww/rc/commit/1b622e31320452919acbefeee0ef9ccfc0a7d0d0))


### Bug Fixes

* **needy:** unify manager config snapshot and add Actor-to-Executor wake lease ([#479](https://github.com/nekomeowww/rc/issues/479)) ([a050065](https://github.com/nekomeowww/rc/commit/a0500650532e8f4a7b9f7768deb7e37f695e03cf))
* **runner-wayland:** scan readable DRM render nodes and honor WLR_RENDERER ([#482](https://github.com/nekomeowww/rc/issues/482)) ([39606e3](https://github.com/nekomeowww/rc/commit/39606e35270f8730fc4b66c1394a4d3291e2fe2f))
* **workspaces:** back off repeated hot Worktree mount helper exits ([#462](https://github.com/nekomeowww/rc/issues/462)) ([6c9d7ef](https://github.com/nekomeowww/rc/commit/6c9d7ef3b17bb7fe9bf03287cfba24d8c6f26ef0))
* **workspaces:** respect home PVC storage class when claiming warm pool pods ([#469](https://github.com/nekomeowww/rc/issues/469)) ([9170707](https://github.com/nekomeowww/rc/commit/917070776cab2434b5ac8d8be5883b3fd788ea59))
* **workspaces:** treat an unanswered activity query as activity, not idleness ([#393](https://github.com/nekomeowww/rc/issues/393)) ([a376d48](https://github.com/nekomeowww/rc/commit/a376d4816879b11264db9be79be53fafabdc056d))

## [0.54.0](https://github.com/nekomeowww/rc/compare/v0.53.0...v0.54.0) (2026-12-16)


### ⚠ BREAKING CHANGES

* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71))
* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34))

### Features

* add doctor and safe prune commands ([#55](https://github.com/nekomeowww/rc/issues/55)) ([7444575](https://github.com/nekomeowww/rc/commit/74445755434df4406a9d76a0e890f03199cfdfd5))
* add JavaScript tooling to Codex image ([#11](https://github.com/nekomeowww/rc/issues/11)) ([dabce92](https://github.com/nekomeowww/rc/commit/dabce925e2da4fffd5ed46b0150d13cd82844e1f))
* add persistent agent workspaces ([68e3d23](https://github.com/nekomeowww/rc/commit/68e3d23025c4732d7d809ed6d88e098d51775f36))
* add workspace execution retention and transcript cleanup ([#54](https://github.com/nekomeowww/rc/issues/54)) ([12b11f2](https://github.com/nekomeowww/rc/commit/12b11f2995765f12aaebd079737aaa937c34e62e))
* add workspace lifecycle retention ([#53](https://github.com/nekomeowww/rc/issues/53)) ([bcc37b3](https://github.com/nekomeowww/rc/commit/bcc37b356757d56509f4cf324ae1faa6f4ce8233))
* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **credentials:** project native SSH config ([#3](https://github.com/nekomeowww/rc/issues/3)) ([404645a](https://github.com/nekomeowww/rc/commit/404645accd6f019374e01290378329dd008685b6))
* **datad:** add configurable CORS support to HTTP Data Plane Gateway ([#138](https://github.com/nekomeowww/rc/issues/138)) ([83916e0](https://github.com/nekomeowww/rc/commit/83916e020f868b9b26480dd4e67a64a7a1437ea3))
* **datad:** add mTLS SSH data plane, TLS SNI listener, and gRPC auth plugin ([#123](https://github.com/nekomeowww/rc/issues/123)) ([86f42d0](https://github.com/nekomeowww/rc/commit/86f42d0f5dab0d35a93ca6563566e73d69eae748))
* **datad:** add per-IP rate limiting and smooth bandwidth shaping to gateway ([#140](https://github.com/nekomeowww/rc/issues/140)) ([add04e0](https://github.com/nekomeowww/rc/commit/add04e0faf79af7fd229991c41355a2e90fa11d1))
* **datad:** unify external gRPC auth for SSH, execd, and E2B ([#137](https://github.com/nekomeowww/rc/issues/137)) ([80382f1](https://github.com/nekomeowww/rc/commit/80382f1fd8cf743fd8abf4f04ceb9de7dba45cca))
* **dataplane:** add execd & envd Workspace Data Plane, mTLS gateway, and SDK conformance E2E ([#100](https://github.com/nekomeowww/rc/issues/100)) ([835c20c](https://github.com/nekomeowww/rc/commit/835c20c6d9b7f270fb10f0d14e18f51f9986fefe))
* **dataplane:** replace self-managed CA with SPIFFE/SPIRE mTLS ([#284](https://github.com/nekomeowww/rc/issues/284)) ([a479116](https://github.com/nekomeowww/rc/commit/a47911649d85fab418393d1d5f080614c13eb0fe))
* **dataplane:** support SPIFFE Filesystem Delivery and PodCertificate projected volumes ([#349](https://github.com/nekomeowww/rc/issues/349)) ([0732265](https://github.com/nekomeowww/rc/commit/0732265a8872a6973b1ab499df475bc9cd922f8a))
* define credential ([1c480e7](https://github.com/nekomeowww/rc/commit/1c480e70fc6e8b140442ca1b9fe2b8ab61c4166c))
* **detect:** add toolchain detection, shared formats, and tool managers ([#195](https://github.com/nekomeowww/rc/issues/195)) ([3fde345](https://github.com/nekomeowww/rc/commit/3fde34557b748ab2513581ad4a0ca382528d510e))
* **devcontainer:** model devcontainer.json and Dev Container Features ([#201](https://github.com/nekomeowww/rc/issues/201)) ([84aa347](https://github.com/nekomeowww/rc/commit/84aa34772f5d02e691d6394a907b462ee651f5f2))
* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))
* **docker:** bump bundled @openai/codex to 0.177.3 ([#366](https://github.com/nekomeowww/rc/issues/366)) ([abe7273](https://github.com/nekomeowww/rc/commit/abe7273eb52143bbb6700ee4d2d1e436e67b7276))
* **enva:** add a tar package that extracts archives safely ([#215](https://github.com/nekomeowww/rc/issues/215)) ([618efb0](https://github.com/nekomeowww/rc/commit/618efb00f8c6d5b44523249a818fb6c6b19750fc))
* **enva:** add an OCI registry client ([#217](https://github.com/nekomeowww/rc/issues/217)) ([f7c1a43](https://github.com/nekomeowww/rc/commit/f7c1a433086c882f14d2bd2d123870d0695825d4))
* **enva:** add fspath, validated slash path values ([#254](https://github.com/nekomeowww/rc/issues/254)) ([2de9826](https://github.com/nekomeowww/rc/commit/2de9826414ea6f72dee5271e40b6bb66fa5830ed))
* **enva:** add helpers to redact secrets, copy files, and merge env ([#214](https://github.com/nekomeowww/rc/issues/214)) ([8a57347](https://github.com/nekomeowww/rc/commit/8a57347654be9560c3827186a9c895f84d1814db))
* **enva:** add the build report and progress events ([#216](https://github.com/nekomeowww/rc/issues/216)) ([e7404e8](https://github.com/nekomeowww/rc/commit/e7404e8782d177632ae02733d1f44cba497f3fd4))
* **enva:** add the steps, package installers, and overlay builders ([#219](https://github.com/nekomeowww/rc/issues/219)) ([c2cdc95](https://github.com/nekomeowww/rc/commit/c2cdc9525c67e72feee9b7d8e0756b80e845efb3))
* **enva:** build EnvSpecs in place in three stages ([#167](https://github.com/nekomeowww/rc/issues/167)) ([2b0ce12](https://github.com/nekomeowww/rc/commit/2b0ce120baf7d298efab33d8146603666cd60371))
* **enva:** fetch Dev Container Features from OCI registries ([#218](https://github.com/nekomeowww/rc/issues/218)) ([780eebc](https://github.com/nekomeowww/rc/commit/780eebc8e2e5bb26078b33c4ba1a8b9c0e4a7107))
* **enva:** install mise tools and mise overlays from their config files ([#233](https://github.com/nekomeowww/rc/issues/233)) ([9775085](https://github.com/nekomeowww/rc/commit/9775085291e3d28c0de13c3786a00083d3368973))
* **enva:** plan units with input digests and install them into given paths ([#240](https://github.com/nekomeowww/rc/issues/240)) ([283c536](https://github.com/nekomeowww/rc/commit/283c5363f79e0c30ea7da33165b4c1988cb43ef1))
* **enva:** propose an EnvSpec from the files an edit session changed ([#220](https://github.com/nekomeowww/rc/issues/220)) ([b9f5876](https://github.com/nekomeowww/rc/commit/b9f58763def116346294bf81d3190f9073255b15))
* **enva:** replay an EnvSpec on any host and describe runs with builder.Config ([#221](https://github.com/nekomeowww/rc/issues/221)) ([16ee8b0](https://github.com/nekomeowww/rc/commit/16ee8b0432ea2b40958c84e0614a8295f0284cdc))
* **envcache:** key environment cache units and lay out their artifacts ([#241](https://github.com/nekomeowww/rc/issues/241)) ([47cb973](https://github.com/nekomeowww/rc/commit/47cb97392506f25cc39ef01b35061483c1def4aa))
* **envd:** add E2B-compatible GET /metrics endpoint ([#381](https://github.com/nekomeowww/rc/issues/381)) ([979dc56](https://github.com/nekomeowww/rc/commit/979dc56cd676f3c5e72f5dea6b1da69f9ab0ffa3))
* **envspec:** add the EnvSpec v1 enums ([#196](https://github.com/nekomeowww/rc/issues/196)) ([628010e](https://github.com/nekomeowww/rc/commit/628010e21f945cd26aa91a406b7277ce796e9a07))
* **envspec:** add the EnvSpec v1 types and strict decoding ([#197](https://github.com/nekomeowww/rc/issues/197)) ([b6b30de](https://github.com/nekomeowww/rc/commit/b6b30deb839b210a2dd1b1016e79ab89aa20b7ee))
* **envspec:** build an EnvSpec from toolchain detection results ([#208](https://github.com/nekomeowww/rc/issues/208)) ([13b0085](https://github.com/nekomeowww/rc/commit/13b00854bcbb8b90bb5ac59d24bd07447749f632))
* **envspec:** compute EnvSpec build keys and content hashes ([#200](https://github.com/nekomeowww/rc/issues/200)) ([5ba148e](https://github.com/nekomeowww/rc/commit/5ba148e39af62295bdddae355a09b8193a644ee6))
* **envspec:** convert devcontainer.json into an EnvSpec ([#206](https://github.com/nekomeowww/rc/issues/206)) ([758622a](https://github.com/nekomeowww/rc/commit/758622a1d7429e1831f64f67af389ad9c3361531))
* **envspec:** export the EnvSpec v1 JSON Schema ([#198](https://github.com/nekomeowww/rc/issues/198)) ([1a40adb](https://github.com/nekomeowww/rc/commit/1a40adb4ed55873aa271eef35667fc5ff7ddcee6))
* **envspec:** validate EnvSpecs field by field ([#199](https://github.com/nekomeowww/rc/issues/199)) ([5a5c521](https://github.com/nekomeowww/rc/commit/5a5c5215b0fb281117eae9ba560d0eee5be71412))
* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71)) ([29d5fb7](https://github.com/nekomeowww/rc/commit/29d5fb7273ae62d7f6b744acf60c11c6578a3898))
* **fslayer:** capture root filesystem changes as an OCI layer ([#165](https://github.com/nekomeowww/rc/issues/165)) ([21f7460](https://github.com/nekomeowww/rc/commit/21f7460a6daa86e5bb4cda95c995ece31c7fbccb))
* **helm:** add official rc Helm chart (v0.52.2) ([#463](https://github.com/nekomeowww/rc/issues/463)) ([0285dfe](https://github.com/nekomeowww/rc/commit/0285dfe6b79154e2073c72c985eafbf16bf3fc30))
* **images:** add Antigravity CLI (agy) runner image variant ([#155](https://github.com/nekomeowww/rc/issues/155)) ([8f544ad](https://github.com/nekomeowww/rc/commit/8f544ad5b3da643ed70422a1735c86bb49358fba))
* **images:** add block-archive image for ext4-block archive/restore ([#434](https://github.com/nekomeowww/rc/issues/434)) ([7d377e8](https://github.com/nekomeowww/rc/commit/7d377e8b70b10277b38a6a143c0131bab8e361b1))
* **images:** add Claude Code runner image variant ([#153](https://github.com/nekomeowww/rc/issues/153)) ([0cf507c](https://github.com/nekomeowww/rc/commit/0cf507c15726111cdd3fb5ca1161c951eaf719be))
* **images:** add native build toolchains ([#25](https://github.com/nekomeowww/rc/issues/25)) ([f052c91](https://github.com/nekomeowww/rc/commit/f052c916bfc9e982bf4eea007e8821c091a5ba17))
* **images:** add runner-agents image bundling Claude Code, Codex, and agy ([#190](https://github.com/nekomeowww/rc/issues/190)) ([508c38c](https://github.com/nekomeowww/rc/commit/508c38c9e28a589e96c6a40236645541229a521c))
* **images:** add tmux to the Linux runner images ([#89](https://github.com/nekomeowww/rc/issues/89)) ([d3bf630](https://github.com/nekomeowww/rc/commit/d3bf630c66a7f86a80a1a25b0513a6c6dbc32b33))
* **images:** add Wayland runner runtime ([#7](https://github.com/nekomeowww/rc/issues/7)) ([fa1651a](https://github.com/nekomeowww/rc/commit/fa1651a410d1b9fb7e1e08b87b1e83afdb48d70f))
* **images:** install agent-browser and Chromium in Linux workspace runners ([#389](https://github.com/nekomeowww/rc/issues/389)) ([56b5007](https://github.com/nekomeowww/rc/commit/56b50079a45f8a81edd066b6fd29700890fecade))
* **images:** install jq in the Linux workspace runners ([#382](https://github.com/nekomeowww/rc/issues/382)) ([c7b1fa4](https://github.com/nekomeowww/rc/commit/c7b1fa443768700c1e568143657dc89baa8cfb57))
* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))
* **images:** move Linux cache and pnpm store under /home/agent/.cache ([#375](https://github.com/nekomeowww/rc/issues/375)) ([cb791bd](https://github.com/nekomeowww/rc/commit/cb791bd396b168750eb1791a789fe2fe74d02ef3))
* isolate persistent volume claim identities ([#49](https://github.com/nekomeowww/rc/issues/49)) ([9d6872c](https://github.com/nekomeowww/rc/commit/9d6872cce809c6ac1396dda1eed4a60480d45e99))
* **jcs:** add RFC 8785 JSON canonicalization ([#194](https://github.com/nekomeowww/rc/issues/194)) ([f6f8c87](https://github.com/nekomeowww/rc/commit/f6f8c87c9555eff9e3aa68b294583340fd179f55))
* make worktree clone storage recoverable ([#50](https://github.com/nekomeowww/rc/issues/50)) ([6bd3561](https://github.com/nekomeowww/rc/commit/6bd35613886037afa67c45b50616994dfd13ef8c))
* make Worktree lifecycle operations safe ([#14](https://github.com/nekomeowww/rc/issues/14)) ([b9649ae](https://github.com/nekomeowww/rc/commit/b9649ae01e2ba1417c23fd2321490837f9d6c9bf))
* manage generated worktree ownership ([#51](https://github.com/nekomeowww/rc/issues/51)) ([1d168a8](https://github.com/nekomeowww/rc/commit/1d168a8dba5bec69635b75b1796527bdee5c48bd))
* **manager:** add ConfigMap configuration with hot reload and Outdated propagation ([#395](https://github.com/nekomeowww/rc/issues/395)) ([d56268c](https://github.com/nekomeowww/rc/commit/d56268c41542477005335aee1a0cdcfbfa961ac2))
* **managerconfig,rcctl:** add resource-shaped defaults with when rules and rcctl flags ([#436](https://github.com/nekomeowww/rc/issues/436)) ([0f51dad](https://github.com/nekomeowww/rc/commit/0f51dad30bca547748ded2a00d406f94c9d5c472))
* **manager:** harden ConfigMap hot reload and add progressive rollouts ([#397](https://github.com/nekomeowww/rc/issues/397)) ([8c17514](https://github.com/nekomeowww/rc/commit/8c17514f1bb9aa3b0062f1eee53e6e037007c972))
* **manager:** support matchRuntimeClasses, rollouts.lxcfsDir, and CEL when rules ([#403](https://github.com/nekomeowww/rc/issues/403)) ([a7595c0](https://github.com/nekomeowww/rc/commit/a7595c0fc04275e93413f5e2be7ca7d882a5e06e))
* **metrics:** add OTel-compliant workspace and datad gateway metrics ([#263](https://github.com/nekomeowww/rc/issues/263)) ([616cdd0](https://github.com/nekomeowww/rc/commit/616cdd0936afa59e2ddd54c960a37fffaa7fad89))
* **needy:** add rc's needy helpers ([#92](https://github.com/nekomeowww/rc/issues/92)) ([8ce60c9](https://github.com/nekomeowww/rc/commit/8ce60c9a0076b3093769368eaa950c53189d70ee))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))
* **pkg:** add pkg/apierrors and execd/envd protocol error mappers ([#128](https://github.com/nekomeowww/rc/issues/128)) ([86706d8](https://github.com/nekomeowww/rc/commit/86706d8427dfb79d4eec912333f64b9afa1a3fb7))
* **pkg:** add pkg/echox generic Response wrapper and route Register ([#130](https://github.com/nekomeowww/rc/issues/130)) ([8e2e62d](https://github.com/nekomeowww/rc/commit/8e2e62d7ee30ec9fdad68b1d32edd15093ce1514))
* **pkg:** add pkg/syncx concurrency primitives (Semaphore, Queue, Poller) ([#129](https://github.com/nekomeowww/rc/issues/129)) ([438bed5](https://github.com/nekomeowww/rc/commit/438bed51df6749b427a9a84aa8e6c75f8d6c8a01))
* **rc-kube:** add cgroupfs OOM watcher and diagnostics CLI ([#380](https://github.com/nekomeowww/rc/issues/380)) ([3434b5a](https://github.com/nekomeowww/rc/commit/3434b5a872cf35fe08a56a6dd4b8bd0dd84a366b))
* **rc-kube:** apply and build environments, and snapshot edit sessions ([#225](https://github.com/nekomeowww/rc/issues/225)) ([c1b5361](https://github.com/nekomeowww/rc/commit/c1b536141252051b172cd0bb74d6cfc617681940))
* **rc-kube:** track managed service lifecycle and restart status ([#379](https://github.com/nekomeowww/rc/issues/379)) ([4d84d5b](https://github.com/nekomeowww/rc/commit/4d84d5b98677abc7788e1c16f70191c77a36c9d0))
* **rc-kube:** write activation scripts and rc-env for per-shell environment switching ([#224](https://github.com/nekomeowww/rc/issues/224)) ([2404777](https://github.com/nekomeowww/rc/commit/24047771b0cd725b703dd867a24f6b3f7d5ca665))
* **rc:** add repository and worktree resources ([5a548a4](https://github.com/nekomeowww/rc/commit/5a548a4976fa4dd9e7bd8ae178aa5e3f00de0755))
* **rcctl:** add --label, Workspace CPU and memory flags, and multi-Worktree mounts ([#236](https://github.com/nekomeowww/rc/issues/236)) ([c76233e](https://github.com/nekomeowww/rc/commit/c76233ec43abf005c8d97694f636f5c486a68f20))
* **rcctl:** add cp for files and directories in a running Workspace ([#73](https://github.com/nekomeowww/rc/issues/73)) ([cd0bb27](https://github.com/nekomeowww/rc/commit/cd0bb27828345a4fa4baf04ee73c18de27253b45))
* **rcctl:** add npm registry shortcut ([#24](https://github.com/nekomeowww/rc/issues/24)) ([0b4db26](https://github.com/nekomeowww/rc/commit/0b4db26715ab91b3e7e1e1696f42f8f4aa32a561))
* **rcctl:** create mountless workspaces without selectors ([#1](https://github.com/nekomeowww/rc/issues/1)) ([2389c8c](https://github.com/nekomeowww/rc/commit/2389c8cefaf9c7e0e3be741006f996737619fb7d))
* **rcctl:** improve resource output ([#13](https://github.com/nekomeowww/rc/issues/13)) ([e5129f5](https://github.com/nekomeowww/rc/commit/e5129f5531d7122422a6aea68c9aab6563cb6a03))
* **rcctl:** list processes from each running supervisor ([#70](https://github.com/nekomeowww/rc/issues/70)) ([e9f415e](https://github.com/nekomeowww/rc/commit/e9f415e1fa5f264319cd78fee755d4d7442fe0c2))
* **rcctl:** list, get, and show WorkspaceEnvironments; default create's StorageClass ([#231](https://github.com/nekomeowww/rc/issues/231)) ([08b5a9f](https://github.com/nekomeowww/rc/commit/08b5a9f5d3b68ea4aeb034c95b7ef048ef825ee9))
* **rcctl:** review and commit the files of edit sessions, build Environments from EnvSpecs, and create multi-environment Workspaces ([#227](https://github.com/nekomeowww/rc/issues/227)) ([9a6f60f](https://github.com/nekomeowww/rc/commit/9a6f60f10f7e98406f77818267861beebe277f51))
* **rcctl:** support GPU resource flags ([#2](https://github.com/nekomeowww/rc/issues/2)) ([8077fd4](https://github.com/nekomeowww/rc/commit/8077fd478d1cf8ed980a97a28b5eb945ac186d7b))
* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **rckube:** add enva stacking, env export, JSON output, and error hints ([#281](https://github.com/nekomeowww/rc/issues/281)) ([0fffa91](https://github.com/nekomeowww/rc/commit/0fffa91aa87c4f3813372adb030fcaf02566813c))
* **rckube:** record process history in the supervisor ([#69](https://github.com/nekomeowww/rc/issues/69)) ([57d7440](https://github.com/nekomeowww/rc/commit/57d7440717fb37afab66ca1cc328a2fecd933c20))
* **rckube:** replace rc-env shell function with enva CLI ([#279](https://github.com/nekomeowww/rc/issues/279)) ([f2ced7b](https://github.com/nekomeowww/rc/commit/f2ced7b7d178431148cf810425fdb8e46123b2ba))
* release ([4273a51](https://github.com/nekomeowww/rc/commit/4273a5111ea6afbc8a13928b51a21c14e9b84c6f))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34)) ([40475e3](https://github.com/nekomeowww/rc/commit/40475e36a883cf033e7a67f7ce27f756580d2b50))
* **repositories:** add explicit Repository sync ([#44](https://github.com/nekomeowww/rc/issues/44)) ([50f37df](https://github.com/nekomeowww/rc/commit/50f37dfcdc5e6979ee31c68c1d2ec8cc3055a61a))
* **repositories:** name failed submodules and add failurePolicy Continue ([#66](https://github.com/nekomeowww/rc/issues/66)) ([3cc21b8](https://github.com/nekomeowww/rc/commit/3cc21b81c385014b46d7d360563d07ceb67f13ce))
* run needy Actors and executor Workspaces from the manager ([#96](https://github.com/nekomeowww/rc/issues/96)) ([45f498d](https://github.com/nekomeowww/rc/commit/45f498df6b60906d2b29d5386e10b645513ec6fb))
* **runner:** include common development tools ([a01a3db](https://github.com/nekomeowww/rc/commit/a01a3dba004fb702f7991d28f2d7f0700002fa3c))
* **runner:** include GitHub CLI ([#40](https://github.com/nekomeowww/rc/issues/40)) ([60dbf8c](https://github.com/nekomeowww/rc/commit/60dbf8cceeab1836abef19e879e8a32bcb5bc3a4))
* **runner:** include LobeHub CLI ([5456961](https://github.com/nekomeowww/rc/commit/5456961735ce15cc80db0d51417a25f915d3e3ec))
* **runner:** include Playwright Chromium dependencies ([17769f9](https://github.com/nekomeowww/rc/commit/17769f9d223086354d04886f650d3e6bb97bc0f5))
* **skills:** add rc workflow skills ([#21](https://github.com/nekomeowww/rc/issues/21)) ([29f0483](https://github.com/nekomeowww/rc/commit/29f0483f159a9c692e92a530d7d360334a35683e))
* support registering gh cli credential ([edde117](https://github.com/nekomeowww/rc/commit/edde11760d3dfc47c005e0db2280a1683a816472))
* support Windows repository and worktree mounts ([#33](https://github.com/nekomeowww/rc/issues/33)) ([f392f92](https://github.com/nekomeowww/rc/commit/f392f92e8d6d33df66730ba57438903108413c1c))
* **telemetry:** add OpenTelemetry SDK, traceparent, Echo v5, otelhttp, and otelgrpc integration ([#260](https://github.com/nekomeowww/rc/issues/260)) ([be76008](https://github.com/nekomeowww/rc/commit/be760083dbc2a5f2a3b661ba31985e58066fcd22))
* **tlsmux:** support pre-TLS plaintext SSH multiplexing on unified port ([#146](https://github.com/nekomeowww/rc/issues/146)) ([0a4157b](https://github.com/nekomeowww/rc/commit/0a4157b4a43cd268750400d774f0ce9f321fea09))
* **toolchains:** detect language toolchains ported from railpack and new-dockerfile ([#207](https://github.com/nekomeowww/rc/issues/207)) ([54a642a](https://github.com/nekomeowww/rc/commit/54a642a3679737d6473b6487aa2c037b002e06ef))
* **workspaces:** add Darwin runtime platform support ([#28](https://github.com/nekomeowww/rc/issues/28)) ([ca2c944](https://github.com/nekomeowww/rc/commit/ca2c94475add8a9b6aceb84f36afa4cc75eb80a7))
* **workspaces:** add multi-environment Workspaces and EnvSpec-defined Environments to the API ([#222](https://github.com/nekomeowww/rc/issues/222)) ([9e173ec](https://github.com/nekomeowww/rc/commit/9e173ec8515ac52806c1dd9ac72e6f0af3d144eb))
* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** add PodLevelResources and WorkspaceWarmPool support ([#420](https://github.com/nekomeowww/rc/issues/420)) ([d0fa3b4](https://github.com/nekomeowww/rc/commit/d0fa3b4e85732b31a67cb24342c09c238908c2f6))
* **workspaces:** add the Actor resource ([#95](https://github.com/nekomeowww/rc/issues/95)) ([2ab117d](https://github.com/nekomeowww/rc/commit/2ab117d40f12504b31279e30f97344935fd67f59))
* **workspaces:** add Windows runtime platform support ([#18](https://github.com/nekomeowww/rc/issues/18)) ([75171af](https://github.com/nekomeowww/rc/commit/75171af6a774ba86546abbe48dd3f0b56a6e2ad3))
* **workspaces:** attach credentials during creation ([#5](https://github.com/nekomeowww/rc/issues/5)) ([f228d75](https://github.com/nekomeowww/rc/commit/f228d75635f70c408e048c9b1cbce0b7d6f48acb))
* **workspaces:** expose archive & runtime image/pull/env/resource options ([#390](https://github.com/nekomeowww/rc/issues/390)) ([df45314](https://github.com/nekomeowww/rc/commit/df453149d260c9bb7c86aab3b7e7ee9463ce265e))
* **workspaces:** hide the Kubernetes environment without a token ([#84](https://github.com/nekomeowww/rc/issues/84)) ([9605d5e](https://github.com/nekomeowww/rc/commit/9605d5ef3f693394d906894f2faae304df1de97a))
* **workspaces:** hot mount Linux Worktrees by default ([#46](https://github.com/nekomeowww/rc/issues/46)) ([dcc03d4](https://github.com/nekomeowww/rc/commit/dcc03d47edc75f0077e40d49c9e55870b44d50f3))
* **workspaces:** inject rc-kube from the controller ([#85](https://github.com/nekomeowww/rc/issues/85)) ([5f03fe9](https://github.com/nekomeowww/rc/commit/5f03fe90aaf48570e412d8e16d0cd42cd9cdf1ce))
* **workspaces:** let a Workspace serve as a needy executor ([#93](https://github.com/nekomeowww/rc/issues/93)) ([d1ad5c5](https://github.com/nekomeowww/rc/commit/d1ad5c5ee23aeb50d779b45e2a25f1299008f2ee))
* **workspaces:** mount LXCFS files into Linux runtime Pods ([#83](https://github.com/nekomeowww/rc/issues/83)) ([d830208](https://github.com/nekomeowww/rc/commit/d8302080c39e366858ecdd19ffbee9d3785c0a07))
* **workspaces:** mount several environments and activate them per shell ([#228](https://github.com/nekomeowww/rc/issues/228)) ([0664bb4](https://github.com/nekomeowww/rc/commit/0664bb431f4dcd90352e2bfad60a745a0b89e1b5))
* **workspaces:** move blank Workspaces to a changed image at the next start ([#87](https://github.com/nekomeowww/rc/issues/87)) ([ab870be](https://github.com/nekomeowww/rc/commit/ab870becf76dd194ce8f83d4b13b48b3dcf53424))
* **workspaces:** optional network integration for needy ([#97](https://github.com/nekomeowww/rc/issues/97)) ([1ce6190](https://github.com/nekomeowww/rc/commit/1ce619071a5811c188e65b474f7df3c518eac541))
* **workspaces:** persist needy daemon synced files and merge baselines on state PVC ([#143](https://github.com/nekomeowww/rc/issues/143)) ([987476f](https://github.com/nekomeowww/rc/commit/987476f74896565e6eabe85bb18231769d948684))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))
* **workspaces:** record WorkspaceEnvironment revisions, build them from spec.envSpec, and add the env-tools image ([#226](https://github.com/nekomeowww/rc/issues/226)) ([a133c1a](https://github.com/nekomeowww/rc/commit/a133c1a74ff2d0c6163d5f4d5715d8aee2a9c09e))
* **workspaces:** run a needy daemon for each namespace's executors ([#94](https://github.com/nekomeowww/rc/issues/94)) ([43b1878](https://github.com/nekomeowww/rc/commit/43b1878beabdbbc453e5a1deff6cb4f7caeecc15))
* **workspaces:** runtime activity, maxRunDuration, resident services, Pod metadata, and AdmissionRejected ([#78](https://github.com/nekomeowww/rc/issues/78)) ([d596d67](https://github.com/nekomeowww/rc/commit/d596d67aff7d36327665a56a1663c8841ef1cd07))
* **workspaces:** streamline generated workspace startup ([f57e197](https://github.com/nekomeowww/rc/commit/f57e1970f8d1617ebb37adf79b854bf4569620dc))
* **workspaces:** support Block-mode home PVC (virtio-blk) via podvolume & blockdev ([#385](https://github.com/nekomeowww/rc/issues/385)) ([235d9b1](https://github.com/nekomeowww/rc/commit/235d9b1acca018a41056b033be060495e7438ec0))
* **workspaces:** support detached credential processes ([d61a4ee](https://github.com/nekomeowww/rc/commit/d61a4ee66fc7c23588a59e04779f07d977ad1917))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))
* **worktrees:** show age in kubectl output ([#15](https://github.com/nekomeowww/rc/issues/15)) ([b7fcc96](https://github.com/nekomeowww/rc/commit/b7fcc96304b2b1171630238080c6e7dbdbcfcfc7))


### Bug Fixes

* **archive:** bound Kopia metadata cache, disable file logs, and expose tmpfs/cache config ([#431](https://github.com/nekomeowww/rc/issues/431)) ([49461bb](https://github.com/nekomeowww/rc/commit/49461bbe6f0bbbef9a2fa3f7bd09934fe9a0012f))
* **ci:** use distinct concurrency groups in reusable image release workflows ([#157](https://github.com/nekomeowww/rc/issues/157)) ([7a9f8c8](https://github.com/nekomeowww/rc/commit/7a9f8c80453d6ed6635e6a643229ee5337073887))
* **cli:** allow owner to mount deferred Worktrees ([#42](https://github.com/nekomeowww/rc/issues/42)) ([c64b463](https://github.com/nekomeowww/rc/commit/c64b463d7397845196c0a05a629453715d2d7810))
* **controller:** preserve ready worktrees after job cleanup ([#39](https://github.com/nekomeowww/rc/issues/39)) ([9f64cc1](https://github.com/nekomeowww/rc/commit/9f64cc1a46f60b3bae8c905f2a4a54fc71e4119d))
* **controller:** prevent CreationTimestamp fallback in workspace start duration metrics ([#274](https://github.com/nekomeowww/rc/issues/274)) ([d02cdc2](https://github.com/nekomeowww/rc/commit/d02cdc29df65cfadccc68e7321c4a399d83ed228))
* **credentials:** preserve private projection permissions ([#4](https://github.com/nekomeowww/rc/issues/4)) ([92b7dc0](https://github.com/nekomeowww/rc/commit/92b7dc0c81209bb1a43234cf02f44db2101643ae))
* **deps:** migrate cel-go import path to cel.dev/cel-go v0.32.0 ([#405](https://github.com/nekomeowww/rc/issues/405)) ([f51119b](https://github.com/nekomeowww/rc/commit/f51119b921a7184a9f74f4eb061bd25d2336a1e0))
* **deps:** update aws-sdk-go-v2 monorepo ([#424](https://github.com/nekomeowww/rc/issues/424)) ([9f5380b](https://github.com/nekomeowww/rc/commit/9f5380b406bd71060bc621647059cc6a2c634904))
* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update deps.dev/util/semver digest to d305aa4 ([#359](https://github.com/nekomeowww/rc/issues/359)) ([5ad1871](https://github.com/nekomeowww/rc/commit/5ad1871f2bf12d86f34647f2dddc94f8f86025b4))
* **deps:** update github.com/tailscale/hujson digest to 8cf2fc3 ([#422](https://github.com/nekomeowww/rc/issues/422)) ([501dfc7](https://github.com/nekomeowww/rc/commit/501dfc73a11a077f23ca4342ee93751a6c3be6d5))
* **deps:** update go patch dependencies ([#355](https://github.com/nekomeowww/rc/issues/355)) ([d9a8492](https://github.com/nekomeowww/rc/commit/d9a84927d2f038688a9b023b2a8c05ea237b044f))
* **deps:** update go patch dependencies ([#392](https://github.com/nekomeowww/rc/issues/392)) ([7b8fd8f](https://github.com/nekomeowww/rc/commit/7b8fd8f0f0deffe32b27af14d1f4e97e729fd507))
* **deps:** update go patch dependencies ([#467](https://github.com/nekomeowww/rc/issues/467)) ([89e590c](https://github.com/nekomeowww/rc/commit/89e590c3699cc29520fd9e9ad62e18cfb6a442a0))
* **deps:** update golang.org/x dependencies ([#356](https://github.com/nekomeowww/rc/issues/356)) ([0bd19c1](https://github.com/nekomeowww/rc/commit/0bd19c132eb8e2a8f297360e9d7c55754f89fc01))
* **deps:** update grpc and protobuf dependencies ([#357](https://github.com/nekomeowww/rc/issues/357)) ([7fac8a7](https://github.com/nekomeowww/rc/commit/7fac8a772b749e8c9f19e78ef98046044527855e))
* **deps:** update k8s.io/utils digest to 0fdc4ec ([#373](https://github.com/nekomeowww/rc/issues/373)) ([c3cb36d](https://github.com/nekomeowww/rc/commit/c3cb36d92e5cc71a8360bbd22354127a3670a0f5))
* **deps:** update k8s.io/utils digest to 229abab ([#262](https://github.com/nekomeowww/rc/issues/262)) ([fd3a503](https://github.com/nekomeowww/rc/commit/fd3a503cd78264586a5c25e5796dc48ac0eb89f4))
* **deps:** update module cel.dev/cel-go to v0.33.4 ([#409](https://github.com/nekomeowww/rc/issues/409)) ([75a1a84](https://github.com/nekomeowww/rc/commit/75a1a84a40199927252b18cd2386d4fca584014b))
* **deps:** update module github.com/aws/aws-sdk-go-v2 to v1.51.0 ([#454](https://github.com/nekomeowww/rc/issues/454)) ([344afc7](https://github.com/nekomeowww/rc/commit/344afc79710136fff70a2d87278566c4ef288d08))
* **deps:** update module github.com/aws/aws-sdk-go-v2/service/s3 to v1.119.0 ([#428](https://github.com/nekomeowww/rc/issues/428)) ([5b2ca39](https://github.com/nekomeowww/rc/commit/5b2ca394cbe69bb954778e1dd96019c13fe5b215))
* **deps:** update module github.com/docker/cli to v29.10.1+incompatible ([#230](https://github.com/nekomeowww/rc/issues/230)) ([e6e7dfa](https://github.com/nekomeowww/rc/commit/e6e7dfa66d6ce82b8b75f638274cc7aa1a3e9b5d))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.4 ([#154](https://github.com/nekomeowww/rc/issues/154)) ([274b431](https://github.com/nekomeowww/rc/commit/274b431ff7067c26cb2e9d5568dd0c24961931d0))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update module github.com/labstack/echo/v5 to v5.5.0 ([#413](https://github.com/nekomeowww/rc/issues/413)) ([b5f9b2b](https://github.com/nekomeowww/rc/commit/b5f9b2b791203eee2ebefe5886ad7842df98a1a8))
* **deps:** update module github.com/moby/sys/mountinfo to v0.8.0 ([#358](https://github.com/nekomeowww/rc/issues/358)) ([80349e5](https://github.com/nekomeowww/rc/commit/80349e5989bf4fee188d1d0268332090ba139ac1))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.35.0 ([#158](https://github.com/nekomeowww/rc/issues/158)) ([d95f3b9](https://github.com/nekomeowww/rc/commit/d95f3b9143f6bb6000b4e24a4cc919b92d4fb890))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.37.0 ([#414](https://github.com/nekomeowww/rc/issues/414)) ([c659b99](https://github.com/nekomeowww/rc/commit/c659b9967cd593a1814b76c0e70ef4909c0ba525))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.38.0 ([#455](https://github.com/nekomeowww/rc/issues/455)) ([c82f8ea](https://github.com/nekomeowww/rc/commit/c82f8ea2b9d5e762f45483ce1c6c381f44def4de))
* **deps:** update module github.com/spiffe/go-spiffe/v2 to v2.11.0 ([#456](https://github.com/nekomeowww/rc/issues/456)) ([9613d4c](https://github.com/nekomeowww/rc/commit/9613d4cdcdc99635eaedc47da3e8b3a815a60534))
* **deps:** update module golang.org/x/crypto to v0.59.0 ([#127](https://github.com/nekomeowww/rc/issues/127)) ([b3e558e](https://github.com/nekomeowww/rc/commit/b3e558e0cf97a1039f54ad0ac271575b134dbf33))
* **deps:** update module golang.org/x/crypto to v0.60.0 ([#242](https://github.com/nekomeowww/rc/issues/242)) ([6a4e49f](https://github.com/nekomeowww/rc/commit/6a4e49f0e89e736b7a55a41bdd25ad3666d6007a))
* **deps:** update module golang.org/x/crypto to v0.62.0 ([#457](https://github.com/nekomeowww/rc/issues/457)) ([a8637a3](https://github.com/nekomeowww/rc/commit/a8637a3a4c99e5d88d253f74845c5b6d9c4eb080))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **deps:** update opentelemetry-go monorepo to v1.48.0 ([#265](https://github.com/nekomeowww/rc/issues/265)) ([de172b7](https://github.com/nekomeowww/rc/commit/de172b7971074efa407f4fe185e3a44d8636671e))
* **deps:** update opentelemetry-go-contrib monorepo to v0.73.0 ([#266](https://github.com/nekomeowww/rc/issues/266)) ([606a9d1](https://github.com/nekomeowww/rc/commit/606a9d18115d5c315925b57cc53a396bf9b64944))
* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))
* **docker:** install pinned gh .deb from GitHub Releases instead of rolling APT repo ([#360](https://github.com/nekomeowww/rc/issues/360)) ([583e15a](https://github.com/nekomeowww/rc/commit/583e15a1c16b63b272755bb640d7d16e32e0d806))
* **enva:** avoid ETXTBSY flake in install tests ([#256](https://github.com/nekomeowww/rc/issues/256)) ([bf98c35](https://github.com/nekomeowww/rc/commit/bf98c35f06b5dbc2aadc7c7063fa7e943d99601f))
* **enva:** detect what the benchmark repositories declare ([#235](https://github.com/nekomeowww/rc/issues/235)) ([0526100](https://github.com/nekomeowww/rc/commit/0526100e3ac20e44aec5d62df8167ad88beec80a))
* **enva:** restore benchmark fixtures and keep Renovate out of testdata ([#249](https://github.com/nekomeowww/rc/issues/249)) ([2eadf6f](https://github.com/nekomeowww/rc/commit/2eadf6fd06432e7dffaef02657d318d71bf2af28))
* **exec:** pipe stdin to end of file and never lose or repeat output ([#74](https://github.com/nekomeowww/rc/issues/74)) ([734b9fc](https://github.com/nekomeowww/rc/commit/734b9fcca547a75743a196786700fb09de919264))
* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))
* **images:** allow images/packages/** in .dockerignore ([#290](https://github.com/nekomeowww/rc/issues/290)) ([c9152da](https://github.com/nekomeowww/rc/commit/c9152dad9a28e75121bd5cf7b083dbcf5bfabb72))
* **images:** correct Python 3.14.10 Windows installer SHA-256 ([2f4811a](https://github.com/nekomeowww/rc/commit/2f4811a30450873aec6c5c45094293ff7b3f48e2))
* **images:** decode byte[] responses when reading upstream SHA-256 lists on Windows ([56a4c2a](https://github.com/nekomeowww/rc/commit/56a4c2ae51c6203f1b944026f8ef3ccd212896f3))
* **images:** harden Windows runtime and local caches ([#32](https://github.com/nekomeowww/rc/issues/32)) ([e112eb0](https://github.com/nekomeowww/rc/commit/e112eb0af250881bd249576b53cf4ae2c68c7866))
* **images:** make Windows runner build compatible with LTSC 2025 ([cfeb0ac](https://github.com/nekomeowww/rc/commit/cfeb0ac0cd45ee9df934a2d25cb7f61b1105fe47))
* **images:** ship sftp-server in the Linux runner images ([#99](https://github.com/nekomeowww/rc/issues/99)) ([08351ab](https://github.com/nekomeowww/rc/commit/08351ab2532ba4eb83751116e2ffed07870f0fbb))
* **metrics:** avoid recording stale Ready=False LastTransitionTime as suspend duration ([#435](https://github.com/nekomeowww/rc/issues/435)) ([faeadcc](https://github.com/nekomeowww/rc/commit/faeadcc3008d71d345d13af15e1b1fe24e916af6))
* **paths:** eliminate cross-OS path traversal and slash/filepath confusion with fspath ([#257](https://github.com/nekomeowww/rc/issues/257)) ([699011b](https://github.com/nekomeowww/rc/commit/699011b6bde0453fbea6de0d0aef3aba6478a9e2))
* persist Codex pnpm store outside worktrees ([#12](https://github.com/nekomeowww/rc/issues/12)) ([d794ed3](https://github.com/nekomeowww/rc/commit/d794ed3be93839763accff07d35c3b3f893f373c))
* **platform:** pre-create home mount parent dirs as runner user ([#362](https://github.com/nekomeowww/rc/issues/362)) ([a117a84](https://github.com/nekomeowww/rc/commit/a117a8427d024f36452891c1348abfdd58d1dae1))
* raise execution history limit to 15000 ([#56](https://github.com/nekomeowww/rc/issues/56)) ([9acf0fd](https://github.com/nekomeowww/rc/commit/9acf0fd3465e77917df486b47f14d9ef489a8d0f))
* **rc-kube:** use absolute paths in TestSessionIgnore on Windows ([#252](https://github.com/nekomeowww/rc/issues/252)) ([2b7e07e](https://github.com/nekomeowww/rc/commit/2b7e07e42761ce9ab90411d6740b20f9bfdf7e5a))
* **rcctl:** make terminal resize portable ([9b64a93](https://github.com/nekomeowww/rc/commit/9b64a935e58f49344a0d0b4fb41156aaa967939f))
* **rcctl:** retry Workspace mount updates that conflict with other writers ([#243](https://github.com/nekomeowww/rc/issues/243)) ([a1fb5a0](https://github.com/nekomeowww/rc/commit/a1fb5a021d4b82d76a948faa16be1a931f21e4b5))
* **rcctl:** support workspace mount access modes ([#23](https://github.com/nekomeowww/rc/issues/23)) ([b3b544b](https://github.com/nekomeowww/rc/commit/b3b544b3a9c9058fef22b87e632e97541581a3fe))
* **rcctl:** treat DockerVolumeProvisioning and Restoring as transient readiness reasons ([#443](https://github.com/nekomeowww/rc/issues/443)) ([e1a79ef](https://github.com/nekomeowww/rc/commit/e1a79ef42b4044da162b92f26baead1ecdc1a261))
* **rckube,datad:** eliminate shutdown and PTY resize races ([#136](https://github.com/nekomeowww/rc/issues/136)) ([37aab0f](https://github.com/nekomeowww/rc/commit/37aab0f97bdc9243409934b3b3a0c9ecdb64574d))
* **rckube,datad:** prevent Data Plane backpressure byte drops and bound heap log retention ([#448](https://github.com/nekomeowww/rc/issues/448)) ([e13547a](https://github.com/nekomeowww/rc/commit/e13547a384f2bdf2f7decd6cf021814abff962a2))
* **rckube:** handle Windows SSH and process startup failures ([#20](https://github.com/nekomeowww/rc/issues/20)) ([4dda1cd](https://github.com/nekomeowww/rc/commit/4dda1cde199b9d26783a7bcf77ce4bfcb27abca5))
* **rckube:** keep lossless attach output when the reader is slow at exit ([#86](https://github.com/nekomeowww/rc/issues/86)) ([42b8b8f](https://github.com/nekomeowww/rc/commit/42b8b8f4e62300c0054cdb3cc0f9a07b4709cb35))
* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))
* recover terminal workspace runtimes ([#52](https://github.com/nekomeowww/rc/issues/52)) ([36beda4](https://github.com/nekomeowww/rc/commit/36beda43e7a373ab44645844a07d2697bc526101))
* **release:** avoid Windows quoting and cache export failures ([71a6136](https://github.com/nekomeowww/rc/commit/71a6136135ce3b47ad79df703b2e2c3ab9f93886))
* **release:** keep installer outside goreleaser dist ([a5ba467](https://github.com/nekomeowww/rc/commit/a5ba467da50c61e12c00d2183b4cb2a937b4950e))
* **release:** link controller image to repository ([db789ff](https://github.com/nekomeowww/rc/commit/db789ff28d798df942622ec63fe246c524dbdefd))
* **release:** publish Wayland runner image ([#8](https://github.com/nekomeowww/rc/issues/8)) ([ef2565c](https://github.com/nekomeowww/rc/commit/ef2565ca427f3d1a7a54cc3f9ff6fa5fcc73a36e))
* **repositories:** fail Worktrees and RepositoryExecs fast on a failed Repository ([#65](https://github.com/nekomeowww/rc/issues/65)) ([2e3e700](https://github.com/nekomeowww/rc/commit/2e3e700a904c8e47210bab4fd2d475d0ee91a1f1))
* **repositories:** fetch only the parent before updating submodules ([#77](https://github.com/nekomeowww/rc/issues/77)) ([304aea3](https://github.com/nekomeowww/rc/commit/304aea387d94702ab0169de130c7f68042c59927))
* **repositories:** grow the filesystem of a Worktree cloned larger than its Repository ([#244](https://github.com/nekomeowww/rc/issues/244)) ([5abc0ce](https://github.com/nekomeowww/rc/commit/5abc0ce5191715550d848156f6601b80f14bb0aa))
* **repositories:** retry transient clone failures and recover from failed or recreated Repositories ([#237](https://github.com/nekomeowww/rc/issues/237)) ([c42c4da](https://github.com/nekomeowww/rc/commit/c42c4da8b0b5a94069a74f5ee7277d9c2b21c92f))
* **runner-wayland:** patch xdpw SHM capture ([#9](https://github.com/nekomeowww/rc/issues/9)) ([757d441](https://github.com/nekomeowww/rc/commit/757d44162fbe07aeb0ba20e6650a7ba1d3d916b0))
* **runtime:** reap orphan descendants when serving as PID 1 ([#43](https://github.com/nekomeowww/rc/issues/43)) ([bd95318](https://github.com/nekomeowww/rc/commit/bd953183a7f1b355b7460e55bfadd9a62aa3921b))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
* **telemetry:** default service.instance.id to uuid.NewString() ([#277](https://github.com/nekomeowww/rc/issues/277)) ([849f8f4](https://github.com/nekomeowww/rc/commit/849f8f4de236eb88dfd159272d737e0e2766a84e))
* **tests:** satisfy workspace credential lint ([#6](https://github.com/nekomeowww/rc/issues/6)) ([6e520f5](https://github.com/nekomeowww/rc/commit/6e520f557236d02d4a01e687045ce7ba4d53e0d8))
* **tlsmux:** fast-path h2 and http/1.1 ALPN to raw tls.Conn for HTTP/2 support ([#147](https://github.com/nekomeowww/rc/issues/147)) ([19bfe90](https://github.com/nekomeowww/rc/commit/19bfe9044fc3414499c1cd2eafd90d1aebe59493))
* **warmpool:** apply manager config rollouts and support Block home PVCs ([#450](https://github.com/nekomeowww/rc/issues/450)) ([501793a](https://github.com/nekomeowww/rc/commit/501793a9fb6b6bdf5390a2a8cbb3e8ddfb6383f9))
* **workspaces,datad:** widen start timeout to 1h and track in-flight dataplane activity ([#383](https://github.com/nekomeowww/rc/issues/383)) ([7ac0887](https://github.com/nekomeowww/rc/commit/7ac0887d8ac7af8b89000ced5faedf6c877c4ed7))
* **workspaces,rcplatform,enva:** fix env convergence, Windows env merge, and shell quoting ([#267](https://github.com/nekomeowww/rc/issues/267)) ([df47065](https://github.com/nekomeowww/rc/commit/df470656b9b46fff683568475133f22568926936))
* **workspaces:** delete exec environment Secrets after start and exclude CLAUDE_CODE_* ([#64](https://github.com/nekomeowww/rc/issues/64)) ([466b324](https://github.com/nekomeowww/rc/commit/466b32463ee3715895c923905b5a71e88268544c))
* **workspaces:** do not count a cold start as idle time ([#81](https://github.com/nekomeowww/rc/issues/81)) ([edeab99](https://github.com/nekomeowww/rc/commit/edeab997acd861aa68aaef6c6f77e5796ce6b9e3))
* **workspaces:** harden start metrics, archive recovery, and unschedulable archive toleration ([#384](https://github.com/nekomeowww/rc/issues/384)) ([ea094b5](https://github.com/nekomeowww/rc/commit/ea094b59a4eb996d26e9169c83c1f7630acf4696))
* **workspaces:** include darwin in unsupported OS message and refresh Windows worker docs ([#60](https://github.com/nekomeowww/rc/issues/60)) ([bf0e847](https://github.com/nekomeowww/rc/commit/bf0e8479355e57578e950eb05ea148370576b0a7))
* **workspaces:** keep helper Pod PVC volumes RW to avoid XFS RO race ([#364](https://github.com/nekomeowww/rc/issues/364)) ([66eec0a](https://github.com/nekomeowww/rc/commit/66eec0adaffb6ee85ac9d461a805f3b49d2055c0))
* **workspaces:** list a Workspace's executions through the target index ([#58](https://github.com/nekomeowww/rc/issues/58)) ([c7dd84e](https://github.com/nekomeowww/rc/commit/c7dd84ea8bb8f7a923a725b8390282ce60eff1ac))
* **workspaces:** make archive STS sessionDuration configurable and auto-refresh expiring restore creds ([#411](https://github.com/nekomeowww/rc/issues/411)) ([975c035](https://github.com/nekomeowww/rc/commit/975c0353e98714fad0dc3a10533f77eb7bec2cc2))
* **workspaces:** map GPU requests to the controller's resource names and report unschedulable runtimes ([#245](https://github.com/nekomeowww/rc/issues/245)) ([10ca913](https://github.com/nekomeowww/rc/commit/10ca91330597b37f52eaef505a725e0fcc3fdd4b))
* **workspaces:** preserve Get NotFound error when creating Data Plane Secrets ([#103](https://github.com/nekomeowww/rc/issues/103)) ([4855c66](https://github.com/nekomeowww/rc/commit/4855c6677f9ce327b10c90212df59832aa18e33c))
* **workspaces:** remount hot Worktrees whose helper Pod exited ([#247](https://github.com/nekomeowww/rc/issues/247)) ([edd0f75](https://github.com/nekomeowww/rc/commit/edd0f7550a1ae7fc70cb57f2b2650b6cba3231bc))
* **workspaces:** replace Kata runtime Pods instead of in-place resize ([#408](https://github.com/nekomeowww/rc/issues/408)) ([8294cf5](https://github.com/nekomeowww/rc/commit/8294cf515ffa874b57b9cad77a106341a0d92df0))
* **workspaces:** report the generation a Workspace reconcile read ([#238](https://github.com/nekomeowww/rc/issues/238)) ([61dddeb](https://github.com/nekomeowww/rc/commit/61dddebd5fb395cdbae65971a83bed2ed93fcae2))
* **workspaces:** report WaitForFirstConsumer home storage instead of hanging ([#68](https://github.com/nekomeowww/rc/issues/68)) ([dbd90ff](https://github.com/nekomeowww/rc/commit/dbd90ffa8822c81d4a66b42f2ba541dbae692dd7))
* **workspaces:** require explicit temporary runs ([#16](https://github.com/nekomeowww/rc/issues/16)) ([7d16a48](https://github.com/nekomeowww/rc/commit/7d16a480cbbe421164cc182db741baabc8c9ea17))
* **workspaces:** skip S3 archive on unbound PVCs and stop counting transient Unschedulable as start failure ([#344](https://github.com/nekomeowww/rc/issues/344)) ([c0b20a1](https://github.com/nekomeowww/rc/commit/c0b20a171d2603785fb0a1cc1a3b3ef1f98400f8))
* **workspaces:** skip S3 archive when suspending in Restoring state ([#371](https://github.com/nekomeowww/rc/issues/371)) ([e6bf279](https://github.com/nekomeowww/rc/commit/e6bf27928ac2259f847884fae293a40513b075dc))
* **worktrees:** restore missing fi in checkout script ([#447](https://github.com/nekomeowww/rc/issues/447)) ([63b9750](https://github.com/nekomeowww/rc/commit/63b9750c4f76fce4c70c3768e75ed8a4bdfaa7cc))


### Performance Improvements

* **docker,workspaces:** cut first-docker boot to ~2.2s and warm wake by ~4-5s ([#347](https://github.com/nekomeowww/rc/issues/347)) ([f32fd4a](https://github.com/nekomeowww/rc/commit/f32fd4aefe1df78c2cb1650116d4e271acdd10ce))
* **exec:** return as soon as the process exits and stop serializing reconciles ([#75](https://github.com/nekomeowww/rc/issues/75)) ([53e355f](https://github.com/nekomeowww/rc/commit/53e355faa7a2b1573af3f5493747a605cb74f7ae))
* **platform:** use Kubernetes ImageVolume for rc-kube binary injection ([#459](https://github.com/nekomeowww/rc/issues/459)) ([0e9d0fe](https://github.com/nekomeowww/rc/commit/0e9d0feebe5c95155334abe9adca24f0c9002142))
* **pods:** disable service links on archive helpers and set OnRootMismatch on needy ([#449](https://github.com/nekomeowww/rc/issues/449)) ([150daa9](https://github.com/nekomeowww/rc/commit/150daa9a74b41b80f20a78320cc4f8be066c1ead))
* **rcctl:** share one connection and skip API discovery ([#79](https://github.com/nekomeowww/rc/issues/79)) ([a35c626](https://github.com/nekomeowww/rc/commit/a35c626124f832a4b40c7635d4dd764fe20ca73e))
* **workspaces:** add progressive ext4-block archive and restore format ([#419](https://github.com/nekomeowww/rc/issues/419)) ([a6a779e](https://github.com/nekomeowww/rc/commit/a6a779e000611d06fe7de04f64a539f8d9d3e344))
* **workspaces:** eliminate warm-wake exec probes, lazy DinD startup gating, and blockdev forks ([#418](https://github.com/nekomeowww/rc/issues/418)) ([5841cbb](https://github.com/nekomeowww/rc/commit/5841cbbeecd9af8166c4e746a19d6702d33ac779))
* **workspaces:** kopia tmpfs/cache tuning and progressive standalone runc restore Job ([#416](https://github.com/nekomeowww/rc/issues/416)) ([78bdd43](https://github.com/nekomeowww/rc/commit/78bdd43ce9b0489f007f9d9e29eeabaea6955c29))
* **workspaces:** optimize warm-wake and DinD startup latency ([#417](https://github.com/nekomeowww/rc/issues/417)) ([43128a9](https://github.com/nekomeowww/rc/commit/43128a97dc4db363d382a96883cffd048f7ba1ad))
* **worktrees:** initialize checkouts in cloned roots ([#45](https://github.com/nekomeowww/rc/issues/45)) ([691d40a](https://github.com/nekomeowww/rc/commit/691d40afcd93e2e8299e4cfa1810c49ac4ed4666))


### Code Refactoring

* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57)) ([b69d714](https://github.com/nekomeowww/rc/commit/b69d714e641de24d0c1ebf1c341525a4b00859be))

## [0.53.0](https://github.com/nekomeowww/rc/compare/v0.52.2...v0.53.0) (2026-12-16)


### Features

* **helm:** add official rc Helm chart (v0.52.2) ([#463](https://github.com/nekomeowww/rc/issues/463)) ([0285dfe](https://github.com/nekomeowww/rc/commit/0285dfe6b79154e2073c72c985eafbf16bf3fc30))

## [0.52.2](https://github.com/nekomeowww/rc/compare/v0.52.1...v0.52.2) (2026-12-16)


### Bug Fixes

* **deps:** update module github.com/aws/aws-sdk-go-v2 to v1.51.0 ([#454](https://github.com/nekomeowww/rc/issues/454)) ([344afc7](https://github.com/nekomeowww/rc/commit/344afc79710136fff70a2d87278566c4ef288d08))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.38.0 ([#455](https://github.com/nekomeowww/rc/issues/455)) ([c82f8ea](https://github.com/nekomeowww/rc/commit/c82f8ea2b9d5e762f45483ce1c6c381f44def4de))
* **deps:** update module github.com/spiffe/go-spiffe/v2 to v2.11.0 ([#456](https://github.com/nekomeowww/rc/issues/456)) ([9613d4c](https://github.com/nekomeowww/rc/commit/9613d4cdcdc99635eaedc47da3e8b3a815a60534))
* **deps:** update module golang.org/x/crypto to v0.62.0 ([#457](https://github.com/nekomeowww/rc/issues/457)) ([a8637a3](https://github.com/nekomeowww/rc/commit/a8637a3a4c99e5d88d253f74845c5b6d9c4eb080))
* **rckube,datad:** prevent Data Plane backpressure byte drops and bound heap log retention ([#448](https://github.com/nekomeowww/rc/issues/448)) ([e13547a](https://github.com/nekomeowww/rc/commit/e13547a384f2bdf2f7decd6cf021814abff962a2))
* **warmpool:** apply manager config rollouts and support Block home PVCs ([#450](https://github.com/nekomeowww/rc/issues/450)) ([501793a](https://github.com/nekomeowww/rc/commit/501793a9fb6b6bdf5390a2a8cbb3e8ddfb6383f9))
* **worktrees:** restore missing fi in checkout script ([#447](https://github.com/nekomeowww/rc/issues/447)) ([63b9750](https://github.com/nekomeowww/rc/commit/63b9750c4f76fce4c70c3768e75ed8a4bdfaa7cc))


### Performance Improvements

* **platform:** use Kubernetes ImageVolume for rc-kube binary injection ([#459](https://github.com/nekomeowww/rc/issues/459)) ([0e9d0fe](https://github.com/nekomeowww/rc/commit/0e9d0feebe5c95155334abe9adca24f0c9002142))
* **pods:** disable service links on archive helpers and set OnRootMismatch on needy ([#449](https://github.com/nekomeowww/rc/issues/449)) ([150daa9](https://github.com/nekomeowww/rc/commit/150daa9a74b41b80f20a78320cc4f8be066c1ead))

## [0.52.1](https://github.com/nekomeowww/rc/compare/v0.52.0...v0.52.1) (2026-12-15)


### Bug Fixes

* **rcctl:** treat DockerVolumeProvisioning and Restoring as transient readiness reasons ([#443](https://github.com/nekomeowww/rc/issues/443)) ([e1a79ef](https://github.com/nekomeowww/rc/commit/e1a79ef42b4044da162b92f26baead1ecdc1a261))

## [0.52.0](https://github.com/nekomeowww/rc/compare/v0.51.1...v0.52.0) (2026-12-15)


### Features

* **images:** add block-archive image for ext4-block archive/restore ([#434](https://github.com/nekomeowww/rc/issues/434)) ([7d377e8](https://github.com/nekomeowww/rc/commit/7d377e8b70b10277b38a6a143c0131bab8e361b1))
* **managerconfig,rcctl:** add resource-shaped defaults with when rules and rcctl flags ([#436](https://github.com/nekomeowww/rc/issues/436)) ([0f51dad](https://github.com/nekomeowww/rc/commit/0f51dad30bca547748ded2a00d406f94c9d5c472))


### Bug Fixes

* **metrics:** avoid recording stale Ready=False LastTransitionTime as suspend duration ([#435](https://github.com/nekomeowww/rc/issues/435)) ([faeadcc](https://github.com/nekomeowww/rc/commit/faeadcc3008d71d345d13af15e1b1fe24e916af6))

## [0.51.1](https://github.com/nekomeowww/rc/compare/v0.51.0...v0.51.1) (2026-12-15)


### Bug Fixes

* **archive:** bound Kopia metadata cache, disable file logs, and expose tmpfs/cache config ([#431](https://github.com/nekomeowww/rc/issues/431)) ([49461bb](https://github.com/nekomeowww/rc/commit/49461bbe6f0bbbef9a2fa3f7bd09934fe9a0012f))

## [0.51.0](https://github.com/nekomeowww/rc/compare/v0.50.1...v0.51.0) (2026-12-15)


### Features

* **workspaces:** add PodLevelResources and WorkspaceWarmPool support ([#420](https://github.com/nekomeowww/rc/issues/420)) ([d0fa3b4](https://github.com/nekomeowww/rc/commit/d0fa3b4e85732b31a67cb24342c09c238908c2f6))


### Bug Fixes

* **deps:** update aws-sdk-go-v2 monorepo ([#424](https://github.com/nekomeowww/rc/issues/424)) ([9f5380b](https://github.com/nekomeowww/rc/commit/9f5380b406bd71060bc621647059cc6a2c634904))
* **deps:** update github.com/tailscale/hujson digest to 8cf2fc3 ([#422](https://github.com/nekomeowww/rc/issues/422)) ([501dfc7](https://github.com/nekomeowww/rc/commit/501dfc73a11a077f23ca4342ee93751a6c3be6d5))
* **deps:** update module github.com/aws/aws-sdk-go-v2/service/s3 to v1.119.0 ([#428](https://github.com/nekomeowww/rc/issues/428)) ([5b2ca39](https://github.com/nekomeowww/rc/commit/5b2ca394cbe69bb954778e1dd96019c13fe5b215))
* **deps:** update module github.com/labstack/echo/v5 to v5.5.0 ([#413](https://github.com/nekomeowww/rc/issues/413)) ([b5f9b2b](https://github.com/nekomeowww/rc/commit/b5f9b2b791203eee2ebefe5886ad7842df98a1a8))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.37.0 ([#414](https://github.com/nekomeowww/rc/issues/414)) ([c659b99](https://github.com/nekomeowww/rc/commit/c659b9967cd593a1814b76c0e70ef4909c0ba525))
* **workspaces:** make archive STS sessionDuration configurable and auto-refresh expiring restore creds ([#411](https://github.com/nekomeowww/rc/issues/411)) ([975c035](https://github.com/nekomeowww/rc/commit/975c0353e98714fad0dc3a10533f77eb7bec2cc2))


### Performance Improvements

* **workspaces:** add progressive ext4-block archive and restore format ([#419](https://github.com/nekomeowww/rc/issues/419)) ([a6a779e](https://github.com/nekomeowww/rc/commit/a6a779e000611d06fe7de04f64a539f8d9d3e344))
* **workspaces:** eliminate warm-wake exec probes, lazy DinD startup gating, and blockdev forks ([#418](https://github.com/nekomeowww/rc/issues/418)) ([5841cbb](https://github.com/nekomeowww/rc/commit/5841cbbeecd9af8166c4e746a19d6702d33ac779))
* **workspaces:** kopia tmpfs/cache tuning and progressive standalone runc restore Job ([#416](https://github.com/nekomeowww/rc/issues/416)) ([78bdd43](https://github.com/nekomeowww/rc/commit/78bdd43ce9b0489f007f9d9e29eeabaea6955c29))
* **workspaces:** optimize warm-wake and DinD startup latency ([#417](https://github.com/nekomeowww/rc/issues/417)) ([43128a9](https://github.com/nekomeowww/rc/commit/43128a97dc4db363d382a96883cffd048f7ba1ad))

## [0.50.1](https://github.com/nekomeowww/rc/compare/v0.50.0...v0.50.1) (2026-12-14)


### Bug Fixes

* **workspaces:** replace Kata runtime Pods instead of in-place resize ([#408](https://github.com/nekomeowww/rc/issues/408)) ([8294cf5](https://github.com/nekomeowww/rc/commit/8294cf515ffa874b57b9cad77a106341a0d92df0))

## [0.50.0](https://github.com/nekomeowww/rc/compare/v0.49.0...v0.50.0) (2026-12-14)


### Features

* **manager:** support matchRuntimeClasses, rollouts.lxcfsDir, and CEL when rules ([#403](https://github.com/nekomeowww/rc/issues/403)) ([a7595c0](https://github.com/nekomeowww/rc/commit/a7595c0fc04275e93413f5e2be7ca7d882a5e06e))


### Bug Fixes

* **deps:** migrate cel-go import path to cel.dev/cel-go v0.32.0 ([#405](https://github.com/nekomeowww/rc/issues/405)) ([f51119b](https://github.com/nekomeowww/rc/commit/f51119b921a7184a9f74f4eb061bd25d2336a1e0))

## [0.49.0](https://github.com/nekomeowww/rc/compare/v0.48.0...v0.49.0) (2026-12-14)


### Features

* **manager:** harden ConfigMap hot reload and add progressive rollouts ([#397](https://github.com/nekomeowww/rc/issues/397)) ([8c17514](https://github.com/nekomeowww/rc/commit/8c17514f1bb9aa3b0062f1eee53e6e037007c972))

## [0.48.0](https://github.com/nekomeowww/rc/compare/v0.47.0...v0.48.0) (2026-12-14)


### Features

* **envd:** add E2B-compatible GET /metrics endpoint ([#381](https://github.com/nekomeowww/rc/issues/381)) ([979dc56](https://github.com/nekomeowww/rc/commit/979dc56cd676f3c5e72f5dea6b1da69f9ab0ffa3))
* **images:** install agent-browser and Chromium in Linux workspace runners ([#389](https://github.com/nekomeowww/rc/issues/389)) ([56b5007](https://github.com/nekomeowww/rc/commit/56b50079a45f8a81edd066b6fd29700890fecade))
* **rc-kube:** add cgroupfs OOM watcher and diagnostics CLI ([#380](https://github.com/nekomeowww/rc/issues/380)) ([3434b5a](https://github.com/nekomeowww/rc/commit/3434b5a872cf35fe08a56a6dd4b8bd0dd84a366b))
* **workspaces:** expose archive & runtime image/pull/env/resource options ([#390](https://github.com/nekomeowww/rc/issues/390)) ([df45314](https://github.com/nekomeowww/rc/commit/df453149d260c9bb7c86aab3b7e7ee9463ce265e))
* **workspaces:** support Block-mode home PVC (virtio-blk) via podvolume & blockdev ([#385](https://github.com/nekomeowww/rc/issues/385)) ([235d9b1](https://github.com/nekomeowww/rc/commit/235d9b1acca018a41056b033be060495e7438ec0))


### Bug Fixes

* **deps:** update go patch dependencies ([#392](https://github.com/nekomeowww/rc/issues/392)) ([7b8fd8f](https://github.com/nekomeowww/rc/commit/7b8fd8f0f0deffe32b27af14d1f4e97e729fd507))

## [0.47.0](https://github.com/nekomeowww/rc/compare/v0.46.0...v0.47.0) (2026-12-13)


### Features

* **images:** install jq in the Linux workspace runners ([#382](https://github.com/nekomeowww/rc/issues/382)) ([c7b1fa4](https://github.com/nekomeowww/rc/commit/c7b1fa443768700c1e568143657dc89baa8cfb57))
* **rc-kube:** track managed service lifecycle and restart status ([#379](https://github.com/nekomeowww/rc/issues/379)) ([4d84d5b](https://github.com/nekomeowww/rc/commit/4d84d5b98677abc7788e1c16f70191c77a36c9d0))


### Bug Fixes

* **workspaces,datad:** widen start timeout to 1h and track in-flight dataplane activity ([#383](https://github.com/nekomeowww/rc/issues/383)) ([7ac0887](https://github.com/nekomeowww/rc/commit/7ac0887d8ac7af8b89000ced5faedf6c877c4ed7))
* **workspaces:** harden start metrics, archive recovery, and unschedulable archive toleration ([#384](https://github.com/nekomeowww/rc/issues/384)) ([ea094b5](https://github.com/nekomeowww/rc/commit/ea094b59a4eb996d26e9169c83c1f7630acf4696))

## [0.46.0](https://github.com/nekomeowww/rc/compare/v0.45.1...v0.46.0) (2026-12-12)


### Features

* **images:** move Linux cache and pnpm store under /home/agent/.cache ([#375](https://github.com/nekomeowww/rc/issues/375)) ([cb791bd](https://github.com/nekomeowww/rc/commit/cb791bd396b168750eb1791a789fe2fe74d02ef3))


### Bug Fixes

* **deps:** update k8s.io/utils digest to 0fdc4ec ([#373](https://github.com/nekomeowww/rc/issues/373)) ([c3cb36d](https://github.com/nekomeowww/rc/commit/c3cb36d92e5cc71a8360bbd22354127a3670a0f5))

## [0.45.1](https://github.com/nekomeowww/rc/compare/v0.45.0...v0.45.1) (2026-12-12)


### Bug Fixes

* **deps:** update deps.dev/util/semver digest to d305aa4 ([#359](https://github.com/nekomeowww/rc/issues/359)) ([5ad1871](https://github.com/nekomeowww/rc/commit/5ad1871f2bf12d86f34647f2dddc94f8f86025b4))
* **deps:** update go patch dependencies ([#355](https://github.com/nekomeowww/rc/issues/355)) ([d9a8492](https://github.com/nekomeowww/rc/commit/d9a84927d2f038688a9b023b2a8c05ea237b044f))
* **deps:** update golang.org/x dependencies ([#356](https://github.com/nekomeowww/rc/issues/356)) ([0bd19c1](https://github.com/nekomeowww/rc/commit/0bd19c132eb8e2a8f297360e9d7c55754f89fc01))
* **deps:** update grpc and protobuf dependencies ([#357](https://github.com/nekomeowww/rc/issues/357)) ([7fac8a7](https://github.com/nekomeowww/rc/commit/7fac8a772b749e8c9f19e78ef98046044527855e))
* **deps:** update module github.com/moby/sys/mountinfo to v0.8.0 ([#358](https://github.com/nekomeowww/rc/issues/358)) ([80349e5](https://github.com/nekomeowww/rc/commit/80349e5989bf4fee188d1d0268332090ba139ac1))
* **workspaces:** skip S3 archive when suspending in Restoring state ([#371](https://github.com/nekomeowww/rc/issues/371)) ([e6bf279](https://github.com/nekomeowww/rc/commit/e6bf27928ac2259f847884fae293a40513b075dc))

## [0.45.0](https://github.com/nekomeowww/rc/compare/v0.44.1...v0.45.0) (2026-12-12)


### Features

* **docker:** bump bundled @openai/codex to 0.177.3 ([#366](https://github.com/nekomeowww/rc/issues/366)) ([abe7273](https://github.com/nekomeowww/rc/commit/abe7273eb52143bbb6700ee4d2d1e436e67b7276))

## [0.44.1](https://github.com/nekomeowww/rc/compare/v0.44.0...v0.44.1) (2026-12-12)


### Bug Fixes

* **workspaces:** keep helper Pod PVC volumes RW to avoid XFS RO race ([#364](https://github.com/nekomeowww/rc/issues/364)) ([66eec0a](https://github.com/nekomeowww/rc/commit/66eec0adaffb6ee85ac9d461a805f3b49d2055c0))

## [0.44.0](https://github.com/nekomeowww/rc/compare/v0.43.0...v0.44.0) (2026-12-11)


### Features

* **dataplane:** support SPIFFE Filesystem Delivery and PodCertificate projected volumes ([#349](https://github.com/nekomeowww/rc/issues/349)) ([0732265](https://github.com/nekomeowww/rc/commit/0732265a8872a6973b1ab499df475bc9cd922f8a))


### Bug Fixes

* **platform:** pre-create home mount parent dirs as runner user ([#362](https://github.com/nekomeowww/rc/issues/362)) ([a117a84](https://github.com/nekomeowww/rc/commit/a117a8427d024f36452891c1348abfdd58d1dae1))

## [0.43.0](https://github.com/nekomeowww/rc/compare/v0.42.0...v0.43.0) (2026-12-11)


### ⚠ BREAKING CHANGES

* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71))
* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34))

### Features

* add doctor and safe prune commands ([#55](https://github.com/nekomeowww/rc/issues/55)) ([7444575](https://github.com/nekomeowww/rc/commit/74445755434df4406a9d76a0e890f03199cfdfd5))
* add JavaScript tooling to Codex image ([#11](https://github.com/nekomeowww/rc/issues/11)) ([dabce92](https://github.com/nekomeowww/rc/commit/dabce925e2da4fffd5ed46b0150d13cd82844e1f))
* add persistent agent workspaces ([68e3d23](https://github.com/nekomeowww/rc/commit/68e3d23025c4732d7d809ed6d88e098d51775f36))
* add workspace execution retention and transcript cleanup ([#54](https://github.com/nekomeowww/rc/issues/54)) ([12b11f2](https://github.com/nekomeowww/rc/commit/12b11f2995765f12aaebd079737aaa937c34e62e))
* add workspace lifecycle retention ([#53](https://github.com/nekomeowww/rc/issues/53)) ([bcc37b3](https://github.com/nekomeowww/rc/commit/bcc37b356757d56509f4cf324ae1faa6f4ce8233))
* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **credentials:** project native SSH config ([#3](https://github.com/nekomeowww/rc/issues/3)) ([404645a](https://github.com/nekomeowww/rc/commit/404645accd6f019374e01290378329dd008685b6))
* **datad:** add configurable CORS support to HTTP Data Plane Gateway ([#138](https://github.com/nekomeowww/rc/issues/138)) ([83916e0](https://github.com/nekomeowww/rc/commit/83916e020f868b9b26480dd4e67a64a7a1437ea3))
* **datad:** add mTLS SSH data plane, TLS SNI listener, and gRPC auth plugin ([#123](https://github.com/nekomeowww/rc/issues/123)) ([86f42d0](https://github.com/nekomeowww/rc/commit/86f42d0f5dab0d35a93ca6563566e73d69eae748))
* **datad:** add per-IP rate limiting and smooth bandwidth shaping to gateway ([#140](https://github.com/nekomeowww/rc/issues/140)) ([add04e0](https://github.com/nekomeowww/rc/commit/add04e0faf79af7fd229991c41355a2e90fa11d1))
* **datad:** unify external gRPC auth for SSH, execd, and E2B ([#137](https://github.com/nekomeowww/rc/issues/137)) ([80382f1](https://github.com/nekomeowww/rc/commit/80382f1fd8cf743fd8abf4f04ceb9de7dba45cca))
* **dataplane:** add execd & envd Workspace Data Plane, mTLS gateway, and SDK conformance E2E ([#100](https://github.com/nekomeowww/rc/issues/100)) ([835c20c](https://github.com/nekomeowww/rc/commit/835c20c6d9b7f270fb10f0d14e18f51f9986fefe))
* **dataplane:** replace self-managed CA with SPIFFE/SPIRE mTLS ([#284](https://github.com/nekomeowww/rc/issues/284)) ([a479116](https://github.com/nekomeowww/rc/commit/a47911649d85fab418393d1d5f080614c13eb0fe))
* define credential ([1c480e7](https://github.com/nekomeowww/rc/commit/1c480e70fc6e8b140442ca1b9fe2b8ab61c4166c))
* **detect:** add toolchain detection, shared formats, and tool managers ([#195](https://github.com/nekomeowww/rc/issues/195)) ([3fde345](https://github.com/nekomeowww/rc/commit/3fde34557b748ab2513581ad4a0ca382528d510e))
* **devcontainer:** model devcontainer.json and Dev Container Features ([#201](https://github.com/nekomeowww/rc/issues/201)) ([84aa347](https://github.com/nekomeowww/rc/commit/84aa34772f5d02e691d6394a907b462ee651f5f2))
* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))
* **enva:** add a tar package that extracts archives safely ([#215](https://github.com/nekomeowww/rc/issues/215)) ([618efb0](https://github.com/nekomeowww/rc/commit/618efb00f8c6d5b44523249a818fb6c6b19750fc))
* **enva:** add an OCI registry client ([#217](https://github.com/nekomeowww/rc/issues/217)) ([f7c1a43](https://github.com/nekomeowww/rc/commit/f7c1a433086c882f14d2bd2d123870d0695825d4))
* **enva:** add fspath, validated slash path values ([#254](https://github.com/nekomeowww/rc/issues/254)) ([2de9826](https://github.com/nekomeowww/rc/commit/2de9826414ea6f72dee5271e40b6bb66fa5830ed))
* **enva:** add helpers to redact secrets, copy files, and merge env ([#214](https://github.com/nekomeowww/rc/issues/214)) ([8a57347](https://github.com/nekomeowww/rc/commit/8a57347654be9560c3827186a9c895f84d1814db))
* **enva:** add the build report and progress events ([#216](https://github.com/nekomeowww/rc/issues/216)) ([e7404e8](https://github.com/nekomeowww/rc/commit/e7404e8782d177632ae02733d1f44cba497f3fd4))
* **enva:** add the steps, package installers, and overlay builders ([#219](https://github.com/nekomeowww/rc/issues/219)) ([c2cdc95](https://github.com/nekomeowww/rc/commit/c2cdc9525c67e72feee9b7d8e0756b80e845efb3))
* **enva:** build EnvSpecs in place in three stages ([#167](https://github.com/nekomeowww/rc/issues/167)) ([2b0ce12](https://github.com/nekomeowww/rc/commit/2b0ce120baf7d298efab33d8146603666cd60371))
* **enva:** fetch Dev Container Features from OCI registries ([#218](https://github.com/nekomeowww/rc/issues/218)) ([780eebc](https://github.com/nekomeowww/rc/commit/780eebc8e2e5bb26078b33c4ba1a8b9c0e4a7107))
* **enva:** install mise tools and mise overlays from their config files ([#233](https://github.com/nekomeowww/rc/issues/233)) ([9775085](https://github.com/nekomeowww/rc/commit/9775085291e3d28c0de13c3786a00083d3368973))
* **enva:** plan units with input digests and install them into given paths ([#240](https://github.com/nekomeowww/rc/issues/240)) ([283c536](https://github.com/nekomeowww/rc/commit/283c5363f79e0c30ea7da33165b4c1988cb43ef1))
* **enva:** propose an EnvSpec from the files an edit session changed ([#220](https://github.com/nekomeowww/rc/issues/220)) ([b9f5876](https://github.com/nekomeowww/rc/commit/b9f58763def116346294bf81d3190f9073255b15))
* **enva:** replay an EnvSpec on any host and describe runs with builder.Config ([#221](https://github.com/nekomeowww/rc/issues/221)) ([16ee8b0](https://github.com/nekomeowww/rc/commit/16ee8b0432ea2b40958c84e0614a8295f0284cdc))
* **envcache:** key environment cache units and lay out their artifacts ([#241](https://github.com/nekomeowww/rc/issues/241)) ([47cb973](https://github.com/nekomeowww/rc/commit/47cb97392506f25cc39ef01b35061483c1def4aa))
* **envspec:** add the EnvSpec v1 enums ([#196](https://github.com/nekomeowww/rc/issues/196)) ([628010e](https://github.com/nekomeowww/rc/commit/628010e21f945cd26aa91a406b7277ce796e9a07))
* **envspec:** add the EnvSpec v1 types and strict decoding ([#197](https://github.com/nekomeowww/rc/issues/197)) ([b6b30de](https://github.com/nekomeowww/rc/commit/b6b30deb839b210a2dd1b1016e79ab89aa20b7ee))
* **envspec:** build an EnvSpec from toolchain detection results ([#208](https://github.com/nekomeowww/rc/issues/208)) ([13b0085](https://github.com/nekomeowww/rc/commit/13b00854bcbb8b90bb5ac59d24bd07447749f632))
* **envspec:** compute EnvSpec build keys and content hashes ([#200](https://github.com/nekomeowww/rc/issues/200)) ([5ba148e](https://github.com/nekomeowww/rc/commit/5ba148e39af62295bdddae355a09b8193a644ee6))
* **envspec:** convert devcontainer.json into an EnvSpec ([#206](https://github.com/nekomeowww/rc/issues/206)) ([758622a](https://github.com/nekomeowww/rc/commit/758622a1d7429e1831f64f67af389ad9c3361531))
* **envspec:** export the EnvSpec v1 JSON Schema ([#198](https://github.com/nekomeowww/rc/issues/198)) ([1a40adb](https://github.com/nekomeowww/rc/commit/1a40adb4ed55873aa271eef35667fc5ff7ddcee6))
* **envspec:** validate EnvSpecs field by field ([#199](https://github.com/nekomeowww/rc/issues/199)) ([5a5c521](https://github.com/nekomeowww/rc/commit/5a5c5215b0fb281117eae9ba560d0eee5be71412))
* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71)) ([29d5fb7](https://github.com/nekomeowww/rc/commit/29d5fb7273ae62d7f6b744acf60c11c6578a3898))
* **fslayer:** capture root filesystem changes as an OCI layer ([#165](https://github.com/nekomeowww/rc/issues/165)) ([21f7460](https://github.com/nekomeowww/rc/commit/21f7460a6daa86e5bb4cda95c995ece31c7fbccb))
* **images:** add Antigravity CLI (agy) runner image variant ([#155](https://github.com/nekomeowww/rc/issues/155)) ([8f544ad](https://github.com/nekomeowww/rc/commit/8f544ad5b3da643ed70422a1735c86bb49358fba))
* **images:** add Claude Code runner image variant ([#153](https://github.com/nekomeowww/rc/issues/153)) ([0cf507c](https://github.com/nekomeowww/rc/commit/0cf507c15726111cdd3fb5ca1161c951eaf719be))
* **images:** add native build toolchains ([#25](https://github.com/nekomeowww/rc/issues/25)) ([f052c91](https://github.com/nekomeowww/rc/commit/f052c916bfc9e982bf4eea007e8821c091a5ba17))
* **images:** add runner-agents image bundling Claude Code, Codex, and agy ([#190](https://github.com/nekomeowww/rc/issues/190)) ([508c38c](https://github.com/nekomeowww/rc/commit/508c38c9e28a589e96c6a40236645541229a521c))
* **images:** add tmux to the Linux runner images ([#89](https://github.com/nekomeowww/rc/issues/89)) ([d3bf630](https://github.com/nekomeowww/rc/commit/d3bf630c66a7f86a80a1a25b0513a6c6dbc32b33))
* **images:** add Wayland runner runtime ([#7](https://github.com/nekomeowww/rc/issues/7)) ([fa1651a](https://github.com/nekomeowww/rc/commit/fa1651a410d1b9fb7e1e08b87b1e83afdb48d70f))
* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))
* isolate persistent volume claim identities ([#49](https://github.com/nekomeowww/rc/issues/49)) ([9d6872c](https://github.com/nekomeowww/rc/commit/9d6872cce809c6ac1396dda1eed4a60480d45e99))
* **jcs:** add RFC 8785 JSON canonicalization ([#194](https://github.com/nekomeowww/rc/issues/194)) ([f6f8c87](https://github.com/nekomeowww/rc/commit/f6f8c87c9555eff9e3aa68b294583340fd179f55))
* make worktree clone storage recoverable ([#50](https://github.com/nekomeowww/rc/issues/50)) ([6bd3561](https://github.com/nekomeowww/rc/commit/6bd35613886037afa67c45b50616994dfd13ef8c))
* make Worktree lifecycle operations safe ([#14](https://github.com/nekomeowww/rc/issues/14)) ([b9649ae](https://github.com/nekomeowww/rc/commit/b9649ae01e2ba1417c23fd2321490837f9d6c9bf))
* manage generated worktree ownership ([#51](https://github.com/nekomeowww/rc/issues/51)) ([1d168a8](https://github.com/nekomeowww/rc/commit/1d168a8dba5bec69635b75b1796527bdee5c48bd))
* **metrics:** add OTel-compliant workspace and datad gateway metrics ([#263](https://github.com/nekomeowww/rc/issues/263)) ([616cdd0](https://github.com/nekomeowww/rc/commit/616cdd0936afa59e2ddd54c960a37fffaa7fad89))
* **needy:** add rc's needy helpers ([#92](https://github.com/nekomeowww/rc/issues/92)) ([8ce60c9](https://github.com/nekomeowww/rc/commit/8ce60c9a0076b3093769368eaa950c53189d70ee))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))
* **pkg:** add pkg/apierrors and execd/envd protocol error mappers ([#128](https://github.com/nekomeowww/rc/issues/128)) ([86706d8](https://github.com/nekomeowww/rc/commit/86706d8427dfb79d4eec912333f64b9afa1a3fb7))
* **pkg:** add pkg/echox generic Response wrapper and route Register ([#130](https://github.com/nekomeowww/rc/issues/130)) ([8e2e62d](https://github.com/nekomeowww/rc/commit/8e2e62d7ee30ec9fdad68b1d32edd15093ce1514))
* **pkg:** add pkg/syncx concurrency primitives (Semaphore, Queue, Poller) ([#129](https://github.com/nekomeowww/rc/issues/129)) ([438bed5](https://github.com/nekomeowww/rc/commit/438bed51df6749b427a9a84aa8e6c75f8d6c8a01))
* **rc-kube:** apply and build environments, and snapshot edit sessions ([#225](https://github.com/nekomeowww/rc/issues/225)) ([c1b5361](https://github.com/nekomeowww/rc/commit/c1b536141252051b172cd0bb74d6cfc617681940))
* **rc-kube:** write activation scripts and rc-env for per-shell environment switching ([#224](https://github.com/nekomeowww/rc/issues/224)) ([2404777](https://github.com/nekomeowww/rc/commit/24047771b0cd725b703dd867a24f6b3f7d5ca665))
* **rc:** add repository and worktree resources ([5a548a4](https://github.com/nekomeowww/rc/commit/5a548a4976fa4dd9e7bd8ae178aa5e3f00de0755))
* **rcctl:** add --label, Workspace CPU and memory flags, and multi-Worktree mounts ([#236](https://github.com/nekomeowww/rc/issues/236)) ([c76233e](https://github.com/nekomeowww/rc/commit/c76233ec43abf005c8d97694f636f5c486a68f20))
* **rcctl:** add cp for files and directories in a running Workspace ([#73](https://github.com/nekomeowww/rc/issues/73)) ([cd0bb27](https://github.com/nekomeowww/rc/commit/cd0bb27828345a4fa4baf04ee73c18de27253b45))
* **rcctl:** add npm registry shortcut ([#24](https://github.com/nekomeowww/rc/issues/24)) ([0b4db26](https://github.com/nekomeowww/rc/commit/0b4db26715ab91b3e7e1e1696f42f8f4aa32a561))
* **rcctl:** create mountless workspaces without selectors ([#1](https://github.com/nekomeowww/rc/issues/1)) ([2389c8c](https://github.com/nekomeowww/rc/commit/2389c8cefaf9c7e0e3be741006f996737619fb7d))
* **rcctl:** improve resource output ([#13](https://github.com/nekomeowww/rc/issues/13)) ([e5129f5](https://github.com/nekomeowww/rc/commit/e5129f5531d7122422a6aea68c9aab6563cb6a03))
* **rcctl:** list processes from each running supervisor ([#70](https://github.com/nekomeowww/rc/issues/70)) ([e9f415e](https://github.com/nekomeowww/rc/commit/e9f415e1fa5f264319cd78fee755d4d7442fe0c2))
* **rcctl:** list, get, and show WorkspaceEnvironments; default create's StorageClass ([#231](https://github.com/nekomeowww/rc/issues/231)) ([08b5a9f](https://github.com/nekomeowww/rc/commit/08b5a9f5d3b68ea4aeb034c95b7ef048ef825ee9))
* **rcctl:** review and commit the files of edit sessions, build Environments from EnvSpecs, and create multi-environment Workspaces ([#227](https://github.com/nekomeowww/rc/issues/227)) ([9a6f60f](https://github.com/nekomeowww/rc/commit/9a6f60f10f7e98406f77818267861beebe277f51))
* **rcctl:** support GPU resource flags ([#2](https://github.com/nekomeowww/rc/issues/2)) ([8077fd4](https://github.com/nekomeowww/rc/commit/8077fd478d1cf8ed980a97a28b5eb945ac186d7b))
* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **rckube:** add enva stacking, env export, JSON output, and error hints ([#281](https://github.com/nekomeowww/rc/issues/281)) ([0fffa91](https://github.com/nekomeowww/rc/commit/0fffa91aa87c4f3813372adb030fcaf02566813c))
* **rckube:** record process history in the supervisor ([#69](https://github.com/nekomeowww/rc/issues/69)) ([57d7440](https://github.com/nekomeowww/rc/commit/57d7440717fb37afab66ca1cc328a2fecd933c20))
* **rckube:** replace rc-env shell function with enva CLI ([#279](https://github.com/nekomeowww/rc/issues/279)) ([f2ced7b](https://github.com/nekomeowww/rc/commit/f2ced7b7d178431148cf810425fdb8e46123b2ba))
* release ([4273a51](https://github.com/nekomeowww/rc/commit/4273a5111ea6afbc8a13928b51a21c14e9b84c6f))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34)) ([40475e3](https://github.com/nekomeowww/rc/commit/40475e36a883cf033e7a67f7ce27f756580d2b50))
* **repositories:** add explicit Repository sync ([#44](https://github.com/nekomeowww/rc/issues/44)) ([50f37df](https://github.com/nekomeowww/rc/commit/50f37dfcdc5e6979ee31c68c1d2ec8cc3055a61a))
* **repositories:** name failed submodules and add failurePolicy Continue ([#66](https://github.com/nekomeowww/rc/issues/66)) ([3cc21b8](https://github.com/nekomeowww/rc/commit/3cc21b81c385014b46d7d360563d07ceb67f13ce))
* run needy Actors and executor Workspaces from the manager ([#96](https://github.com/nekomeowww/rc/issues/96)) ([45f498d](https://github.com/nekomeowww/rc/commit/45f498df6b60906d2b29d5386e10b645513ec6fb))
* **runner:** include common development tools ([a01a3db](https://github.com/nekomeowww/rc/commit/a01a3dba004fb702f7991d28f2d7f0700002fa3c))
* **runner:** include GitHub CLI ([#40](https://github.com/nekomeowww/rc/issues/40)) ([60dbf8c](https://github.com/nekomeowww/rc/commit/60dbf8cceeab1836abef19e879e8a32bcb5bc3a4))
* **runner:** include LobeHub CLI ([5456961](https://github.com/nekomeowww/rc/commit/5456961735ce15cc80db0d51417a25f915d3e3ec))
* **runner:** include Playwright Chromium dependencies ([17769f9](https://github.com/nekomeowww/rc/commit/17769f9d223086354d04886f650d3e6bb97bc0f5))
* **skills:** add rc workflow skills ([#21](https://github.com/nekomeowww/rc/issues/21)) ([29f0483](https://github.com/nekomeowww/rc/commit/29f0483f159a9c692e92a530d7d360334a35683e))
* support registering gh cli credential ([edde117](https://github.com/nekomeowww/rc/commit/edde11760d3dfc47c005e0db2280a1683a816472))
* support Windows repository and worktree mounts ([#33](https://github.com/nekomeowww/rc/issues/33)) ([f392f92](https://github.com/nekomeowww/rc/commit/f392f92e8d6d33df66730ba57438903108413c1c))
* **telemetry:** add OpenTelemetry SDK, traceparent, Echo v5, otelhttp, and otelgrpc integration ([#260](https://github.com/nekomeowww/rc/issues/260)) ([be76008](https://github.com/nekomeowww/rc/commit/be760083dbc2a5f2a3b661ba31985e58066fcd22))
* **tlsmux:** support pre-TLS plaintext SSH multiplexing on unified port ([#146](https://github.com/nekomeowww/rc/issues/146)) ([0a4157b](https://github.com/nekomeowww/rc/commit/0a4157b4a43cd268750400d774f0ce9f321fea09))
* **toolchains:** detect language toolchains ported from railpack and new-dockerfile ([#207](https://github.com/nekomeowww/rc/issues/207)) ([54a642a](https://github.com/nekomeowww/rc/commit/54a642a3679737d6473b6487aa2c037b002e06ef))
* **workspaces:** add Darwin runtime platform support ([#28](https://github.com/nekomeowww/rc/issues/28)) ([ca2c944](https://github.com/nekomeowww/rc/commit/ca2c94475add8a9b6aceb84f36afa4cc75eb80a7))
* **workspaces:** add multi-environment Workspaces and EnvSpec-defined Environments to the API ([#222](https://github.com/nekomeowww/rc/issues/222)) ([9e173ec](https://github.com/nekomeowww/rc/commit/9e173ec8515ac52806c1dd9ac72e6f0af3d144eb))
* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** add the Actor resource ([#95](https://github.com/nekomeowww/rc/issues/95)) ([2ab117d](https://github.com/nekomeowww/rc/commit/2ab117d40f12504b31279e30f97344935fd67f59))
* **workspaces:** add Windows runtime platform support ([#18](https://github.com/nekomeowww/rc/issues/18)) ([75171af](https://github.com/nekomeowww/rc/commit/75171af6a774ba86546abbe48dd3f0b56a6e2ad3))
* **workspaces:** attach credentials during creation ([#5](https://github.com/nekomeowww/rc/issues/5)) ([f228d75](https://github.com/nekomeowww/rc/commit/f228d75635f70c408e048c9b1cbce0b7d6f48acb))
* **workspaces:** hide the Kubernetes environment without a token ([#84](https://github.com/nekomeowww/rc/issues/84)) ([9605d5e](https://github.com/nekomeowww/rc/commit/9605d5ef3f693394d906894f2faae304df1de97a))
* **workspaces:** hot mount Linux Worktrees by default ([#46](https://github.com/nekomeowww/rc/issues/46)) ([dcc03d4](https://github.com/nekomeowww/rc/commit/dcc03d47edc75f0077e40d49c9e55870b44d50f3))
* **workspaces:** inject rc-kube from the controller ([#85](https://github.com/nekomeowww/rc/issues/85)) ([5f03fe9](https://github.com/nekomeowww/rc/commit/5f03fe90aaf48570e412d8e16d0cd42cd9cdf1ce))
* **workspaces:** let a Workspace serve as a needy executor ([#93](https://github.com/nekomeowww/rc/issues/93)) ([d1ad5c5](https://github.com/nekomeowww/rc/commit/d1ad5c5ee23aeb50d779b45e2a25f1299008f2ee))
* **workspaces:** mount LXCFS files into Linux runtime Pods ([#83](https://github.com/nekomeowww/rc/issues/83)) ([d830208](https://github.com/nekomeowww/rc/commit/d8302080c39e366858ecdd19ffbee9d3785c0a07))
* **workspaces:** mount several environments and activate them per shell ([#228](https://github.com/nekomeowww/rc/issues/228)) ([0664bb4](https://github.com/nekomeowww/rc/commit/0664bb431f4dcd90352e2bfad60a745a0b89e1b5))
* **workspaces:** move blank Workspaces to a changed image at the next start ([#87](https://github.com/nekomeowww/rc/issues/87)) ([ab870be](https://github.com/nekomeowww/rc/commit/ab870becf76dd194ce8f83d4b13b48b3dcf53424))
* **workspaces:** optional network integration for needy ([#97](https://github.com/nekomeowww/rc/issues/97)) ([1ce6190](https://github.com/nekomeowww/rc/commit/1ce619071a5811c188e65b474f7df3c518eac541))
* **workspaces:** persist needy daemon synced files and merge baselines on state PVC ([#143](https://github.com/nekomeowww/rc/issues/143)) ([987476f](https://github.com/nekomeowww/rc/commit/987476f74896565e6eabe85bb18231769d948684))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))
* **workspaces:** record WorkspaceEnvironment revisions, build them from spec.envSpec, and add the env-tools image ([#226](https://github.com/nekomeowww/rc/issues/226)) ([a133c1a](https://github.com/nekomeowww/rc/commit/a133c1a74ff2d0c6163d5f4d5715d8aee2a9c09e))
* **workspaces:** run a needy daemon for each namespace's executors ([#94](https://github.com/nekomeowww/rc/issues/94)) ([43b1878](https://github.com/nekomeowww/rc/commit/43b1878beabdbbc453e5a1deff6cb4f7caeecc15))
* **workspaces:** runtime activity, maxRunDuration, resident services, Pod metadata, and AdmissionRejected ([#78](https://github.com/nekomeowww/rc/issues/78)) ([d596d67](https://github.com/nekomeowww/rc/commit/d596d67aff7d36327665a56a1663c8841ef1cd07))
* **workspaces:** streamline generated workspace startup ([f57e197](https://github.com/nekomeowww/rc/commit/f57e1970f8d1617ebb37adf79b854bf4569620dc))
* **workspaces:** support detached credential processes ([d61a4ee](https://github.com/nekomeowww/rc/commit/d61a4ee66fc7c23588a59e04779f07d977ad1917))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))
* **worktrees:** show age in kubectl output ([#15](https://github.com/nekomeowww/rc/issues/15)) ([b7fcc96](https://github.com/nekomeowww/rc/commit/b7fcc96304b2b1171630238080c6e7dbdbcfcfc7))


### Bug Fixes

* **ci:** use distinct concurrency groups in reusable image release workflows ([#157](https://github.com/nekomeowww/rc/issues/157)) ([7a9f8c8](https://github.com/nekomeowww/rc/commit/7a9f8c80453d6ed6635e6a643229ee5337073887))
* **cli:** allow owner to mount deferred Worktrees ([#42](https://github.com/nekomeowww/rc/issues/42)) ([c64b463](https://github.com/nekomeowww/rc/commit/c64b463d7397845196c0a05a629453715d2d7810))
* **controller:** preserve ready worktrees after job cleanup ([#39](https://github.com/nekomeowww/rc/issues/39)) ([9f64cc1](https://github.com/nekomeowww/rc/commit/9f64cc1a46f60b3bae8c905f2a4a54fc71e4119d))
* **controller:** prevent CreationTimestamp fallback in workspace start duration metrics ([#274](https://github.com/nekomeowww/rc/issues/274)) ([d02cdc2](https://github.com/nekomeowww/rc/commit/d02cdc29df65cfadccc68e7321c4a399d83ed228))
* **credentials:** preserve private projection permissions ([#4](https://github.com/nekomeowww/rc/issues/4)) ([92b7dc0](https://github.com/nekomeowww/rc/commit/92b7dc0c81209bb1a43234cf02f44db2101643ae))
* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update k8s.io/utils digest to 229abab ([#262](https://github.com/nekomeowww/rc/issues/262)) ([fd3a503](https://github.com/nekomeowww/rc/commit/fd3a503cd78264586a5c25e5796dc48ac0eb89f4))
* **deps:** update module github.com/docker/cli to v29.10.1+incompatible ([#230](https://github.com/nekomeowww/rc/issues/230)) ([e6e7dfa](https://github.com/nekomeowww/rc/commit/e6e7dfa66d6ce82b8b75f638274cc7aa1a3e9b5d))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.4 ([#154](https://github.com/nekomeowww/rc/issues/154)) ([274b431](https://github.com/nekomeowww/rc/commit/274b431ff7067c26cb2e9d5568dd0c24961931d0))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.35.0 ([#158](https://github.com/nekomeowww/rc/issues/158)) ([d95f3b9](https://github.com/nekomeowww/rc/commit/d95f3b9143f6bb6000b4e24a4cc919b92d4fb890))
* **deps:** update module golang.org/x/crypto to v0.59.0 ([#127](https://github.com/nekomeowww/rc/issues/127)) ([b3e558e](https://github.com/nekomeowww/rc/commit/b3e558e0cf97a1039f54ad0ac271575b134dbf33))
* **deps:** update module golang.org/x/crypto to v0.60.0 ([#242](https://github.com/nekomeowww/rc/issues/242)) ([6a4e49f](https://github.com/nekomeowww/rc/commit/6a4e49f0e89e736b7a55a41bdd25ad3666d6007a))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **deps:** update opentelemetry-go monorepo to v1.48.0 ([#265](https://github.com/nekomeowww/rc/issues/265)) ([de172b7](https://github.com/nekomeowww/rc/commit/de172b7971074efa407f4fe185e3a44d8636671e))
* **deps:** update opentelemetry-go-contrib monorepo to v0.73.0 ([#266](https://github.com/nekomeowww/rc/issues/266)) ([606a9d1](https://github.com/nekomeowww/rc/commit/606a9d18115d5c315925b57cc53a396bf9b64944))
* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))
* **enva:** avoid ETXTBSY flake in install tests ([#256](https://github.com/nekomeowww/rc/issues/256)) ([bf98c35](https://github.com/nekomeowww/rc/commit/bf98c35f06b5dbc2aadc7c7063fa7e943d99601f))
* **enva:** detect what the benchmark repositories declare ([#235](https://github.com/nekomeowww/rc/issues/235)) ([0526100](https://github.com/nekomeowww/rc/commit/0526100e3ac20e44aec5d62df8167ad88beec80a))
* **enva:** restore benchmark fixtures and keep Renovate out of testdata ([#249](https://github.com/nekomeowww/rc/issues/249)) ([2eadf6f](https://github.com/nekomeowww/rc/commit/2eadf6fd06432e7dffaef02657d318d71bf2af28))
* **exec:** pipe stdin to end of file and never lose or repeat output ([#74](https://github.com/nekomeowww/rc/issues/74)) ([734b9fc](https://github.com/nekomeowww/rc/commit/734b9fcca547a75743a196786700fb09de919264))
* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))
* **images:** allow images/packages/** in .dockerignore ([#290](https://github.com/nekomeowww/rc/issues/290)) ([c9152da](https://github.com/nekomeowww/rc/commit/c9152dad9a28e75121bd5cf7b083dbcf5bfabb72))
* **images:** correct Python 3.14.10 Windows installer SHA-256 ([2f4811a](https://github.com/nekomeowww/rc/commit/2f4811a30450873aec6c5c45094293ff7b3f48e2))
* **images:** decode byte[] responses when reading upstream SHA-256 lists on Windows ([56a4c2a](https://github.com/nekomeowww/rc/commit/56a4c2ae51c6203f1b944026f8ef3ccd212896f3))
* **images:** harden Windows runtime and local caches ([#32](https://github.com/nekomeowww/rc/issues/32)) ([e112eb0](https://github.com/nekomeowww/rc/commit/e112eb0af250881bd249576b53cf4ae2c68c7866))
* **images:** make Windows runner build compatible with LTSC 2025 ([cfeb0ac](https://github.com/nekomeowww/rc/commit/cfeb0ac0cd45ee9df934a2d25cb7f61b1105fe47))
* **images:** ship sftp-server in the Linux runner images ([#99](https://github.com/nekomeowww/rc/issues/99)) ([08351ab](https://github.com/nekomeowww/rc/commit/08351ab2532ba4eb83751116e2ffed07870f0fbb))
* **paths:** eliminate cross-OS path traversal and slash/filepath confusion with fspath ([#257](https://github.com/nekomeowww/rc/issues/257)) ([699011b](https://github.com/nekomeowww/rc/commit/699011b6bde0453fbea6de0d0aef3aba6478a9e2))
* persist Codex pnpm store outside worktrees ([#12](https://github.com/nekomeowww/rc/issues/12)) ([d794ed3](https://github.com/nekomeowww/rc/commit/d794ed3be93839763accff07d35c3b3f893f373c))
* raise execution history limit to 15000 ([#56](https://github.com/nekomeowww/rc/issues/56)) ([9acf0fd](https://github.com/nekomeowww/rc/commit/9acf0fd3465e77917df486b47f14d9ef489a8d0f))
* **rc-kube:** use absolute paths in TestSessionIgnore on Windows ([#252](https://github.com/nekomeowww/rc/issues/252)) ([2b7e07e](https://github.com/nekomeowww/rc/commit/2b7e07e42761ce9ab90411d6740b20f9bfdf7e5a))
* **rcctl:** make terminal resize portable ([9b64a93](https://github.com/nekomeowww/rc/commit/9b64a935e58f49344a0d0b4fb41156aaa967939f))
* **rcctl:** retry Workspace mount updates that conflict with other writers ([#243](https://github.com/nekomeowww/rc/issues/243)) ([a1fb5a0](https://github.com/nekomeowww/rc/commit/a1fb5a021d4b82d76a948faa16be1a931f21e4b5))
* **rcctl:** support workspace mount access modes ([#23](https://github.com/nekomeowww/rc/issues/23)) ([b3b544b](https://github.com/nekomeowww/rc/commit/b3b544b3a9c9058fef22b87e632e97541581a3fe))
* **rckube,datad:** eliminate shutdown and PTY resize races ([#136](https://github.com/nekomeowww/rc/issues/136)) ([37aab0f](https://github.com/nekomeowww/rc/commit/37aab0f97bdc9243409934b3b3a0c9ecdb64574d))
* **rckube:** handle Windows SSH and process startup failures ([#20](https://github.com/nekomeowww/rc/issues/20)) ([4dda1cd](https://github.com/nekomeowww/rc/commit/4dda1cde199b9d26783a7bcf77ce4bfcb27abca5))
* **rckube:** keep lossless attach output when the reader is slow at exit ([#86](https://github.com/nekomeowww/rc/issues/86)) ([42b8b8f](https://github.com/nekomeowww/rc/commit/42b8b8f4e62300c0054cdb3cc0f9a07b4709cb35))
* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))
* recover terminal workspace runtimes ([#52](https://github.com/nekomeowww/rc/issues/52)) ([36beda4](https://github.com/nekomeowww/rc/commit/36beda43e7a373ab44645844a07d2697bc526101))
* **release:** avoid Windows quoting and cache export failures ([71a6136](https://github.com/nekomeowww/rc/commit/71a6136135ce3b47ad79df703b2e2c3ab9f93886))
* **release:** keep installer outside goreleaser dist ([a5ba467](https://github.com/nekomeowww/rc/commit/a5ba467da50c61e12c00d2183b4cb2a937b4950e))
* **release:** link controller image to repository ([db789ff](https://github.com/nekomeowww/rc/commit/db789ff28d798df942622ec63fe246c524dbdefd))
* **release:** publish Wayland runner image ([#8](https://github.com/nekomeowww/rc/issues/8)) ([ef2565c](https://github.com/nekomeowww/rc/commit/ef2565ca427f3d1a7a54cc3f9ff6fa5fcc73a36e))
* **repositories:** fail Worktrees and RepositoryExecs fast on a failed Repository ([#65](https://github.com/nekomeowww/rc/issues/65)) ([2e3e700](https://github.com/nekomeowww/rc/commit/2e3e700a904c8e47210bab4fd2d475d0ee91a1f1))
* **repositories:** fetch only the parent before updating submodules ([#77](https://github.com/nekomeowww/rc/issues/77)) ([304aea3](https://github.com/nekomeowww/rc/commit/304aea387d94702ab0169de130c7f68042c59927))
* **repositories:** grow the filesystem of a Worktree cloned larger than its Repository ([#244](https://github.com/nekomeowww/rc/issues/244)) ([5abc0ce](https://github.com/nekomeowww/rc/commit/5abc0ce5191715550d848156f6601b80f14bb0aa))
* **repositories:** retry transient clone failures and recover from failed or recreated Repositories ([#237](https://github.com/nekomeowww/rc/issues/237)) ([c42c4da](https://github.com/nekomeowww/rc/commit/c42c4da8b0b5a94069a74f5ee7277d9c2b21c92f))
* **runner-wayland:** patch xdpw SHM capture ([#9](https://github.com/nekomeowww/rc/issues/9)) ([757d441](https://github.com/nekomeowww/rc/commit/757d44162fbe07aeb0ba20e6650a7ba1d3d916b0))
* **runtime:** reap orphan descendants when serving as PID 1 ([#43](https://github.com/nekomeowww/rc/issues/43)) ([bd95318](https://github.com/nekomeowww/rc/commit/bd953183a7f1b355b7460e55bfadd9a62aa3921b))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
* **telemetry:** default service.instance.id to uuid.NewString() ([#277](https://github.com/nekomeowww/rc/issues/277)) ([849f8f4](https://github.com/nekomeowww/rc/commit/849f8f4de236eb88dfd159272d737e0e2766a84e))
* **tests:** satisfy workspace credential lint ([#6](https://github.com/nekomeowww/rc/issues/6)) ([6e520f5](https://github.com/nekomeowww/rc/commit/6e520f557236d02d4a01e687045ce7ba4d53e0d8))
* **tlsmux:** fast-path h2 and http/1.1 ALPN to raw tls.Conn for HTTP/2 support ([#147](https://github.com/nekomeowww/rc/issues/147)) ([19bfe90](https://github.com/nekomeowww/rc/commit/19bfe9044fc3414499c1cd2eafd90d1aebe59493))
* **workspaces,rcplatform,enva:** fix env convergence, Windows env merge, and shell quoting ([#267](https://github.com/nekomeowww/rc/issues/267)) ([df47065](https://github.com/nekomeowww/rc/commit/df470656b9b46fff683568475133f22568926936))
* **workspaces:** delete exec environment Secrets after start and exclude CLAUDE_CODE_* ([#64](https://github.com/nekomeowww/rc/issues/64)) ([466b324](https://github.com/nekomeowww/rc/commit/466b32463ee3715895c923905b5a71e88268544c))
* **workspaces:** do not count a cold start as idle time ([#81](https://github.com/nekomeowww/rc/issues/81)) ([edeab99](https://github.com/nekomeowww/rc/commit/edeab997acd861aa68aaef6c6f77e5796ce6b9e3))
* **workspaces:** include darwin in unsupported OS message and refresh Windows worker docs ([#60](https://github.com/nekomeowww/rc/issues/60)) ([bf0e847](https://github.com/nekomeowww/rc/commit/bf0e8479355e57578e950eb05ea148370576b0a7))
* **workspaces:** list a Workspace's executions through the target index ([#58](https://github.com/nekomeowww/rc/issues/58)) ([c7dd84e](https://github.com/nekomeowww/rc/commit/c7dd84ea8bb8f7a923a725b8390282ce60eff1ac))
* **workspaces:** map GPU requests to the controller's resource names and report unschedulable runtimes ([#245](https://github.com/nekomeowww/rc/issues/245)) ([10ca913](https://github.com/nekomeowww/rc/commit/10ca91330597b37f52eaef505a725e0fcc3fdd4b))
* **workspaces:** preserve Get NotFound error when creating Data Plane Secrets ([#103](https://github.com/nekomeowww/rc/issues/103)) ([4855c66](https://github.com/nekomeowww/rc/commit/4855c6677f9ce327b10c90212df59832aa18e33c))
* **workspaces:** remount hot Worktrees whose helper Pod exited ([#247](https://github.com/nekomeowww/rc/issues/247)) ([edd0f75](https://github.com/nekomeowww/rc/commit/edd0f7550a1ae7fc70cb57f2b2650b6cba3231bc))
* **workspaces:** report the generation a Workspace reconcile read ([#238](https://github.com/nekomeowww/rc/issues/238)) ([61dddeb](https://github.com/nekomeowww/rc/commit/61dddebd5fb395cdbae65971a83bed2ed93fcae2))
* **workspaces:** report WaitForFirstConsumer home storage instead of hanging ([#68](https://github.com/nekomeowww/rc/issues/68)) ([dbd90ff](https://github.com/nekomeowww/rc/commit/dbd90ffa8822c81d4a66b42f2ba541dbae692dd7))
* **workspaces:** require explicit temporary runs ([#16](https://github.com/nekomeowww/rc/issues/16)) ([7d16a48](https://github.com/nekomeowww/rc/commit/7d16a480cbbe421164cc182db741baabc8c9ea17))
* **workspaces:** skip S3 archive on unbound PVCs and stop counting transient Unschedulable as start failure ([#344](https://github.com/nekomeowww/rc/issues/344)) ([c0b20a1](https://github.com/nekomeowww/rc/commit/c0b20a171d2603785fb0a1cc1a3b3ef1f98400f8))


### Performance Improvements

* **docker,workspaces:** cut first-docker boot to ~2.2s and warm wake by ~4-5s ([#347](https://github.com/nekomeowww/rc/issues/347)) ([f32fd4a](https://github.com/nekomeowww/rc/commit/f32fd4aefe1df78c2cb1650116d4e271acdd10ce))
* **exec:** return as soon as the process exits and stop serializing reconciles ([#75](https://github.com/nekomeowww/rc/issues/75)) ([53e355f](https://github.com/nekomeowww/rc/commit/53e355faa7a2b1573af3f5493747a605cb74f7ae))
* **rcctl:** share one connection and skip API discovery ([#79](https://github.com/nekomeowww/rc/issues/79)) ([a35c626](https://github.com/nekomeowww/rc/commit/a35c626124f832a4b40c7635d4dd764fe20ca73e))
* **worktrees:** initialize checkouts in cloned roots ([#45](https://github.com/nekomeowww/rc/issues/45)) ([691d40a](https://github.com/nekomeowww/rc/commit/691d40afcd93e2e8299e4cfa1810c49ac4ed4666))


### Code Refactoring

* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57)) ([b69d714](https://github.com/nekomeowww/rc/commit/b69d714e641de24d0c1ebf1c341525a4b00859be))

## [0.42.0](https://github.com/nekomeowww/rc/compare/v0.41.1...v0.42.0) (2026-12-11)


### ⚠ BREAKING CHANGES

* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71))
* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34))

### Features

* add doctor and safe prune commands ([#55](https://github.com/nekomeowww/rc/issues/55)) ([7444575](https://github.com/nekomeowww/rc/commit/74445755434df4406a9d76a0e890f03199cfdfd5))
* add JavaScript tooling to Codex image ([#11](https://github.com/nekomeowww/rc/issues/11)) ([dabce92](https://github.com/nekomeowww/rc/commit/dabce925e2da4fffd5ed46b0150d13cd82844e1f))
* add persistent agent workspaces ([68e3d23](https://github.com/nekomeowww/rc/commit/68e3d23025c4732d7d809ed6d88e098d51775f36))
* add workspace execution retention and transcript cleanup ([#54](https://github.com/nekomeowww/rc/issues/54)) ([12b11f2](https://github.com/nekomeowww/rc/commit/12b11f2995765f12aaebd079737aaa937c34e62e))
* add workspace lifecycle retention ([#53](https://github.com/nekomeowww/rc/issues/53)) ([bcc37b3](https://github.com/nekomeowww/rc/commit/bcc37b356757d56509f4cf324ae1faa6f4ce8233))
* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **credentials:** project native SSH config ([#3](https://github.com/nekomeowww/rc/issues/3)) ([404645a](https://github.com/nekomeowww/rc/commit/404645accd6f019374e01290378329dd008685b6))
* **datad:** add configurable CORS support to HTTP Data Plane Gateway ([#138](https://github.com/nekomeowww/rc/issues/138)) ([83916e0](https://github.com/nekomeowww/rc/commit/83916e020f868b9b26480dd4e67a64a7a1437ea3))
* **datad:** add mTLS SSH data plane, TLS SNI listener, and gRPC auth plugin ([#123](https://github.com/nekomeowww/rc/issues/123)) ([86f42d0](https://github.com/nekomeowww/rc/commit/86f42d0f5dab0d35a93ca6563566e73d69eae748))
* **datad:** add per-IP rate limiting and smooth bandwidth shaping to gateway ([#140](https://github.com/nekomeowww/rc/issues/140)) ([add04e0](https://github.com/nekomeowww/rc/commit/add04e0faf79af7fd229991c41355a2e90fa11d1))
* **datad:** unify external gRPC auth for SSH, execd, and E2B ([#137](https://github.com/nekomeowww/rc/issues/137)) ([80382f1](https://github.com/nekomeowww/rc/commit/80382f1fd8cf743fd8abf4f04ceb9de7dba45cca))
* **dataplane:** add execd & envd Workspace Data Plane, mTLS gateway, and SDK conformance E2E ([#100](https://github.com/nekomeowww/rc/issues/100)) ([835c20c](https://github.com/nekomeowww/rc/commit/835c20c6d9b7f270fb10f0d14e18f51f9986fefe))
* **dataplane:** replace self-managed CA with SPIFFE/SPIRE mTLS ([#284](https://github.com/nekomeowww/rc/issues/284)) ([a479116](https://github.com/nekomeowww/rc/commit/a47911649d85fab418393d1d5f080614c13eb0fe))
* define credential ([1c480e7](https://github.com/nekomeowww/rc/commit/1c480e70fc6e8b140442ca1b9fe2b8ab61c4166c))
* **detect:** add toolchain detection, shared formats, and tool managers ([#195](https://github.com/nekomeowww/rc/issues/195)) ([3fde345](https://github.com/nekomeowww/rc/commit/3fde34557b748ab2513581ad4a0ca382528d510e))
* **devcontainer:** model devcontainer.json and Dev Container Features ([#201](https://github.com/nekomeowww/rc/issues/201)) ([84aa347](https://github.com/nekomeowww/rc/commit/84aa34772f5d02e691d6394a907b462ee651f5f2))
* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))
* **enva:** add a tar package that extracts archives safely ([#215](https://github.com/nekomeowww/rc/issues/215)) ([618efb0](https://github.com/nekomeowww/rc/commit/618efb00f8c6d5b44523249a818fb6c6b19750fc))
* **enva:** add an OCI registry client ([#217](https://github.com/nekomeowww/rc/issues/217)) ([f7c1a43](https://github.com/nekomeowww/rc/commit/f7c1a433086c882f14d2bd2d123870d0695825d4))
* **enva:** add fspath, validated slash path values ([#254](https://github.com/nekomeowww/rc/issues/254)) ([2de9826](https://github.com/nekomeowww/rc/commit/2de9826414ea6f72dee5271e40b6bb66fa5830ed))
* **enva:** add helpers to redact secrets, copy files, and merge env ([#214](https://github.com/nekomeowww/rc/issues/214)) ([8a57347](https://github.com/nekomeowww/rc/commit/8a57347654be9560c3827186a9c895f84d1814db))
* **enva:** add the build report and progress events ([#216](https://github.com/nekomeowww/rc/issues/216)) ([e7404e8](https://github.com/nekomeowww/rc/commit/e7404e8782d177632ae02733d1f44cba497f3fd4))
* **enva:** add the steps, package installers, and overlay builders ([#219](https://github.com/nekomeowww/rc/issues/219)) ([c2cdc95](https://github.com/nekomeowww/rc/commit/c2cdc9525c67e72feee9b7d8e0756b80e845efb3))
* **enva:** build EnvSpecs in place in three stages ([#167](https://github.com/nekomeowww/rc/issues/167)) ([2b0ce12](https://github.com/nekomeowww/rc/commit/2b0ce120baf7d298efab33d8146603666cd60371))
* **enva:** fetch Dev Container Features from OCI registries ([#218](https://github.com/nekomeowww/rc/issues/218)) ([780eebc](https://github.com/nekomeowww/rc/commit/780eebc8e2e5bb26078b33c4ba1a8b9c0e4a7107))
* **enva:** install mise tools and mise overlays from their config files ([#233](https://github.com/nekomeowww/rc/issues/233)) ([9775085](https://github.com/nekomeowww/rc/commit/9775085291e3d28c0de13c3786a00083d3368973))
* **enva:** plan units with input digests and install them into given paths ([#240](https://github.com/nekomeowww/rc/issues/240)) ([283c536](https://github.com/nekomeowww/rc/commit/283c5363f79e0c30ea7da33165b4c1988cb43ef1))
* **enva:** propose an EnvSpec from the files an edit session changed ([#220](https://github.com/nekomeowww/rc/issues/220)) ([b9f5876](https://github.com/nekomeowww/rc/commit/b9f58763def116346294bf81d3190f9073255b15))
* **enva:** replay an EnvSpec on any host and describe runs with builder.Config ([#221](https://github.com/nekomeowww/rc/issues/221)) ([16ee8b0](https://github.com/nekomeowww/rc/commit/16ee8b0432ea2b40958c84e0614a8295f0284cdc))
* **envcache:** key environment cache units and lay out their artifacts ([#241](https://github.com/nekomeowww/rc/issues/241)) ([47cb973](https://github.com/nekomeowww/rc/commit/47cb97392506f25cc39ef01b35061483c1def4aa))
* **envspec:** add the EnvSpec v1 enums ([#196](https://github.com/nekomeowww/rc/issues/196)) ([628010e](https://github.com/nekomeowww/rc/commit/628010e21f945cd26aa91a406b7277ce796e9a07))
* **envspec:** add the EnvSpec v1 types and strict decoding ([#197](https://github.com/nekomeowww/rc/issues/197)) ([b6b30de](https://github.com/nekomeowww/rc/commit/b6b30deb839b210a2dd1b1016e79ab89aa20b7ee))
* **envspec:** build an EnvSpec from toolchain detection results ([#208](https://github.com/nekomeowww/rc/issues/208)) ([13b0085](https://github.com/nekomeowww/rc/commit/13b00854bcbb8b90bb5ac59d24bd07447749f632))
* **envspec:** compute EnvSpec build keys and content hashes ([#200](https://github.com/nekomeowww/rc/issues/200)) ([5ba148e](https://github.com/nekomeowww/rc/commit/5ba148e39af62295bdddae355a09b8193a644ee6))
* **envspec:** convert devcontainer.json into an EnvSpec ([#206](https://github.com/nekomeowww/rc/issues/206)) ([758622a](https://github.com/nekomeowww/rc/commit/758622a1d7429e1831f64f67af389ad9c3361531))
* **envspec:** export the EnvSpec v1 JSON Schema ([#198](https://github.com/nekomeowww/rc/issues/198)) ([1a40adb](https://github.com/nekomeowww/rc/commit/1a40adb4ed55873aa271eef35667fc5ff7ddcee6))
* **envspec:** validate EnvSpecs field by field ([#199](https://github.com/nekomeowww/rc/issues/199)) ([5a5c521](https://github.com/nekomeowww/rc/commit/5a5c5215b0fb281117eae9ba560d0eee5be71412))
* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71)) ([29d5fb7](https://github.com/nekomeowww/rc/commit/29d5fb7273ae62d7f6b744acf60c11c6578a3898))
* **fslayer:** capture root filesystem changes as an OCI layer ([#165](https://github.com/nekomeowww/rc/issues/165)) ([21f7460](https://github.com/nekomeowww/rc/commit/21f7460a6daa86e5bb4cda95c995ece31c7fbccb))
* **images:** add Antigravity CLI (agy) runner image variant ([#155](https://github.com/nekomeowww/rc/issues/155)) ([8f544ad](https://github.com/nekomeowww/rc/commit/8f544ad5b3da643ed70422a1735c86bb49358fba))
* **images:** add Claude Code runner image variant ([#153](https://github.com/nekomeowww/rc/issues/153)) ([0cf507c](https://github.com/nekomeowww/rc/commit/0cf507c15726111cdd3fb5ca1161c951eaf719be))
* **images:** add native build toolchains ([#25](https://github.com/nekomeowww/rc/issues/25)) ([f052c91](https://github.com/nekomeowww/rc/commit/f052c916bfc9e982bf4eea007e8821c091a5ba17))
* **images:** add runner-agents image bundling Claude Code, Codex, and agy ([#190](https://github.com/nekomeowww/rc/issues/190)) ([508c38c](https://github.com/nekomeowww/rc/commit/508c38c9e28a589e96c6a40236645541229a521c))
* **images:** add tmux to the Linux runner images ([#89](https://github.com/nekomeowww/rc/issues/89)) ([d3bf630](https://github.com/nekomeowww/rc/commit/d3bf630c66a7f86a80a1a25b0513a6c6dbc32b33))
* **images:** add Wayland runner runtime ([#7](https://github.com/nekomeowww/rc/issues/7)) ([fa1651a](https://github.com/nekomeowww/rc/commit/fa1651a410d1b9fb7e1e08b87b1e83afdb48d70f))
* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))
* isolate persistent volume claim identities ([#49](https://github.com/nekomeowww/rc/issues/49)) ([9d6872c](https://github.com/nekomeowww/rc/commit/9d6872cce809c6ac1396dda1eed4a60480d45e99))
* **jcs:** add RFC 8785 JSON canonicalization ([#194](https://github.com/nekomeowww/rc/issues/194)) ([f6f8c87](https://github.com/nekomeowww/rc/commit/f6f8c87c9555eff9e3aa68b294583340fd179f55))
* make worktree clone storage recoverable ([#50](https://github.com/nekomeowww/rc/issues/50)) ([6bd3561](https://github.com/nekomeowww/rc/commit/6bd35613886037afa67c45b50616994dfd13ef8c))
* make Worktree lifecycle operations safe ([#14](https://github.com/nekomeowww/rc/issues/14)) ([b9649ae](https://github.com/nekomeowww/rc/commit/b9649ae01e2ba1417c23fd2321490837f9d6c9bf))
* manage generated worktree ownership ([#51](https://github.com/nekomeowww/rc/issues/51)) ([1d168a8](https://github.com/nekomeowww/rc/commit/1d168a8dba5bec69635b75b1796527bdee5c48bd))
* **metrics:** add OTel-compliant workspace and datad gateway metrics ([#263](https://github.com/nekomeowww/rc/issues/263)) ([616cdd0](https://github.com/nekomeowww/rc/commit/616cdd0936afa59e2ddd54c960a37fffaa7fad89))
* **needy:** add rc's needy helpers ([#92](https://github.com/nekomeowww/rc/issues/92)) ([8ce60c9](https://github.com/nekomeowww/rc/commit/8ce60c9a0076b3093769368eaa950c53189d70ee))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))
* **pkg:** add pkg/apierrors and execd/envd protocol error mappers ([#128](https://github.com/nekomeowww/rc/issues/128)) ([86706d8](https://github.com/nekomeowww/rc/commit/86706d8427dfb79d4eec912333f64b9afa1a3fb7))
* **pkg:** add pkg/echox generic Response wrapper and route Register ([#130](https://github.com/nekomeowww/rc/issues/130)) ([8e2e62d](https://github.com/nekomeowww/rc/commit/8e2e62d7ee30ec9fdad68b1d32edd15093ce1514))
* **pkg:** add pkg/syncx concurrency primitives (Semaphore, Queue, Poller) ([#129](https://github.com/nekomeowww/rc/issues/129)) ([438bed5](https://github.com/nekomeowww/rc/commit/438bed51df6749b427a9a84aa8e6c75f8d6c8a01))
* **rc-kube:** apply and build environments, and snapshot edit sessions ([#225](https://github.com/nekomeowww/rc/issues/225)) ([c1b5361](https://github.com/nekomeowww/rc/commit/c1b536141252051b172cd0bb74d6cfc617681940))
* **rc-kube:** write activation scripts and rc-env for per-shell environment switching ([#224](https://github.com/nekomeowww/rc/issues/224)) ([2404777](https://github.com/nekomeowww/rc/commit/24047771b0cd725b703dd867a24f6b3f7d5ca665))
* **rc:** add repository and worktree resources ([5a548a4](https://github.com/nekomeowww/rc/commit/5a548a4976fa4dd9e7bd8ae178aa5e3f00de0755))
* **rcctl:** add --label, Workspace CPU and memory flags, and multi-Worktree mounts ([#236](https://github.com/nekomeowww/rc/issues/236)) ([c76233e](https://github.com/nekomeowww/rc/commit/c76233ec43abf005c8d97694f636f5c486a68f20))
* **rcctl:** add cp for files and directories in a running Workspace ([#73](https://github.com/nekomeowww/rc/issues/73)) ([cd0bb27](https://github.com/nekomeowww/rc/commit/cd0bb27828345a4fa4baf04ee73c18de27253b45))
* **rcctl:** add npm registry shortcut ([#24](https://github.com/nekomeowww/rc/issues/24)) ([0b4db26](https://github.com/nekomeowww/rc/commit/0b4db26715ab91b3e7e1e1696f42f8f4aa32a561))
* **rcctl:** create mountless workspaces without selectors ([#1](https://github.com/nekomeowww/rc/issues/1)) ([2389c8c](https://github.com/nekomeowww/rc/commit/2389c8cefaf9c7e0e3be741006f996737619fb7d))
* **rcctl:** improve resource output ([#13](https://github.com/nekomeowww/rc/issues/13)) ([e5129f5](https://github.com/nekomeowww/rc/commit/e5129f5531d7122422a6aea68c9aab6563cb6a03))
* **rcctl:** list processes from each running supervisor ([#70](https://github.com/nekomeowww/rc/issues/70)) ([e9f415e](https://github.com/nekomeowww/rc/commit/e9f415e1fa5f264319cd78fee755d4d7442fe0c2))
* **rcctl:** list, get, and show WorkspaceEnvironments; default create's StorageClass ([#231](https://github.com/nekomeowww/rc/issues/231)) ([08b5a9f](https://github.com/nekomeowww/rc/commit/08b5a9f5d3b68ea4aeb034c95b7ef048ef825ee9))
* **rcctl:** review and commit the files of edit sessions, build Environments from EnvSpecs, and create multi-environment Workspaces ([#227](https://github.com/nekomeowww/rc/issues/227)) ([9a6f60f](https://github.com/nekomeowww/rc/commit/9a6f60f10f7e98406f77818267861beebe277f51))
* **rcctl:** support GPU resource flags ([#2](https://github.com/nekomeowww/rc/issues/2)) ([8077fd4](https://github.com/nekomeowww/rc/commit/8077fd478d1cf8ed980a97a28b5eb945ac186d7b))
* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **rckube:** add enva stacking, env export, JSON output, and error hints ([#281](https://github.com/nekomeowww/rc/issues/281)) ([0fffa91](https://github.com/nekomeowww/rc/commit/0fffa91aa87c4f3813372adb030fcaf02566813c))
* **rckube:** record process history in the supervisor ([#69](https://github.com/nekomeowww/rc/issues/69)) ([57d7440](https://github.com/nekomeowww/rc/commit/57d7440717fb37afab66ca1cc328a2fecd933c20))
* **rckube:** replace rc-env shell function with enva CLI ([#279](https://github.com/nekomeowww/rc/issues/279)) ([f2ced7b](https://github.com/nekomeowww/rc/commit/f2ced7b7d178431148cf810425fdb8e46123b2ba))
* release ([4273a51](https://github.com/nekomeowww/rc/commit/4273a5111ea6afbc8a13928b51a21c14e9b84c6f))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34)) ([40475e3](https://github.com/nekomeowww/rc/commit/40475e36a883cf033e7a67f7ce27f756580d2b50))
* **repositories:** add explicit Repository sync ([#44](https://github.com/nekomeowww/rc/issues/44)) ([50f37df](https://github.com/nekomeowww/rc/commit/50f37dfcdc5e6979ee31c68c1d2ec8cc3055a61a))
* **repositories:** name failed submodules and add failurePolicy Continue ([#66](https://github.com/nekomeowww/rc/issues/66)) ([3cc21b8](https://github.com/nekomeowww/rc/commit/3cc21b81c385014b46d7d360563d07ceb67f13ce))
* run needy Actors and executor Workspaces from the manager ([#96](https://github.com/nekomeowww/rc/issues/96)) ([45f498d](https://github.com/nekomeowww/rc/commit/45f498df6b60906d2b29d5386e10b645513ec6fb))
* **runner:** include common development tools ([a01a3db](https://github.com/nekomeowww/rc/commit/a01a3dba004fb702f7991d28f2d7f0700002fa3c))
* **runner:** include GitHub CLI ([#40](https://github.com/nekomeowww/rc/issues/40)) ([60dbf8c](https://github.com/nekomeowww/rc/commit/60dbf8cceeab1836abef19e879e8a32bcb5bc3a4))
* **runner:** include LobeHub CLI ([5456961](https://github.com/nekomeowww/rc/commit/5456961735ce15cc80db0d51417a25f915d3e3ec))
* **runner:** include Playwright Chromium dependencies ([17769f9](https://github.com/nekomeowww/rc/commit/17769f9d223086354d04886f650d3e6bb97bc0f5))
* **skills:** add rc workflow skills ([#21](https://github.com/nekomeowww/rc/issues/21)) ([29f0483](https://github.com/nekomeowww/rc/commit/29f0483f159a9c692e92a530d7d360334a35683e))
* support registering gh cli credential ([edde117](https://github.com/nekomeowww/rc/commit/edde11760d3dfc47c005e0db2280a1683a816472))
* support Windows repository and worktree mounts ([#33](https://github.com/nekomeowww/rc/issues/33)) ([f392f92](https://github.com/nekomeowww/rc/commit/f392f92e8d6d33df66730ba57438903108413c1c))
* **telemetry:** add OpenTelemetry SDK, traceparent, Echo v5, otelhttp, and otelgrpc integration ([#260](https://github.com/nekomeowww/rc/issues/260)) ([be76008](https://github.com/nekomeowww/rc/commit/be760083dbc2a5f2a3b661ba31985e58066fcd22))
* **tlsmux:** support pre-TLS plaintext SSH multiplexing on unified port ([#146](https://github.com/nekomeowww/rc/issues/146)) ([0a4157b](https://github.com/nekomeowww/rc/commit/0a4157b4a43cd268750400d774f0ce9f321fea09))
* **toolchains:** detect language toolchains ported from railpack and new-dockerfile ([#207](https://github.com/nekomeowww/rc/issues/207)) ([54a642a](https://github.com/nekomeowww/rc/commit/54a642a3679737d6473b6487aa2c037b002e06ef))
* **workspaces:** add Darwin runtime platform support ([#28](https://github.com/nekomeowww/rc/issues/28)) ([ca2c944](https://github.com/nekomeowww/rc/commit/ca2c94475add8a9b6aceb84f36afa4cc75eb80a7))
* **workspaces:** add multi-environment Workspaces and EnvSpec-defined Environments to the API ([#222](https://github.com/nekomeowww/rc/issues/222)) ([9e173ec](https://github.com/nekomeowww/rc/commit/9e173ec8515ac52806c1dd9ac72e6f0af3d144eb))
* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** add the Actor resource ([#95](https://github.com/nekomeowww/rc/issues/95)) ([2ab117d](https://github.com/nekomeowww/rc/commit/2ab117d40f12504b31279e30f97344935fd67f59))
* **workspaces:** add Windows runtime platform support ([#18](https://github.com/nekomeowww/rc/issues/18)) ([75171af](https://github.com/nekomeowww/rc/commit/75171af6a774ba86546abbe48dd3f0b56a6e2ad3))
* **workspaces:** attach credentials during creation ([#5](https://github.com/nekomeowww/rc/issues/5)) ([f228d75](https://github.com/nekomeowww/rc/commit/f228d75635f70c408e048c9b1cbce0b7d6f48acb))
* **workspaces:** hide the Kubernetes environment without a token ([#84](https://github.com/nekomeowww/rc/issues/84)) ([9605d5e](https://github.com/nekomeowww/rc/commit/9605d5ef3f693394d906894f2faae304df1de97a))
* **workspaces:** hot mount Linux Worktrees by default ([#46](https://github.com/nekomeowww/rc/issues/46)) ([dcc03d4](https://github.com/nekomeowww/rc/commit/dcc03d47edc75f0077e40d49c9e55870b44d50f3))
* **workspaces:** inject rc-kube from the controller ([#85](https://github.com/nekomeowww/rc/issues/85)) ([5f03fe9](https://github.com/nekomeowww/rc/commit/5f03fe90aaf48570e412d8e16d0cd42cd9cdf1ce))
* **workspaces:** let a Workspace serve as a needy executor ([#93](https://github.com/nekomeowww/rc/issues/93)) ([d1ad5c5](https://github.com/nekomeowww/rc/commit/d1ad5c5ee23aeb50d779b45e2a25f1299008f2ee))
* **workspaces:** mount LXCFS files into Linux runtime Pods ([#83](https://github.com/nekomeowww/rc/issues/83)) ([d830208](https://github.com/nekomeowww/rc/commit/d8302080c39e366858ecdd19ffbee9d3785c0a07))
* **workspaces:** mount several environments and activate them per shell ([#228](https://github.com/nekomeowww/rc/issues/228)) ([0664bb4](https://github.com/nekomeowww/rc/commit/0664bb431f4dcd90352e2bfad60a745a0b89e1b5))
* **workspaces:** move blank Workspaces to a changed image at the next start ([#87](https://github.com/nekomeowww/rc/issues/87)) ([ab870be](https://github.com/nekomeowww/rc/commit/ab870becf76dd194ce8f83d4b13b48b3dcf53424))
* **workspaces:** optional network integration for needy ([#97](https://github.com/nekomeowww/rc/issues/97)) ([1ce6190](https://github.com/nekomeowww/rc/commit/1ce619071a5811c188e65b474f7df3c518eac541))
* **workspaces:** persist needy daemon synced files and merge baselines on state PVC ([#143](https://github.com/nekomeowww/rc/issues/143)) ([987476f](https://github.com/nekomeowww/rc/commit/987476f74896565e6eabe85bb18231769d948684))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))
* **workspaces:** record WorkspaceEnvironment revisions, build them from spec.envSpec, and add the env-tools image ([#226](https://github.com/nekomeowww/rc/issues/226)) ([a133c1a](https://github.com/nekomeowww/rc/commit/a133c1a74ff2d0c6163d5f4d5715d8aee2a9c09e))
* **workspaces:** run a needy daemon for each namespace's executors ([#94](https://github.com/nekomeowww/rc/issues/94)) ([43b1878](https://github.com/nekomeowww/rc/commit/43b1878beabdbbc453e5a1deff6cb4f7caeecc15))
* **workspaces:** runtime activity, maxRunDuration, resident services, Pod metadata, and AdmissionRejected ([#78](https://github.com/nekomeowww/rc/issues/78)) ([d596d67](https://github.com/nekomeowww/rc/commit/d596d67aff7d36327665a56a1663c8841ef1cd07))
* **workspaces:** streamline generated workspace startup ([f57e197](https://github.com/nekomeowww/rc/commit/f57e1970f8d1617ebb37adf79b854bf4569620dc))
* **workspaces:** support detached credential processes ([d61a4ee](https://github.com/nekomeowww/rc/commit/d61a4ee66fc7c23588a59e04779f07d977ad1917))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))
* **worktrees:** show age in kubectl output ([#15](https://github.com/nekomeowww/rc/issues/15)) ([b7fcc96](https://github.com/nekomeowww/rc/commit/b7fcc96304b2b1171630238080c6e7dbdbcfcfc7))


### Bug Fixes

* **ci:** use distinct concurrency groups in reusable image release workflows ([#157](https://github.com/nekomeowww/rc/issues/157)) ([7a9f8c8](https://github.com/nekomeowww/rc/commit/7a9f8c80453d6ed6635e6a643229ee5337073887))
* **cli:** allow owner to mount deferred Worktrees ([#42](https://github.com/nekomeowww/rc/issues/42)) ([c64b463](https://github.com/nekomeowww/rc/commit/c64b463d7397845196c0a05a629453715d2d7810))
* **controller:** preserve ready worktrees after job cleanup ([#39](https://github.com/nekomeowww/rc/issues/39)) ([9f64cc1](https://github.com/nekomeowww/rc/commit/9f64cc1a46f60b3bae8c905f2a4a54fc71e4119d))
* **controller:** prevent CreationTimestamp fallback in workspace start duration metrics ([#274](https://github.com/nekomeowww/rc/issues/274)) ([d02cdc2](https://github.com/nekomeowww/rc/commit/d02cdc29df65cfadccc68e7321c4a399d83ed228))
* **credentials:** preserve private projection permissions ([#4](https://github.com/nekomeowww/rc/issues/4)) ([92b7dc0](https://github.com/nekomeowww/rc/commit/92b7dc0c81209bb1a43234cf02f44db2101643ae))
* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update k8s.io/utils digest to 229abab ([#262](https://github.com/nekomeowww/rc/issues/262)) ([fd3a503](https://github.com/nekomeowww/rc/commit/fd3a503cd78264586a5c25e5796dc48ac0eb89f4))
* **deps:** update module github.com/docker/cli to v29.10.1+incompatible ([#230](https://github.com/nekomeowww/rc/issues/230)) ([e6e7dfa](https://github.com/nekomeowww/rc/commit/e6e7dfa66d6ce82b8b75f638274cc7aa1a3e9b5d))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.4 ([#154](https://github.com/nekomeowww/rc/issues/154)) ([274b431](https://github.com/nekomeowww/rc/commit/274b431ff7067c26cb2e9d5568dd0c24961931d0))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.35.0 ([#158](https://github.com/nekomeowww/rc/issues/158)) ([d95f3b9](https://github.com/nekomeowww/rc/commit/d95f3b9143f6bb6000b4e24a4cc919b92d4fb890))
* **deps:** update module golang.org/x/crypto to v0.59.0 ([#127](https://github.com/nekomeowww/rc/issues/127)) ([b3e558e](https://github.com/nekomeowww/rc/commit/b3e558e0cf97a1039f54ad0ac271575b134dbf33))
* **deps:** update module golang.org/x/crypto to v0.60.0 ([#242](https://github.com/nekomeowww/rc/issues/242)) ([6a4e49f](https://github.com/nekomeowww/rc/commit/6a4e49f0e89e736b7a55a41bdd25ad3666d6007a))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **deps:** update opentelemetry-go monorepo to v1.48.0 ([#265](https://github.com/nekomeowww/rc/issues/265)) ([de172b7](https://github.com/nekomeowww/rc/commit/de172b7971074efa407f4fe185e3a44d8636671e))
* **deps:** update opentelemetry-go-contrib monorepo to v0.73.0 ([#266](https://github.com/nekomeowww/rc/issues/266)) ([606a9d1](https://github.com/nekomeowww/rc/commit/606a9d18115d5c315925b57cc53a396bf9b64944))
* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))
* **enva:** avoid ETXTBSY flake in install tests ([#256](https://github.com/nekomeowww/rc/issues/256)) ([bf98c35](https://github.com/nekomeowww/rc/commit/bf98c35f06b5dbc2aadc7c7063fa7e943d99601f))
* **enva:** detect what the benchmark repositories declare ([#235](https://github.com/nekomeowww/rc/issues/235)) ([0526100](https://github.com/nekomeowww/rc/commit/0526100e3ac20e44aec5d62df8167ad88beec80a))
* **enva:** restore benchmark fixtures and keep Renovate out of testdata ([#249](https://github.com/nekomeowww/rc/issues/249)) ([2eadf6f](https://github.com/nekomeowww/rc/commit/2eadf6fd06432e7dffaef02657d318d71bf2af28))
* **exec:** pipe stdin to end of file and never lose or repeat output ([#74](https://github.com/nekomeowww/rc/issues/74)) ([734b9fc](https://github.com/nekomeowww/rc/commit/734b9fcca547a75743a196786700fb09de919264))
* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))
* **images:** allow images/packages/** in .dockerignore ([#290](https://github.com/nekomeowww/rc/issues/290)) ([c9152da](https://github.com/nekomeowww/rc/commit/c9152dad9a28e75121bd5cf7b083dbcf5bfabb72))
* **images:** correct Python 3.14.10 Windows installer SHA-256 ([2f4811a](https://github.com/nekomeowww/rc/commit/2f4811a30450873aec6c5c45094293ff7b3f48e2))
* **images:** decode byte[] responses when reading upstream SHA-256 lists on Windows ([56a4c2a](https://github.com/nekomeowww/rc/commit/56a4c2ae51c6203f1b944026f8ef3ccd212896f3))
* **images:** harden Windows runtime and local caches ([#32](https://github.com/nekomeowww/rc/issues/32)) ([e112eb0](https://github.com/nekomeowww/rc/commit/e112eb0af250881bd249576b53cf4ae2c68c7866))
* **images:** make Windows runner build compatible with LTSC 2025 ([cfeb0ac](https://github.com/nekomeowww/rc/commit/cfeb0ac0cd45ee9df934a2d25cb7f61b1105fe47))
* **images:** ship sftp-server in the Linux runner images ([#99](https://github.com/nekomeowww/rc/issues/99)) ([08351ab](https://github.com/nekomeowww/rc/commit/08351ab2532ba4eb83751116e2ffed07870f0fbb))
* **paths:** eliminate cross-OS path traversal and slash/filepath confusion with fspath ([#257](https://github.com/nekomeowww/rc/issues/257)) ([699011b](https://github.com/nekomeowww/rc/commit/699011b6bde0453fbea6de0d0aef3aba6478a9e2))
* persist Codex pnpm store outside worktrees ([#12](https://github.com/nekomeowww/rc/issues/12)) ([d794ed3](https://github.com/nekomeowww/rc/commit/d794ed3be93839763accff07d35c3b3f893f373c))
* raise execution history limit to 15000 ([#56](https://github.com/nekomeowww/rc/issues/56)) ([9acf0fd](https://github.com/nekomeowww/rc/commit/9acf0fd3465e77917df486b47f14d9ef489a8d0f))
* **rc-kube:** use absolute paths in TestSessionIgnore on Windows ([#252](https://github.com/nekomeowww/rc/issues/252)) ([2b7e07e](https://github.com/nekomeowww/rc/commit/2b7e07e42761ce9ab90411d6740b20f9bfdf7e5a))
* **rcctl:** make terminal resize portable ([9b64a93](https://github.com/nekomeowww/rc/commit/9b64a935e58f49344a0d0b4fb41156aaa967939f))
* **rcctl:** retry Workspace mount updates that conflict with other writers ([#243](https://github.com/nekomeowww/rc/issues/243)) ([a1fb5a0](https://github.com/nekomeowww/rc/commit/a1fb5a021d4b82d76a948faa16be1a931f21e4b5))
* **rcctl:** support workspace mount access modes ([#23](https://github.com/nekomeowww/rc/issues/23)) ([b3b544b](https://github.com/nekomeowww/rc/commit/b3b544b3a9c9058fef22b87e632e97541581a3fe))
* **rckube,datad:** eliminate shutdown and PTY resize races ([#136](https://github.com/nekomeowww/rc/issues/136)) ([37aab0f](https://github.com/nekomeowww/rc/commit/37aab0f97bdc9243409934b3b3a0c9ecdb64574d))
* **rckube:** handle Windows SSH and process startup failures ([#20](https://github.com/nekomeowww/rc/issues/20)) ([4dda1cd](https://github.com/nekomeowww/rc/commit/4dda1cde199b9d26783a7bcf77ce4bfcb27abca5))
* **rckube:** keep lossless attach output when the reader is slow at exit ([#86](https://github.com/nekomeowww/rc/issues/86)) ([42b8b8f](https://github.com/nekomeowww/rc/commit/42b8b8f4e62300c0054cdb3cc0f9a07b4709cb35))
* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))
* recover terminal workspace runtimes ([#52](https://github.com/nekomeowww/rc/issues/52)) ([36beda4](https://github.com/nekomeowww/rc/commit/36beda43e7a373ab44645844a07d2697bc526101))
* **release:** avoid Windows quoting and cache export failures ([71a6136](https://github.com/nekomeowww/rc/commit/71a6136135ce3b47ad79df703b2e2c3ab9f93886))
* **release:** keep installer outside goreleaser dist ([a5ba467](https://github.com/nekomeowww/rc/commit/a5ba467da50c61e12c00d2183b4cb2a937b4950e))
* **release:** link controller image to repository ([db789ff](https://github.com/nekomeowww/rc/commit/db789ff28d798df942622ec63fe246c524dbdefd))
* **release:** publish Wayland runner image ([#8](https://github.com/nekomeowww/rc/issues/8)) ([ef2565c](https://github.com/nekomeowww/rc/commit/ef2565ca427f3d1a7a54cc3f9ff6fa5fcc73a36e))
* **repositories:** fail Worktrees and RepositoryExecs fast on a failed Repository ([#65](https://github.com/nekomeowww/rc/issues/65)) ([2e3e700](https://github.com/nekomeowww/rc/commit/2e3e700a904c8e47210bab4fd2d475d0ee91a1f1))
* **repositories:** fetch only the parent before updating submodules ([#77](https://github.com/nekomeowww/rc/issues/77)) ([304aea3](https://github.com/nekomeowww/rc/commit/304aea387d94702ab0169de130c7f68042c59927))
* **repositories:** grow the filesystem of a Worktree cloned larger than its Repository ([#244](https://github.com/nekomeowww/rc/issues/244)) ([5abc0ce](https://github.com/nekomeowww/rc/commit/5abc0ce5191715550d848156f6601b80f14bb0aa))
* **repositories:** retry transient clone failures and recover from failed or recreated Repositories ([#237](https://github.com/nekomeowww/rc/issues/237)) ([c42c4da](https://github.com/nekomeowww/rc/commit/c42c4da8b0b5a94069a74f5ee7277d9c2b21c92f))
* **runner-wayland:** patch xdpw SHM capture ([#9](https://github.com/nekomeowww/rc/issues/9)) ([757d441](https://github.com/nekomeowww/rc/commit/757d44162fbe07aeb0ba20e6650a7ba1d3d916b0))
* **runtime:** reap orphan descendants when serving as PID 1 ([#43](https://github.com/nekomeowww/rc/issues/43)) ([bd95318](https://github.com/nekomeowww/rc/commit/bd953183a7f1b355b7460e55bfadd9a62aa3921b))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
* **telemetry:** default service.instance.id to uuid.NewString() ([#277](https://github.com/nekomeowww/rc/issues/277)) ([849f8f4](https://github.com/nekomeowww/rc/commit/849f8f4de236eb88dfd159272d737e0e2766a84e))
* **tests:** satisfy workspace credential lint ([#6](https://github.com/nekomeowww/rc/issues/6)) ([6e520f5](https://github.com/nekomeowww/rc/commit/6e520f557236d02d4a01e687045ce7ba4d53e0d8))
* **tlsmux:** fast-path h2 and http/1.1 ALPN to raw tls.Conn for HTTP/2 support ([#147](https://github.com/nekomeowww/rc/issues/147)) ([19bfe90](https://github.com/nekomeowww/rc/commit/19bfe9044fc3414499c1cd2eafd90d1aebe59493))
* **workspaces,rcplatform,enva:** fix env convergence, Windows env merge, and shell quoting ([#267](https://github.com/nekomeowww/rc/issues/267)) ([df47065](https://github.com/nekomeowww/rc/commit/df470656b9b46fff683568475133f22568926936))
* **workspaces:** delete exec environment Secrets after start and exclude CLAUDE_CODE_* ([#64](https://github.com/nekomeowww/rc/issues/64)) ([466b324](https://github.com/nekomeowww/rc/commit/466b32463ee3715895c923905b5a71e88268544c))
* **workspaces:** do not count a cold start as idle time ([#81](https://github.com/nekomeowww/rc/issues/81)) ([edeab99](https://github.com/nekomeowww/rc/commit/edeab997acd861aa68aaef6c6f77e5796ce6b9e3))
* **workspaces:** include darwin in unsupported OS message and refresh Windows worker docs ([#60](https://github.com/nekomeowww/rc/issues/60)) ([bf0e847](https://github.com/nekomeowww/rc/commit/bf0e8479355e57578e950eb05ea148370576b0a7))
* **workspaces:** list a Workspace's executions through the target index ([#58](https://github.com/nekomeowww/rc/issues/58)) ([c7dd84e](https://github.com/nekomeowww/rc/commit/c7dd84ea8bb8f7a923a725b8390282ce60eff1ac))
* **workspaces:** map GPU requests to the controller's resource names and report unschedulable runtimes ([#245](https://github.com/nekomeowww/rc/issues/245)) ([10ca913](https://github.com/nekomeowww/rc/commit/10ca91330597b37f52eaef505a725e0fcc3fdd4b))
* **workspaces:** preserve Get NotFound error when creating Data Plane Secrets ([#103](https://github.com/nekomeowww/rc/issues/103)) ([4855c66](https://github.com/nekomeowww/rc/commit/4855c6677f9ce327b10c90212df59832aa18e33c))
* **workspaces:** remount hot Worktrees whose helper Pod exited ([#247](https://github.com/nekomeowww/rc/issues/247)) ([edd0f75](https://github.com/nekomeowww/rc/commit/edd0f7550a1ae7fc70cb57f2b2650b6cba3231bc))
* **workspaces:** report the generation a Workspace reconcile read ([#238](https://github.com/nekomeowww/rc/issues/238)) ([61dddeb](https://github.com/nekomeowww/rc/commit/61dddebd5fb395cdbae65971a83bed2ed93fcae2))
* **workspaces:** report WaitForFirstConsumer home storage instead of hanging ([#68](https://github.com/nekomeowww/rc/issues/68)) ([dbd90ff](https://github.com/nekomeowww/rc/commit/dbd90ffa8822c81d4a66b42f2ba541dbae692dd7))
* **workspaces:** require explicit temporary runs ([#16](https://github.com/nekomeowww/rc/issues/16)) ([7d16a48](https://github.com/nekomeowww/rc/commit/7d16a480cbbe421164cc182db741baabc8c9ea17))
* **workspaces:** skip S3 archive on unbound PVCs and stop counting transient Unschedulable as start failure ([#344](https://github.com/nekomeowww/rc/issues/344)) ([c0b20a1](https://github.com/nekomeowww/rc/commit/c0b20a171d2603785fb0a1cc1a3b3ef1f98400f8))


### Performance Improvements

* **docker,workspaces:** cut first-docker boot to ~2.2s and warm wake by ~4-5s ([#347](https://github.com/nekomeowww/rc/issues/347)) ([f32fd4a](https://github.com/nekomeowww/rc/commit/f32fd4aefe1df78c2cb1650116d4e271acdd10ce))
* **exec:** return as soon as the process exits and stop serializing reconciles ([#75](https://github.com/nekomeowww/rc/issues/75)) ([53e355f](https://github.com/nekomeowww/rc/commit/53e355faa7a2b1573af3f5493747a605cb74f7ae))
* **rcctl:** share one connection and skip API discovery ([#79](https://github.com/nekomeowww/rc/issues/79)) ([a35c626](https://github.com/nekomeowww/rc/commit/a35c626124f832a4b40c7635d4dd764fe20ca73e))
* **worktrees:** initialize checkouts in cloned roots ([#45](https://github.com/nekomeowww/rc/issues/45)) ([691d40a](https://github.com/nekomeowww/rc/commit/691d40afcd93e2e8299e4cfa1810c49ac4ed4666))


### Code Refactoring

* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57)) ([b69d714](https://github.com/nekomeowww/rc/commit/b69d714e641de24d0c1ebf1c341525a4b00859be))

## [0.41.1](https://github.com/nekomeowww/rc/compare/v0.41.0...v0.41.1) (2026-12-11)


### Performance Improvements

* **docker,workspaces:** cut first-docker boot to ~2.2s and warm wake by ~4-5s ([#347](https://github.com/nekomeowww/rc/issues/347)) ([f32fd4a](https://github.com/nekomeowww/rc/commit/f32fd4aefe1df78c2cb1650116d4e271acdd10ce))

## [0.41.0](https://github.com/nekomeowww/rc/compare/v0.40.0...v0.41.0) (2026-12-11)


### ⚠ BREAKING CHANGES

* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71))
* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34))

### Features

* add doctor and safe prune commands ([#55](https://github.com/nekomeowww/rc/issues/55)) ([7444575](https://github.com/nekomeowww/rc/commit/74445755434df4406a9d76a0e890f03199cfdfd5))
* add JavaScript tooling to Codex image ([#11](https://github.com/nekomeowww/rc/issues/11)) ([dabce92](https://github.com/nekomeowww/rc/commit/dabce925e2da4fffd5ed46b0150d13cd82844e1f))
* add persistent agent workspaces ([68e3d23](https://github.com/nekomeowww/rc/commit/68e3d23025c4732d7d809ed6d88e098d51775f36))
* add workspace execution retention and transcript cleanup ([#54](https://github.com/nekomeowww/rc/issues/54)) ([12b11f2](https://github.com/nekomeowww/rc/commit/12b11f2995765f12aaebd079737aaa937c34e62e))
* add workspace lifecycle retention ([#53](https://github.com/nekomeowww/rc/issues/53)) ([bcc37b3](https://github.com/nekomeowww/rc/commit/bcc37b356757d56509f4cf324ae1faa6f4ce8233))
* **api:** add ActorSpec.Env and ActorExecutor.Endpoint CRD fields ([#339](https://github.com/nekomeowww/rc/issues/339)) ([13f99fc](https://github.com/nekomeowww/rc/commit/13f99fcd61686fe8a3c61a6029452b644df14801))
* **api:** add Workspace storage archive spec, status, and CRD manifests ([#336](https://github.com/nekomeowww/rc/issues/336)) ([95780a1](https://github.com/nekomeowww/rc/commit/95780a1e891f238ad46df176d0bdf180ed13e768))
* **credentials:** project native SSH config ([#3](https://github.com/nekomeowww/rc/issues/3)) ([404645a](https://github.com/nekomeowww/rc/commit/404645accd6f019374e01290378329dd008685b6))
* **datad:** add configurable CORS support to HTTP Data Plane Gateway ([#138](https://github.com/nekomeowww/rc/issues/138)) ([83916e0](https://github.com/nekomeowww/rc/commit/83916e020f868b9b26480dd4e67a64a7a1437ea3))
* **datad:** add mTLS SSH data plane, TLS SNI listener, and gRPC auth plugin ([#123](https://github.com/nekomeowww/rc/issues/123)) ([86f42d0](https://github.com/nekomeowww/rc/commit/86f42d0f5dab0d35a93ca6563566e73d69eae748))
* **datad:** add per-IP rate limiting and smooth bandwidth shaping to gateway ([#140](https://github.com/nekomeowww/rc/issues/140)) ([add04e0](https://github.com/nekomeowww/rc/commit/add04e0faf79af7fd229991c41355a2e90fa11d1))
* **datad:** unify external gRPC auth for SSH, execd, and E2B ([#137](https://github.com/nekomeowww/rc/issues/137)) ([80382f1](https://github.com/nekomeowww/rc/commit/80382f1fd8cf743fd8abf4f04ceb9de7dba45cca))
* **dataplane:** add execd & envd Workspace Data Plane, mTLS gateway, and SDK conformance E2E ([#100](https://github.com/nekomeowww/rc/issues/100)) ([835c20c](https://github.com/nekomeowww/rc/commit/835c20c6d9b7f270fb10f0d14e18f51f9986fefe))
* **dataplane:** replace self-managed CA with SPIFFE/SPIRE mTLS ([#284](https://github.com/nekomeowww/rc/issues/284)) ([a479116](https://github.com/nekomeowww/rc/commit/a47911649d85fab418393d1d5f080614c13eb0fe))
* define credential ([1c480e7](https://github.com/nekomeowww/rc/commit/1c480e70fc6e8b140442ca1b9fe2b8ab61c4166c))
* **detect:** add toolchain detection, shared formats, and tool managers ([#195](https://github.com/nekomeowww/rc/issues/195)) ([3fde345](https://github.com/nekomeowww/rc/commit/3fde34557b748ab2513581ad4a0ca382528d510e))
* **devcontainer:** model devcontainer.json and Dev Container Features ([#201](https://github.com/nekomeowww/rc/issues/201)) ([84aa347](https://github.com/nekomeowww/rc/commit/84aa34772f5d02e691d6394a907b462ee651f5f2))
* **docker:** add lazy socket activation, Block volumeMode, and archive placement propagation ([#343](https://github.com/nekomeowww/rc/issues/343)) ([5867f2e](https://github.com/nekomeowww/rc/commit/5867f2ea3d0052a56b5d2128d28a83065b625fd4))
* **enva:** add a tar package that extracts archives safely ([#215](https://github.com/nekomeowww/rc/issues/215)) ([618efb0](https://github.com/nekomeowww/rc/commit/618efb00f8c6d5b44523249a818fb6c6b19750fc))
* **enva:** add an OCI registry client ([#217](https://github.com/nekomeowww/rc/issues/217)) ([f7c1a43](https://github.com/nekomeowww/rc/commit/f7c1a433086c882f14d2bd2d123870d0695825d4))
* **enva:** add fspath, validated slash path values ([#254](https://github.com/nekomeowww/rc/issues/254)) ([2de9826](https://github.com/nekomeowww/rc/commit/2de9826414ea6f72dee5271e40b6bb66fa5830ed))
* **enva:** add helpers to redact secrets, copy files, and merge env ([#214](https://github.com/nekomeowww/rc/issues/214)) ([8a57347](https://github.com/nekomeowww/rc/commit/8a57347654be9560c3827186a9c895f84d1814db))
* **enva:** add the build report and progress events ([#216](https://github.com/nekomeowww/rc/issues/216)) ([e7404e8](https://github.com/nekomeowww/rc/commit/e7404e8782d177632ae02733d1f44cba497f3fd4))
* **enva:** add the steps, package installers, and overlay builders ([#219](https://github.com/nekomeowww/rc/issues/219)) ([c2cdc95](https://github.com/nekomeowww/rc/commit/c2cdc9525c67e72feee9b7d8e0756b80e845efb3))
* **enva:** build EnvSpecs in place in three stages ([#167](https://github.com/nekomeowww/rc/issues/167)) ([2b0ce12](https://github.com/nekomeowww/rc/commit/2b0ce120baf7d298efab33d8146603666cd60371))
* **enva:** fetch Dev Container Features from OCI registries ([#218](https://github.com/nekomeowww/rc/issues/218)) ([780eebc](https://github.com/nekomeowww/rc/commit/780eebc8e2e5bb26078b33c4ba1a8b9c0e4a7107))
* **enva:** install mise tools and mise overlays from their config files ([#233](https://github.com/nekomeowww/rc/issues/233)) ([9775085](https://github.com/nekomeowww/rc/commit/9775085291e3d28c0de13c3786a00083d3368973))
* **enva:** plan units with input digests and install them into given paths ([#240](https://github.com/nekomeowww/rc/issues/240)) ([283c536](https://github.com/nekomeowww/rc/commit/283c5363f79e0c30ea7da33165b4c1988cb43ef1))
* **enva:** propose an EnvSpec from the files an edit session changed ([#220](https://github.com/nekomeowww/rc/issues/220)) ([b9f5876](https://github.com/nekomeowww/rc/commit/b9f58763def116346294bf81d3190f9073255b15))
* **enva:** replay an EnvSpec on any host and describe runs with builder.Config ([#221](https://github.com/nekomeowww/rc/issues/221)) ([16ee8b0](https://github.com/nekomeowww/rc/commit/16ee8b0432ea2b40958c84e0614a8295f0284cdc))
* **envcache:** key environment cache units and lay out their artifacts ([#241](https://github.com/nekomeowww/rc/issues/241)) ([47cb973](https://github.com/nekomeowww/rc/commit/47cb97392506f25cc39ef01b35061483c1def4aa))
* **envspec:** add the EnvSpec v1 enums ([#196](https://github.com/nekomeowww/rc/issues/196)) ([628010e](https://github.com/nekomeowww/rc/commit/628010e21f945cd26aa91a406b7277ce796e9a07))
* **envspec:** add the EnvSpec v1 types and strict decoding ([#197](https://github.com/nekomeowww/rc/issues/197)) ([b6b30de](https://github.com/nekomeowww/rc/commit/b6b30deb839b210a2dd1b1016e79ab89aa20b7ee))
* **envspec:** build an EnvSpec from toolchain detection results ([#208](https://github.com/nekomeowww/rc/issues/208)) ([13b0085](https://github.com/nekomeowww/rc/commit/13b00854bcbb8b90bb5ac59d24bd07447749f632))
* **envspec:** compute EnvSpec build keys and content hashes ([#200](https://github.com/nekomeowww/rc/issues/200)) ([5ba148e](https://github.com/nekomeowww/rc/commit/5ba148e39af62295bdddae355a09b8193a644ee6))
* **envspec:** convert devcontainer.json into an EnvSpec ([#206](https://github.com/nekomeowww/rc/issues/206)) ([758622a](https://github.com/nekomeowww/rc/commit/758622a1d7429e1831f64f67af389ad9c3361531))
* **envspec:** export the EnvSpec v1 JSON Schema ([#198](https://github.com/nekomeowww/rc/issues/198)) ([1a40adb](https://github.com/nekomeowww/rc/commit/1a40adb4ed55873aa271eef35667fc5ff7ddcee6))
* **envspec:** validate EnvSpecs field by field ([#199](https://github.com/nekomeowww/rc/issues/199)) ([5a5c521](https://github.com/nekomeowww/rc/commit/5a5c5215b0fb281117eae9ba560d0eee5be71412))
* expire finished WorkspaceExecs and let supervisors own history ([#71](https://github.com/nekomeowww/rc/issues/71)) ([29d5fb7](https://github.com/nekomeowww/rc/commit/29d5fb7273ae62d7f6b744acf60c11c6578a3898))
* **fslayer:** capture root filesystem changes as an OCI layer ([#165](https://github.com/nekomeowww/rc/issues/165)) ([21f7460](https://github.com/nekomeowww/rc/commit/21f7460a6daa86e5bb4cda95c995ece31c7fbccb))
* **images:** add Antigravity CLI (agy) runner image variant ([#155](https://github.com/nekomeowww/rc/issues/155)) ([8f544ad](https://github.com/nekomeowww/rc/commit/8f544ad5b3da643ed70422a1735c86bb49358fba))
* **images:** add Claude Code runner image variant ([#153](https://github.com/nekomeowww/rc/issues/153)) ([0cf507c](https://github.com/nekomeowww/rc/commit/0cf507c15726111cdd3fb5ca1161c951eaf719be))
* **images:** add native build toolchains ([#25](https://github.com/nekomeowww/rc/issues/25)) ([f052c91](https://github.com/nekomeowww/rc/commit/f052c916bfc9e982bf4eea007e8821c091a5ba17))
* **images:** add runner-agents image bundling Claude Code, Codex, and agy ([#190](https://github.com/nekomeowww/rc/issues/190)) ([508c38c](https://github.com/nekomeowww/rc/commit/508c38c9e28a589e96c6a40236645541229a521c))
* **images:** add tmux to the Linux runner images ([#89](https://github.com/nekomeowww/rc/issues/89)) ([d3bf630](https://github.com/nekomeowww/rc/commit/d3bf630c66a7f86a80a1a25b0513a6c6dbc32b33))
* **images:** add Wayland runner runtime ([#7](https://github.com/nekomeowww/rc/issues/7)) ([fa1651a](https://github.com/nekomeowww/rc/commit/fa1651a410d1b9fb7e1e08b87b1e83afdb48d70f))
* **images:** install vim in the workspace runner ([#328](https://github.com/nekomeowww/rc/issues/328)) ([6fffd9c](https://github.com/nekomeowww/rc/commit/6fffd9c6ecfb2a326ddce3cf829fef06128530c2))
* isolate persistent volume claim identities ([#49](https://github.com/nekomeowww/rc/issues/49)) ([9d6872c](https://github.com/nekomeowww/rc/commit/9d6872cce809c6ac1396dda1eed4a60480d45e99))
* **jcs:** add RFC 8785 JSON canonicalization ([#194](https://github.com/nekomeowww/rc/issues/194)) ([f6f8c87](https://github.com/nekomeowww/rc/commit/f6f8c87c9555eff9e3aa68b294583340fd179f55))
* make worktree clone storage recoverable ([#50](https://github.com/nekomeowww/rc/issues/50)) ([6bd3561](https://github.com/nekomeowww/rc/commit/6bd35613886037afa67c45b50616994dfd13ef8c))
* make Worktree lifecycle operations safe ([#14](https://github.com/nekomeowww/rc/issues/14)) ([b9649ae](https://github.com/nekomeowww/rc/commit/b9649ae01e2ba1417c23fd2321490837f9d6c9bf))
* manage generated worktree ownership ([#51](https://github.com/nekomeowww/rc/issues/51)) ([1d168a8](https://github.com/nekomeowww/rc/commit/1d168a8dba5bec69635b75b1796527bdee5c48bd))
* **metrics:** add OTel-compliant workspace and datad gateway metrics ([#263](https://github.com/nekomeowww/rc/issues/263)) ([616cdd0](https://github.com/nekomeowww/rc/commit/616cdd0936afa59e2ddd54c960a37fffaa7fad89))
* **needy:** add rc's needy helpers ([#92](https://github.com/nekomeowww/rc/issues/92)) ([8ce60c9](https://github.com/nekomeowww/rc/commit/8ce60c9a0076b3093769368eaa950c53189d70ee))
* **needy:** reconcile ActorSpec.Env and isolated per-Actor Endpoint Bridge Pods ([#322](https://github.com/nekomeowww/rc/issues/322)) ([8e135af](https://github.com/nekomeowww/rc/commit/8e135af40ef2e7f74e05d0d230efd09d1b51a8ec))
* **needy:** support host_fs and executor endpoint in profile package ([#340](https://github.com/nekomeowww/rc/issues/340)) ([4643837](https://github.com/nekomeowww/rc/commit/4643837e1ed552578e0c385ff856d00b55df8259))
* **pkg:** add pkg/apierrors and execd/envd protocol error mappers ([#128](https://github.com/nekomeowww/rc/issues/128)) ([86706d8](https://github.com/nekomeowww/rc/commit/86706d8427dfb79d4eec912333f64b9afa1a3fb7))
* **pkg:** add pkg/echox generic Response wrapper and route Register ([#130](https://github.com/nekomeowww/rc/issues/130)) ([8e2e62d](https://github.com/nekomeowww/rc/commit/8e2e62d7ee30ec9fdad68b1d32edd15093ce1514))
* **pkg:** add pkg/syncx concurrency primitives (Semaphore, Queue, Poller) ([#129](https://github.com/nekomeowww/rc/issues/129)) ([438bed5](https://github.com/nekomeowww/rc/commit/438bed51df6749b427a9a84aa8e6c75f8d6c8a01))
* **rc-kube:** apply and build environments, and snapshot edit sessions ([#225](https://github.com/nekomeowww/rc/issues/225)) ([c1b5361](https://github.com/nekomeowww/rc/commit/c1b536141252051b172cd0bb74d6cfc617681940))
* **rc-kube:** write activation scripts and rc-env for per-shell environment switching ([#224](https://github.com/nekomeowww/rc/issues/224)) ([2404777](https://github.com/nekomeowww/rc/commit/24047771b0cd725b703dd867a24f6b3f7d5ca665))
* **rc:** add repository and worktree resources ([5a548a4](https://github.com/nekomeowww/rc/commit/5a548a4976fa4dd9e7bd8ae178aa5e3f00de0755))
* **rcctl:** add --label, Workspace CPU and memory flags, and multi-Worktree mounts ([#236](https://github.com/nekomeowww/rc/issues/236)) ([c76233e](https://github.com/nekomeowww/rc/commit/c76233ec43abf005c8d97694f636f5c486a68f20))
* **rcctl:** add cp for files and directories in a running Workspace ([#73](https://github.com/nekomeowww/rc/issues/73)) ([cd0bb27](https://github.com/nekomeowww/rc/commit/cd0bb27828345a4fa4baf04ee73c18de27253b45))
* **rcctl:** add npm registry shortcut ([#24](https://github.com/nekomeowww/rc/issues/24)) ([0b4db26](https://github.com/nekomeowww/rc/commit/0b4db26715ab91b3e7e1e1696f42f8f4aa32a561))
* **rcctl:** create mountless workspaces without selectors ([#1](https://github.com/nekomeowww/rc/issues/1)) ([2389c8c](https://github.com/nekomeowww/rc/commit/2389c8cefaf9c7e0e3be741006f996737619fb7d))
* **rcctl:** improve resource output ([#13](https://github.com/nekomeowww/rc/issues/13)) ([e5129f5](https://github.com/nekomeowww/rc/commit/e5129f5531d7122422a6aea68c9aab6563cb6a03))
* **rcctl:** list processes from each running supervisor ([#70](https://github.com/nekomeowww/rc/issues/70)) ([e9f415e](https://github.com/nekomeowww/rc/commit/e9f415e1fa5f264319cd78fee755d4d7442fe0c2))
* **rcctl:** list, get, and show WorkspaceEnvironments; default create's StorageClass ([#231](https://github.com/nekomeowww/rc/issues/231)) ([08b5a9f](https://github.com/nekomeowww/rc/commit/08b5a9f5d3b68ea4aeb034c95b7ef048ef825ee9))
* **rcctl:** review and commit the files of edit sessions, build Environments from EnvSpecs, and create multi-environment Workspaces ([#227](https://github.com/nekomeowww/rc/issues/227)) ([9a6f60f](https://github.com/nekomeowww/rc/commit/9a6f60f10f7e98406f77818267861beebe277f51))
* **rcctl:** support GPU resource flags ([#2](https://github.com/nekomeowww/rc/issues/2)) ([8077fd4](https://github.com/nekomeowww/rc/commit/8077fd478d1cf8ed980a97a28b5eb945ac186d7b))
* **rcctl:** support OSC 7577 program resume and scrub OSC7577_TOKEN ([#331](https://github.com/nekomeowww/rc/issues/331)) ([261b853](https://github.com/nekomeowww/rc/commit/261b85331c73e61de640f1760f502b11ee748ce6))
* **rckube:** add enva stacking, env export, JSON output, and error hints ([#281](https://github.com/nekomeowww/rc/issues/281)) ([0fffa91](https://github.com/nekomeowww/rc/commit/0fffa91aa87c4f3813372adb030fcaf02566813c))
* **rckube:** record process history in the supervisor ([#69](https://github.com/nekomeowww/rc/issues/69)) ([57d7440](https://github.com/nekomeowww/rc/commit/57d7440717fb37afab66ca1cc328a2fecd933c20))
* **rckube:** replace rc-env shell function with enva CLI ([#279](https://github.com/nekomeowww/rc/issues/279)) ([f2ced7b](https://github.com/nekomeowww/rc/commit/f2ced7b7d178431148cf810425fdb8e46123b2ba))
* release ([4273a51](https://github.com/nekomeowww/rc/commit/4273a5111ea6afbc8a13928b51a21c14e9b84c6f))
* replace AgentProcess with WorkspaceExec and flatten execution commands ([#34](https://github.com/nekomeowww/rc/issues/34)) ([40475e3](https://github.com/nekomeowww/rc/commit/40475e36a883cf033e7a67f7ce27f756580d2b50))
* **repositories:** add explicit Repository sync ([#44](https://github.com/nekomeowww/rc/issues/44)) ([50f37df](https://github.com/nekomeowww/rc/commit/50f37dfcdc5e6979ee31c68c1d2ec8cc3055a61a))
* **repositories:** name failed submodules and add failurePolicy Continue ([#66](https://github.com/nekomeowww/rc/issues/66)) ([3cc21b8](https://github.com/nekomeowww/rc/commit/3cc21b81c385014b46d7d360563d07ceb67f13ce))
* run needy Actors and executor Workspaces from the manager ([#96](https://github.com/nekomeowww/rc/issues/96)) ([45f498d](https://github.com/nekomeowww/rc/commit/45f498df6b60906d2b29d5386e10b645513ec6fb))
* **runner:** include common development tools ([a01a3db](https://github.com/nekomeowww/rc/commit/a01a3dba004fb702f7991d28f2d7f0700002fa3c))
* **runner:** include GitHub CLI ([#40](https://github.com/nekomeowww/rc/issues/40)) ([60dbf8c](https://github.com/nekomeowww/rc/commit/60dbf8cceeab1836abef19e879e8a32bcb5bc3a4))
* **runner:** include LobeHub CLI ([5456961](https://github.com/nekomeowww/rc/commit/5456961735ce15cc80db0d51417a25f915d3e3ec))
* **runner:** include Playwright Chromium dependencies ([17769f9](https://github.com/nekomeowww/rc/commit/17769f9d223086354d04886f650d3e6bb97bc0f5))
* **skills:** add rc workflow skills ([#21](https://github.com/nekomeowww/rc/issues/21)) ([29f0483](https://github.com/nekomeowww/rc/commit/29f0483f159a9c692e92a530d7d360334a35683e))
* support registering gh cli credential ([edde117](https://github.com/nekomeowww/rc/commit/edde11760d3dfc47c005e0db2280a1683a816472))
* support Windows repository and worktree mounts ([#33](https://github.com/nekomeowww/rc/issues/33)) ([f392f92](https://github.com/nekomeowww/rc/commit/f392f92e8d6d33df66730ba57438903108413c1c))
* **telemetry:** add OpenTelemetry SDK, traceparent, Echo v5, otelhttp, and otelgrpc integration ([#260](https://github.com/nekomeowww/rc/issues/260)) ([be76008](https://github.com/nekomeowww/rc/commit/be760083dbc2a5f2a3b661ba31985e58066fcd22))
* **tlsmux:** support pre-TLS plaintext SSH multiplexing on unified port ([#146](https://github.com/nekomeowww/rc/issues/146)) ([0a4157b](https://github.com/nekomeowww/rc/commit/0a4157b4a43cd268750400d774f0ce9f321fea09))
* **toolchains:** detect language toolchains ported from railpack and new-dockerfile ([#207](https://github.com/nekomeowww/rc/issues/207)) ([54a642a](https://github.com/nekomeowww/rc/commit/54a642a3679737d6473b6487aa2c037b002e06ef))
* **workspaces:** add Darwin runtime platform support ([#28](https://github.com/nekomeowww/rc/issues/28)) ([ca2c944](https://github.com/nekomeowww/rc/commit/ca2c94475add8a9b6aceb84f36afa4cc75eb80a7))
* **workspaces:** add multi-environment Workspaces and EnvSpec-defined Environments to the API ([#222](https://github.com/nekomeowww/rc/issues/222)) ([9e173ec](https://github.com/nekomeowww/rc/commit/9e173ec8515ac52806c1dd9ac72e6f0af3d144eb))
* **workspaces:** add on-demand Docker daemon (DinD sidecar) support ([#293](https://github.com/nekomeowww/rc/issues/293)) ([faf9470](https://github.com/nekomeowww/rc/commit/faf947022e7a7e8ab9600cf2a0934415a397aaa5))
* **workspaces:** add the Actor resource ([#95](https://github.com/nekomeowww/rc/issues/95)) ([2ab117d](https://github.com/nekomeowww/rc/commit/2ab117d40f12504b31279e30f97344935fd67f59))
* **workspaces:** add Windows runtime platform support ([#18](https://github.com/nekomeowww/rc/issues/18)) ([75171af](https://github.com/nekomeowww/rc/commit/75171af6a774ba86546abbe48dd3f0b56a6e2ad3))
* **workspaces:** attach credentials during creation ([#5](https://github.com/nekomeowww/rc/issues/5)) ([f228d75](https://github.com/nekomeowww/rc/commit/f228d75635f70c408e048c9b1cbce0b7d6f48acb))
* **workspaces:** hide the Kubernetes environment without a token ([#84](https://github.com/nekomeowww/rc/issues/84)) ([9605d5e](https://github.com/nekomeowww/rc/commit/9605d5ef3f693394d906894f2faae304df1de97a))
* **workspaces:** hot mount Linux Worktrees by default ([#46](https://github.com/nekomeowww/rc/issues/46)) ([dcc03d4](https://github.com/nekomeowww/rc/commit/dcc03d47edc75f0077e40d49c9e55870b44d50f3))
* **workspaces:** inject rc-kube from the controller ([#85](https://github.com/nekomeowww/rc/issues/85)) ([5f03fe9](https://github.com/nekomeowww/rc/commit/5f03fe90aaf48570e412d8e16d0cd42cd9cdf1ce))
* **workspaces:** let a Workspace serve as a needy executor ([#93](https://github.com/nekomeowww/rc/issues/93)) ([d1ad5c5](https://github.com/nekomeowww/rc/commit/d1ad5c5ee23aeb50d779b45e2a25f1299008f2ee))
* **workspaces:** mount LXCFS files into Linux runtime Pods ([#83](https://github.com/nekomeowww/rc/issues/83)) ([d830208](https://github.com/nekomeowww/rc/commit/d8302080c39e366858ecdd19ffbee9d3785c0a07))
* **workspaces:** mount several environments and activate them per shell ([#228](https://github.com/nekomeowww/rc/issues/228)) ([0664bb4](https://github.com/nekomeowww/rc/commit/0664bb431f4dcd90352e2bfad60a745a0b89e1b5))
* **workspaces:** move blank Workspaces to a changed image at the next start ([#87](https://github.com/nekomeowww/rc/issues/87)) ([ab870be](https://github.com/nekomeowww/rc/commit/ab870becf76dd194ce8f83d4b13b48b3dcf53424))
* **workspaces:** optional network integration for needy ([#97](https://github.com/nekomeowww/rc/issues/97)) ([1ce6190](https://github.com/nekomeowww/rc/commit/1ce619071a5811c188e65b474f7df3c518eac541))
* **workspaces:** persist needy daemon synced files and merge baselines on state PVC ([#143](https://github.com/nekomeowww/rc/issues/143)) ([987476f](https://github.com/nekomeowww/rc/commit/987476f74896565e6eabe85bb18231769d948684))
* **workspaces:** project AgentCredentialRefs and CredentialRefs into Workspace Pod ([#333](https://github.com/nekomeowww/rc/issues/333)) ([1418581](https://github.com/nekomeowww/rc/commit/141858168a088640eae7cd4eda3caa93bb31e0f6))
* **workspaces:** record WorkspaceEnvironment revisions, build them from spec.envSpec, and add the env-tools image ([#226](https://github.com/nekomeowww/rc/issues/226)) ([a133c1a](https://github.com/nekomeowww/rc/commit/a133c1a74ff2d0c6163d5f4d5715d8aee2a9c09e))
* **workspaces:** run a needy daemon for each namespace's executors ([#94](https://github.com/nekomeowww/rc/issues/94)) ([43b1878](https://github.com/nekomeowww/rc/commit/43b1878beabdbbc453e5a1deff6cb4f7caeecc15))
* **workspaces:** runtime activity, maxRunDuration, resident services, Pod metadata, and AdmissionRejected ([#78](https://github.com/nekomeowww/rc/issues/78)) ([d596d67](https://github.com/nekomeowww/rc/commit/d596d67aff7d36327665a56a1663c8841ef1cd07))
* **workspaces:** streamline generated workspace startup ([f57e197](https://github.com/nekomeowww/rc/commit/f57e1970f8d1617ebb37adf79b854bf4569620dc))
* **workspaces:** support detached credential processes ([d61a4ee](https://github.com/nekomeowww/rc/commit/d61a4ee66fc7c23588a59e04779f07d977ad1917))
* **workspaces:** support in-place Pod resize and online PVC expansion ([#286](https://github.com/nekomeowww/rc/issues/286)) ([2b11ffe](https://github.com/nekomeowww/rc/commit/2b11ffef7c11c7716f809de76ca42d3cc8fc7cb3))
* **workspaces:** support WaitForFirstConsumer and S3 kopia storage archiving ([#334](https://github.com/nekomeowww/rc/issues/334)) ([3fb8ff3](https://github.com/nekomeowww/rc/commit/3fb8ff3b37bde5600add6e3537342d19903a9dc4))
* **worktrees:** show age in kubectl output ([#15](https://github.com/nekomeowww/rc/issues/15)) ([b7fcc96](https://github.com/nekomeowww/rc/commit/b7fcc96304b2b1171630238080c6e7dbdbcfcfc7))


### Bug Fixes

* **ci:** use distinct concurrency groups in reusable image release workflows ([#157](https://github.com/nekomeowww/rc/issues/157)) ([7a9f8c8](https://github.com/nekomeowww/rc/commit/7a9f8c80453d6ed6635e6a643229ee5337073887))
* **cli:** allow owner to mount deferred Worktrees ([#42](https://github.com/nekomeowww/rc/issues/42)) ([c64b463](https://github.com/nekomeowww/rc/commit/c64b463d7397845196c0a05a629453715d2d7810))
* **controller:** preserve ready worktrees after job cleanup ([#39](https://github.com/nekomeowww/rc/issues/39)) ([9f64cc1](https://github.com/nekomeowww/rc/commit/9f64cc1a46f60b3bae8c905f2a4a54fc71e4119d))
* **controller:** prevent CreationTimestamp fallback in workspace start duration metrics ([#274](https://github.com/nekomeowww/rc/issues/274)) ([d02cdc2](https://github.com/nekomeowww/rc/commit/d02cdc29df65cfadccc68e7321c4a399d83ed228))
* **credentials:** preserve private projection permissions ([#4](https://github.com/nekomeowww/rc/issues/4)) ([92b7dc0](https://github.com/nekomeowww/rc/commit/92b7dc0c81209bb1a43234cf02f44db2101643ae))
* **deps:** update deps.dev/util/semver digest to 8151369 ([#296](https://github.com/nekomeowww/rc/issues/296)) ([208356d](https://github.com/nekomeowww/rc/commit/208356d11bf62defecf3f21018a74b96ae72f194))
* **deps:** update k8s.io/utils digest to 229abab ([#262](https://github.com/nekomeowww/rc/issues/262)) ([fd3a503](https://github.com/nekomeowww/rc/commit/fd3a503cd78264586a5c25e5796dc48ac0eb89f4))
* **deps:** update module github.com/docker/cli to v29.10.1+incompatible ([#230](https://github.com/nekomeowww/rc/issues/230)) ([e6e7dfa](https://github.com/nekomeowww/rc/commit/e6e7dfa66d6ce82b8b75f638274cc7aa1a3e9b5d))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.4 ([#154](https://github.com/nekomeowww/rc/issues/154)) ([274b431](https://github.com/nekomeowww/rc/commit/274b431ff7067c26cb2e9d5568dd0c24961931d0))
* **deps:** update module github.com/jedib0t/go-pretty/v6 to v6.9.5 ([#299](https://github.com/nekomeowww/rc/issues/299)) ([d07a35d](https://github.com/nekomeowww/rc/commit/d07a35d83b3ebe4dcba25c3bccde437c7e66b88c))
* **deps:** update module github.com/onsi/ginkgo/v2 to v2.35.0 ([#158](https://github.com/nekomeowww/rc/issues/158)) ([d95f3b9](https://github.com/nekomeowww/rc/commit/d95f3b9143f6bb6000b4e24a4cc919b92d4fb890))
* **deps:** update module golang.org/x/crypto to v0.59.0 ([#127](https://github.com/nekomeowww/rc/issues/127)) ([b3e558e](https://github.com/nekomeowww/rc/commit/b3e558e0cf97a1039f54ad0ac271575b134dbf33))
* **deps:** update module golang.org/x/crypto to v0.60.0 ([#242](https://github.com/nekomeowww/rc/issues/242)) ([6a4e49f](https://github.com/nekomeowww/rc/commit/6a4e49f0e89e736b7a55a41bdd25ad3666d6007a))
* **deps:** update module golang.org/x/sys to v0.51.0 ([#326](https://github.com/nekomeowww/rc/issues/326)) ([b20bba1](https://github.com/nekomeowww/rc/commit/b20bba1d75f840efa61f06aab0887473345a431c))
* **deps:** update onsi test dependencies ([#300](https://github.com/nekomeowww/rc/issues/300)) ([cd287e3](https://github.com/nekomeowww/rc/commit/cd287e375d5ef3a9bf717c1bfdba22fcc5eddbe8))
* **deps:** update opentelemetry-go monorepo to v1.48.0 ([#265](https://github.com/nekomeowww/rc/issues/265)) ([de172b7](https://github.com/nekomeowww/rc/commit/de172b7971074efa407f4fe185e3a44d8636671e))
* **deps:** update opentelemetry-go-contrib monorepo to v0.73.0 ([#266](https://github.com/nekomeowww/rc/issues/266)) ([606a9d1](https://github.com/nekomeowww/rc/commit/606a9d18115d5c315925b57cc53a396bf9b64944))
* **docker:** include embedded workspace archive scripts in .dockerignore ([#338](https://github.com/nekomeowww/rc/issues/338)) ([b55f242](https://github.com/nekomeowww/rc/commit/b55f242475cde79bd104bc220cf508d522ddb99d))
* **enva:** avoid ETXTBSY flake in install tests ([#256](https://github.com/nekomeowww/rc/issues/256)) ([bf98c35](https://github.com/nekomeowww/rc/commit/bf98c35f06b5dbc2aadc7c7063fa7e943d99601f))
* **enva:** detect what the benchmark repositories declare ([#235](https://github.com/nekomeowww/rc/issues/235)) ([0526100](https://github.com/nekomeowww/rc/commit/0526100e3ac20e44aec5d62df8167ad88beec80a))
* **enva:** restore benchmark fixtures and keep Renovate out of testdata ([#249](https://github.com/nekomeowww/rc/issues/249)) ([2eadf6f](https://github.com/nekomeowww/rc/commit/2eadf6fd06432e7dffaef02657d318d71bf2af28))
* **exec:** pipe stdin to end of file and never lose or repeat output ([#74](https://github.com/nekomeowww/rc/issues/74)) ([734b9fc](https://github.com/nekomeowww/rc/commit/734b9fcca547a75743a196786700fb09de919264))
* **gateway:** avoid passing typed-nil authenticator to HTTP and SSH servers ([#330](https://github.com/nekomeowww/rc/issues/330)) ([a70d882](https://github.com/nekomeowww/rc/commit/a70d882ed83cbfd557293fe24ba0451e052eff3b))
* **images:** allow images/packages/** in .dockerignore ([#290](https://github.com/nekomeowww/rc/issues/290)) ([c9152da](https://github.com/nekomeowww/rc/commit/c9152dad9a28e75121bd5cf7b083dbcf5bfabb72))
* **images:** correct Python 3.14.10 Windows installer SHA-256 ([2f4811a](https://github.com/nekomeowww/rc/commit/2f4811a30450873aec6c5c45094293ff7b3f48e2))
* **images:** decode byte[] responses when reading upstream SHA-256 lists on Windows ([56a4c2a](https://github.com/nekomeowww/rc/commit/56a4c2ae51c6203f1b944026f8ef3ccd212896f3))
* **images:** harden Windows runtime and local caches ([#32](https://github.com/nekomeowww/rc/issues/32)) ([e112eb0](https://github.com/nekomeowww/rc/commit/e112eb0af250881bd249576b53cf4ae2c68c7866))
* **images:** make Windows runner build compatible with LTSC 2025 ([cfeb0ac](https://github.com/nekomeowww/rc/commit/cfeb0ac0cd45ee9df934a2d25cb7f61b1105fe47))
* **images:** ship sftp-server in the Linux runner images ([#99](https://github.com/nekomeowww/rc/issues/99)) ([08351ab](https://github.com/nekomeowww/rc/commit/08351ab2532ba4eb83751116e2ffed07870f0fbb))
* **paths:** eliminate cross-OS path traversal and slash/filepath confusion with fspath ([#257](https://github.com/nekomeowww/rc/issues/257)) ([699011b](https://github.com/nekomeowww/rc/commit/699011b6bde0453fbea6de0d0aef3aba6478a9e2))
* persist Codex pnpm store outside worktrees ([#12](https://github.com/nekomeowww/rc/issues/12)) ([d794ed3](https://github.com/nekomeowww/rc/commit/d794ed3be93839763accff07d35c3b3f893f373c))
* raise execution history limit to 15000 ([#56](https://github.com/nekomeowww/rc/issues/56)) ([9acf0fd](https://github.com/nekomeowww/rc/commit/9acf0fd3465e77917df486b47f14d9ef489a8d0f))
* **rc-kube:** use absolute paths in TestSessionIgnore on Windows ([#252](https://github.com/nekomeowww/rc/issues/252)) ([2b7e07e](https://github.com/nekomeowww/rc/commit/2b7e07e42761ce9ab90411d6740b20f9bfdf7e5a))
* **rcctl:** make terminal resize portable ([9b64a93](https://github.com/nekomeowww/rc/commit/9b64a935e58f49344a0d0b4fb41156aaa967939f))
* **rcctl:** retry Workspace mount updates that conflict with other writers ([#243](https://github.com/nekomeowww/rc/issues/243)) ([a1fb5a0](https://github.com/nekomeowww/rc/commit/a1fb5a021d4b82d76a948faa16be1a931f21e4b5))
* **rcctl:** support workspace mount access modes ([#23](https://github.com/nekomeowww/rc/issues/23)) ([b3b544b](https://github.com/nekomeowww/rc/commit/b3b544b3a9c9058fef22b87e632e97541581a3fe))
* **rckube,datad:** eliminate shutdown and PTY resize races ([#136](https://github.com/nekomeowww/rc/issues/136)) ([37aab0f](https://github.com/nekomeowww/rc/commit/37aab0f97bdc9243409934b3b3a0c9ecdb64574d))
* **rckube:** handle Windows SSH and process startup failures ([#20](https://github.com/nekomeowww/rc/issues/20)) ([4dda1cd](https://github.com/nekomeowww/rc/commit/4dda1cde199b9d26783a7bcf77ce4bfcb27abca5))
* **rckube:** keep lossless attach output when the reader is slow at exit ([#86](https://github.com/nekomeowww/rc/issues/86)) ([42b8b8f](https://github.com/nekomeowww/rc/commit/42b8b8f4e62300c0054cdb3cc0f9a07b4709cb35))
* **rckube:** resolve enva child executable from child PATH ([#323](https://github.com/nekomeowww/rc/issues/323)) ([399e8b9](https://github.com/nekomeowww/rc/commit/399e8b936a4c0362e4045d2a2a3b5f7c49acf903))
* recover terminal workspace runtimes ([#52](https://github.com/nekomeowww/rc/issues/52)) ([36beda4](https://github.com/nekomeowww/rc/commit/36beda43e7a373ab44645844a07d2697bc526101))
* **release:** avoid Windows quoting and cache export failures ([71a6136](https://github.com/nekomeowww/rc/commit/71a6136135ce3b47ad79df703b2e2c3ab9f93886))
* **release:** keep installer outside goreleaser dist ([a5ba467](https://github.com/nekomeowww/rc/commit/a5ba467da50c61e12c00d2183b4cb2a937b4950e))
* **release:** link controller image to repository ([db789ff](https://github.com/nekomeowww/rc/commit/db789ff28d798df942622ec63fe246c524dbdefd))
* **release:** publish Wayland runner image ([#8](https://github.com/nekomeowww/rc/issues/8)) ([ef2565c](https://github.com/nekomeowww/rc/commit/ef2565ca427f3d1a7a54cc3f9ff6fa5fcc73a36e))
* **repositories:** fail Worktrees and RepositoryExecs fast on a failed Repository ([#65](https://github.com/nekomeowww/rc/issues/65)) ([2e3e700](https://github.com/nekomeowww/rc/commit/2e3e700a904c8e47210bab4fd2d475d0ee91a1f1))
* **repositories:** fetch only the parent before updating submodules ([#77](https://github.com/nekomeowww/rc/issues/77)) ([304aea3](https://github.com/nekomeowww/rc/commit/304aea387d94702ab0169de130c7f68042c59927))
* **repositories:** grow the filesystem of a Worktree cloned larger than its Repository ([#244](https://github.com/nekomeowww/rc/issues/244)) ([5abc0ce](https://github.com/nekomeowww/rc/commit/5abc0ce5191715550d848156f6601b80f14bb0aa))
* **repositories:** retry transient clone failures and recover from failed or recreated Repositories ([#237](https://github.com/nekomeowww/rc/issues/237)) ([c42c4da](https://github.com/nekomeowww/rc/commit/c42c4da8b0b5a94069a74f5ee7277d9c2b21c92f))
* **runner-wayland:** patch xdpw SHM capture ([#9](https://github.com/nekomeowww/rc/issues/9)) ([757d441](https://github.com/nekomeowww/rc/commit/757d44162fbe07aeb0ba20e6650a7ba1d3d916b0))
* **runtime:** reap orphan descendants when serving as PID 1 ([#43](https://github.com/nekomeowww/rc/issues/43)) ([bd95318](https://github.com/nekomeowww/rc/commit/bd953183a7f1b355b7460e55bfadd9a62aa3921b))
* **safety:** redact secret values from step errors and malformed env errors ([#304](https://github.com/nekomeowww/rc/issues/304)) ([6fba70c](https://github.com/nekomeowww/rc/commit/6fba70cd5c58678450400f4369dcc795f36480b7))
* **safety:** replace environment-specific and private identifiers ([#303](https://github.com/nekomeowww/rc/issues/303)) ([1f6bd18](https://github.com/nekomeowww/rc/commit/1f6bd183664329e0e3a5b03924bc1006991d6b7b))
* **telemetry:** default service.instance.id to uuid.NewString() ([#277](https://github.com/nekomeowww/rc/issues/277)) ([849f8f4](https://github.com/nekomeowww/rc/commit/849f8f4de236eb88dfd159272d737e0e2766a84e))
* **tests:** satisfy workspace credential lint ([#6](https://github.com/nekomeowww/rc/issues/6)) ([6e520f5](https://github.com/nekomeowww/rc/commit/6e520f557236d02d4a01e687045ce7ba4d53e0d8))
* **tlsmux:** fast-path h2 and http/1.1 ALPN to raw tls.Conn for HTTP/2 support ([#147](https://github.com/nekomeowww/rc/issues/147)) ([19bfe90](https://github.com/nekomeowww/rc/commit/19bfe9044fc3414499c1cd2eafd90d1aebe59493))
* **workspaces,rcplatform,enva:** fix env convergence, Windows env merge, and shell quoting ([#267](https://github.com/nekomeowww/rc/issues/267)) ([df47065](https://github.com/nekomeowww/rc/commit/df470656b9b46fff683568475133f22568926936))
* **workspaces:** delete exec environment Secrets after start and exclude CLAUDE_CODE_* ([#64](https://github.com/nekomeowww/rc/issues/64)) ([466b324](https://github.com/nekomeowww/rc/commit/466b32463ee3715895c923905b5a71e88268544c))
* **workspaces:** do not count a cold start as idle time ([#81](https://github.com/nekomeowww/rc/issues/81)) ([edeab99](https://github.com/nekomeowww/rc/commit/edeab997acd861aa68aaef6c6f77e5796ce6b9e3))
* **workspaces:** include darwin in unsupported OS message and refresh Windows worker docs ([#60](https://github.com/nekomeowww/rc/issues/60)) ([bf0e847](https://github.com/nekomeowww/rc/commit/bf0e8479355e57578e950eb05ea148370576b0a7))
* **workspaces:** list a Workspace's executions through the target index ([#58](https://github.com/nekomeowww/rc/issues/58)) ([c7dd84e](https://github.com/nekomeowww/rc/commit/c7dd84ea8bb8f7a923a725b8390282ce60eff1ac))
* **workspaces:** map GPU requests to the controller's resource names and report unschedulable runtimes ([#245](https://github.com/nekomeowww/rc/issues/245)) ([10ca913](https://github.com/nekomeowww/rc/commit/10ca91330597b37f52eaef505a725e0fcc3fdd4b))
* **workspaces:** preserve Get NotFound error when creating Data Plane Secrets ([#103](https://github.com/nekomeowww/rc/issues/103)) ([4855c66](https://github.com/nekomeowww/rc/commit/4855c6677f9ce327b10c90212df59832aa18e33c))
* **workspaces:** remount hot Worktrees whose helper Pod exited ([#247](https://github.com/nekomeowww/rc/issues/247)) ([edd0f75](https://github.com/nekomeowww/rc/commit/edd0f7550a1ae7fc70cb57f2b2650b6cba3231bc))
* **workspaces:** report the generation a Workspace reconcile read ([#238](https://github.com/nekomeowww/rc/issues/238)) ([61dddeb](https://github.com/nekomeowww/rc/commit/61dddebd5fb395cdbae65971a83bed2ed93fcae2))
* **workspaces:** report WaitForFirstConsumer home storage instead of hanging ([#68](https://github.com/nekomeowww/rc/issues/68)) ([dbd90ff](https://github.com/nekomeowww/rc/commit/dbd90ffa8822c81d4a66b42f2ba541dbae692dd7))
* **workspaces:** require explicit temporary runs ([#16](https://github.com/nekomeowww/rc/issues/16)) ([7d16a48](https://github.com/nekomeowww/rc/commit/7d16a480cbbe421164cc182db741baabc8c9ea17))


### Performance Improvements

* **exec:** return as soon as the process exits and stop serializing reconciles ([#75](https://github.com/nekomeowww/rc/issues/75)) ([53e355f](https://github.com/nekomeowww/rc/commit/53e355faa7a2b1573af3f5493747a605cb74f7ae))
* **rcctl:** share one connection and skip API discovery ([#79](https://github.com/nekomeowww/rc/issues/79)) ([a35c626](https://github.com/nekomeowww/rc/commit/a35c626124f832a4b40c7635d4dd764fe20ca73e))
* **worktrees:** initialize checkouts in cloned roots ([#45](https://github.com/nekomeowww/rc/issues/45)) ([691d40a](https://github.com/nekomeowww/rc/commit/691d40afcd93e2e8299e4cfa1810c49ac4ed4666))


### Code Refactoring

* deduplicate domain concepts, publish decisions in status, unify holders ([#57](https://github.com/nekomeowww/rc/issues/57)) ([b69d714](https://github.com/nekomeowww/rc/commit/b69d714e641de24d0c1ebf1c341525a4b00859be))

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
