/*
 * Locale-neutral marks of the runtime capability matrix on "Choose a Runtime", so the English
 * and Simplified Chinese pages cannot disagree. Pages supply every visible word (row titles,
 * notes, maturity labels); this module only holds marks and identifiers that are the same in
 * every language.
 *
 * Sources:
 * - Docker, GPU, volume modes, LXCFS, SPIFFE modes, resize: the built-in presets in
 *   `pkg/k8s/runtimedef/defaults.go` (tested in `defaults_test.go`).
 * - `/dev/kvm`: `content/en/guide/deploy/features/kvm.md`.
 * - Warm pools: the Support Matrix footnotes and `docs/design/runtime-profiles-and-dra-gpu.md`
 *   (pre-warmed `sysbox-runc` Pods).
 * - Warm resume: table 2 of `content/en/guide/operate/performance.md` (reference baselines,
 *   not guarantees). `runc` and Sysbox have no measured baseline.
 */

import type { RuntimePage } from '../deploy/plan'
import type { Mark } from '../shared/marks'

/** The columns of the matrix, in order. */
export const runtimeOrder: RuntimePage[] = ['runc', 'gvisor', 'kata', 'sysbox']

/**
 * `yes` and `no` are what rc allows; `partial` is allowed with a condition the note names;
 * `unknown` is a claim rc does not make (the icons are in `shared/marks.ts`); `none` shows
 * no mark, for rows that hold a value instead of a verdict.
 */
export type CapabilityMark = Mark | 'none'

export type CapabilityRowId
  = | 'untrusted'
    | 'docker'
    | 'gpu'
    | 'block'
    | 'lxcfs'
    | 'dataPlane'
    | 'resize'
    | 'noKvm'
    | 'warmPool'
    | 'platforms'
    | 'warmResume'
    | 'maturity'

export interface CapabilityCell {
  mark: CapabilityMark
  /** A short identifier shown next to the mark, such as a capability mode. */
  code?: string
}

function row(runc: CapabilityCell, gvisor: CapabilityCell, kata: CapabilityCell, sysbox: CapabilityCell): Record<RuntimePage, CapabilityCell> {
  return {
    runc,
    gvisor,
    kata,
    sysbox,
  }
}

export const capabilityCells: Record<CapabilityRowId, Record<RuntimePage, CapabilityCell>> = {
  untrusted: row(
    { mark: 'no' },
    { mark: 'yes' },
    { mark: 'yes' },
    { mark: 'unknown' },
  ),
  docker: row(
    { mark: 'partial', code: 'unsafePrivileged' },
    { mark: 'no', code: 'disabled' },
    { mark: 'yes', code: 'privileged' },
    { mark: 'yes', code: 'unprivileged' },
  ),
  gpu: row(
    { mark: 'yes', code: 'hostDevice' },
    { mark: 'yes', code: 'nvproxy' },
    { mark: 'yes', code: 'vfio' },
    { mark: 'yes', code: 'hostDevice' },
  ),
  block: row(
    { mark: 'partial', code: 'Block' },
    { mark: 'no' },
    { mark: 'yes', code: 'virtio-blk' },
    { mark: 'no' },
  ),
  // Without LXCFS a Workspace still runs: gVisor and Kata show their own `/proc`, and Sysbox
  // shows the host's. A caution, not a cross, because nothing is refused.
  lxcfs: row(
    { mark: 'yes' },
    { mark: 'partial' },
    { mark: 'partial' },
    { mark: 'partial' },
  ),
  // A plain yes means both SPIFFE modes, `CSI` and `PodCertificate`; the pages say so in a
  // note, which keeps the row on one line. Kata supports only `PodCertificate`, which needs
  // cluster configuration; its note says which.
  dataPlane: row(
    { mark: 'yes' },
    { mark: 'yes' },
    { mark: 'yes', code: 'PodCertificate' },
    { mark: 'yes' },
  ),
  // `rebuild` resizes by replacing the Pod (`ResizeModeRebuild`), so it is supported; the
  // pages' notes say that the Pod restarts.
  resize: row(
    { mark: 'yes', code: 'inPlace' },
    { mark: 'yes', code: 'rebuild' },
    { mark: 'yes', code: 'rebuild' },
    { mark: 'yes', code: 'rebuild' },
  ),
  noKvm: row(
    { mark: 'yes' },
    { mark: 'yes' },
    { mark: 'no' },
    { mark: 'yes' },
  ),
  warmPool: row(
    { mark: 'yes' },
    { mark: 'yes' },
    { mark: 'partial' },
    { mark: 'yes' },
  ),
  platforms: row(
    { mark: 'no' },
    { mark: 'no' },
    { mark: 'no' },
    { mark: 'no' },
  ),
  warmResume: row(
    { mark: 'none' },
    { mark: 'none', code: '2.3 s' },
    { mark: 'none', code: '11.3 s' },
    { mark: 'none' },
  ),
  maturity: row(
    { mark: 'none' },
    { mark: 'none' },
    { mark: 'none' },
    { mark: 'none' },
  ),
}

/**
 * The support mark of a runtime's cell in a row, or `undefined` for a row that holds a value
 * instead of a verdict (`none`).
 */
export function capabilityMark(row: CapabilityRowId, runtime: RuntimePage): Mark | undefined {
  const { mark } = capabilityCells[row][runtime]
  return mark === 'none' ? undefined : mark
}
