/*
 * Locale-neutral deployment planning shared by `CombinationGrid.vue` and `DeployWizard.vue`, so
 * the "Common combinations" grid and the wizard on the Deployment Guide cannot disagree. Pages
 * supply every visible word; this module only holds identifiers, runtime product names and
 * logos, Helm preset file names, and YAML that comes from the chart.
 *
 * Sources for the decisions below:
 * - Runtime per goal: "Common combinations" and question 1 of `content/en/guide/deploy/README.md`,
 *   `content/en/guide/deploy/runtimes/README.md`, and the built-in presets in
 *   `pkg/k8s/runtimedef/defaults.go` (gVisor disables Docker, Kata runs privileged Docker in the
 *   guest, `runc` needs the `docker.allowUnsafeDefaultRuntime` gate).
 * - Presets: the files in `charts/rc/examples/`.
 * - YAML snippets: `charts/rc/values.yaml` (`dataPlaneGateway`), and the Kata fragment in
 *   `content/en/guide/deploy/runtimes/kata.md` ("Deploy Kata CLH with lazy Docker-in-Docker").
 */

import type { RuntimeLogoName } from '../logos/RuntimeLogo.vue'

/** Isolation runtimes that a combination can name. */
export type Runtime = 'runc' | 'gvisor' | 'kata'

/** The four goals of "Common combinations". */
export type CombinationId = 'trusted' | 'untrusted' | 'untrustedDocker' | 'mixed'

export interface CombinationSpec {
  runtimes: Runtime[]
  /** A file in `charts/rc/examples/`. */
  preset: string
}

export const combinationSpecs: Record<CombinationId, CombinationSpec> = {
  trusted: { runtimes: ['runc'], preset: 'values-kind.yaml' },
  untrusted: { runtimes: ['gvisor'], preset: 'values-eks-production.yaml' },
  untrustedDocker: { runtimes: ['kata'], preset: 'values-baremetal-kata.yaml' },
  mixed: { runtimes: ['gvisor', 'kata'], preset: 'values-eks-production.yaml' },
}

export type RoleId = 'local' | 'team' | 'agents' | 'operator'

export type NeedId
  = | 'isolation'
    | 'docker'
    | 'gpu'
    | 'dataPlane'
    | 'archive'
    | 'platforms'
    | 'warmPool'
    | 'devices'

/** Pages the reading list can name, in the order the list shows them. */
export const readingOrder = [
  'installation',
  'supportMatrix',
  'runtimes',
  'isolation',
  'storageVolumes',
  'docker',
  'gpu',
  'lxcfs',
  'storageArchive',
  'dataPlane',
  'sandboxGateway',
  'warmPools',
  'devices',
  'macos',
  'windows',
  'hyperv',
  'registries',
] as const

export type ReadingId = typeof readingOrder[number]

export interface DeploymentPlan {
  combination: CombinationId
  preset: string
  /** Extra notes the page explains, such as the unsafe Docker gate on `runc`. */
  notes: Array<'unsafeDocker' | 'kataPodCertificate'>
  reading: ReadingId[]
  /** Helm values from the chart and the runtime guide. Empty when no snippet applies. */
  values: string
}

/** Chooses a combination, preset, values snippet, and reading list for a role and its needs. */
export function planDeployment(role: RoleId | undefined, needs: NeedId[]): DeploymentPlan {
  const wants = new Set(needs)
  // An agent platform runs code it does not trust, so it always needs isolation.
  const isolation = wants.has('isolation') || role === 'agents'
  const docker = wants.has('docker')

  let combination: CombinationId = 'trusted'
  if (isolation && docker)
    // A production operator usually serves both light and Docker sandboxes; the EKS preset routes both.
    combination = role === 'operator' ? 'mixed' : 'untrustedDocker'
  else if (isolation)
    combination = 'untrusted'

  const runtimes = combinationSpecs[combination].runtimes
  const usesKata = runtimes.includes('kata')

  const notes: DeploymentPlan['notes'] = []
  if (docker && !isolation)
    notes.push('unsafeDocker')
  if (usesKata && wants.has('dataPlane'))
    notes.push('kataPodCertificate')

  const reading = new Set<ReadingId>(['installation', 'supportMatrix', 'runtimes', 'storageVolumes'])
  if (isolation || docker)
    reading.add('isolation')
  if (docker)
    reading.add('docker')
  if (wants.has('gpu'))
    reading.add('gpu')
  // LXCFS is for `runc` nodes only, and pays off on shared clusters.
  if (combination === 'trusted' && role !== 'local')
    reading.add('lxcfs')
  if (wants.has('archive'))
    reading.add('storageArchive')
  if (wants.has('dataPlane')) {
    reading.add('dataPlane')
    reading.add('sandboxGateway')
  }
  if (wants.has('warmPool'))
    reading.add('warmPools')
  if (wants.has('devices'))
    reading.add('devices')
  if (wants.has('platforms')) {
    reading.add('devices')
    reading.add('macos')
    reading.add('windows')
    reading.add('hyperv')
  }
  if (role === 'operator')
    reading.add('registries')

  // Lines under `managerConfig.config`, indented by four spaces, and top-level chart values.
  const managerConfig: string[] = []
  const chart: string[] = []
  if (docker && usesKata) {
    managerConfig.push(
      '    runtime:',
      '      podLevelResources: true',
      '    docker:',
      '      runtimeClass: kata-clh-runtime-rs',
      '      storageClass: <block-storage-class>',
      '      storageVolumeMode: block',
      '      lazy: true',
    )
    // Only a Docker-only cluster turns Docker on by default; a mixed cluster keeps light sandboxes on gVisor.
    if (combination === 'untrustedDocker') {
      managerConfig.push(
        '    defaults:',
        '      workspace:',
        '        docker:',
        '          enabled: true',
      )
    }
  }
  else if (docker) {
    managerConfig.push(
      '    docker:',
      '      allowUnsafeDefaultRuntime: true',
    )
  }
  if (wants.has('dataPlane')) {
    managerConfig.push(
      '    dataPlane:',
      '      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway',
      ...(usesKata ? ['      podCertificateSigner: spiffe.io/spire'] : []),
    )
    chart.push(
      'dataPlaneGateway:',
      '  enabled: true',
      '  sshListen: ":2222"',
      '  spiffe:',
      `    mode: ${usesKata ? 'podCertificate' : 'csi'}`,
      '    trustDomain: cluster.example.com',
      ...(usesKata ? ['    podCertificateSigner: spiffe.io/spire'] : []),
    )
  }

  const values = [
    ...(managerConfig.length ? ['managerConfig:', '  config:', ...managerConfig] : []),
    ...chart,
  ].join('\n')

  return {
    combination,
    preset: combinationSpecs[combination].preset,
    notes,
    reading: readingOrder.filter(id => reading.has(id)),
    values,
  }
}

/** Runtimes with a page under Deploy, Runtimes. Sysbox has no Helm combination of its own. */
export type RuntimePage = Runtime | 'sysbox'

/** The logo of each runtime page (see `logos/RuntimeLogo.vue`). */
export const runtimeLogos: Record<RuntimePage, RuntimeLogoName> = {
  runc: 'runc',
  gvisor: 'gvisor',
  kata: 'kata-containers',
  sysbox: 'sysbox',
}

/**
 * The runtime chip of a combination: its logo and product name. The names are the same in
 * every language; Kata is named after the Cloud Hypervisor preset the chart installs.
 */
export const runtimeChips: Record<Runtime, { logo: RuntimeLogoName, label: string }> = {
  runc: { logo: runtimeLogos.runc, label: 'runc' },
  gvisor: { logo: runtimeLogos.gvisor, label: 'gVisor' },
  kata: { logo: runtimeLogos.kata, label: 'Kata CLH' },
}

/** Questions of the runtime chooser on "Choose a Runtime". */
export type RuntimeQuestionId = 'untrusted' | 'docker' | 'gpu' | 'noKvm' | 'dataPlane' | 'platforms'

/** Notes the runtime chooser can show. The page supplies the words. */
export type RuntimeNoteId
  = | 'unsafeDocker'
    | 'kataPodCertificate'
    | 'noKvmDocker'
    | 'sysboxDocker'
    | 'kataKernel'
    | 'gpuMode'
    | 'platforms'

export interface RuntimeRecommendation {
  /** The "Common combinations" goal the answers map to. */
  combination: CombinationId
  recommended: RuntimePage[]
  alternatives: RuntimePage[]
  notes: RuntimeNoteId[]
}

/**
 * Recommends a runtime for the answers of the runtime chooser. It asks `planDeployment` first,
 * so the chooser and the Deployment Guide wizard pick the same runtime for the same needs, and
 * then applies what only the runtime pages know: Kata needs `/dev/kvm`, and the Sysbox preset
 * runs Docker without `privileged: true` (`pkg/k8s/runtimedef/defaults.go`).
 */
export function chooseRuntime(answers: RuntimeQuestionId[]): RuntimeRecommendation {
  const asked = new Set(answers)
  const untrusted = asked.has('untrusted')
  const docker = asked.has('docker')

  const needs: NeedId[] = []
  if (untrusted)
    needs.push('isolation')
  if (docker)
    needs.push('docker')
  if (asked.has('gpu'))
    needs.push('gpu')
  if (asked.has('dataPlane'))
    needs.push('dataPlane')
  if (asked.has('platforms'))
    needs.push('platforms')

  const plan = planDeployment(untrusted ? 'agents' : 'team', needs)
  let recommended: RuntimePage[] = [...combinationSpecs[plan.combination].runtimes]
  let notes: RuntimeNoteId[] = [...plan.notes]
  const alternatives: RuntimePage[] = []

  // Kata starts a KVM microVM per Pod. Without `/dev/kvm`, gVisor is the isolating runtime
  // left, and its preset disables Docker.
  if (asked.has('noKvm') && recommended.includes('kata')) {
    recommended = ['gvisor']
    notes = notes.filter(note => note !== 'kataPodCertificate')
    notes.push('noKvmDocker')
  }

  if (docker) {
    alternatives.push('sysbox')
    notes.push('sysboxDocker')
  }
  else if (untrusted && !asked.has('noKvm')) {
    alternatives.push('kata')
    notes.push('kataKernel')
  }

  if (asked.has('gpu'))
    notes.push('gpuMode')
  if (asked.has('platforms'))
    notes.push('platforms')

  return {
    combination: plan.combination,
    recommended,
    alternatives: alternatives.filter(runtime => !recommended.includes(runtime)),
    notes,
  }
}
