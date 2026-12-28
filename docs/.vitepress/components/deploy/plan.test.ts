import { describe, expect, it } from 'vitest'

import { chooseRuntime, combinationSpecs, planDeployment, readingOrder, runtimeChips, runtimeLogos } from './plan'

describe('planDeployment', () => {
  it('plans a trusted runc cluster without needs', () => {
    const plan = planDeployment('team', [])

    expect(plan.combination).toBe('trusted')
    expect(plan.preset).toBe('values-kind.yaml')
    expect(plan.notes).toEqual([])
    expect(plan.values).toBe('')
    expect(plan.reading).toEqual(['installation', 'supportMatrix', 'runtimes', 'storageVolumes', 'lxcfs'])
  })

  it('skips LXCFS for a local cluster', () => {
    expect(planDeployment('local', []).reading).not.toContain('lxcfs')
  })

  it('isolates an agent platform even without the isolation need', () => {
    const plan = planDeployment('agents', [])

    expect(plan.combination).toBe('untrusted')
    expect(plan.preset).toBe('values-eks-production.yaml')
    expect(plan.reading).toContain('isolation')
  })

  it('gates Docker on runc behind the unsafe default runtime', () => {
    const plan = planDeployment('team', ['docker'])

    expect(plan.combination).toBe('trusted')
    expect(plan.notes).toEqual(['unsafeDocker'])
    expect(plan.values).toBe([
      'managerConfig:',
      '  config:',
      '    docker:',
      '      allowUnsafeDefaultRuntime: true',
    ].join('\n'))
  })

  it('runs isolated Docker on Kata and turns Docker on by default', () => {
    const plan = planDeployment('team', ['isolation', 'docker'])

    expect(plan.combination).toBe('untrustedDocker')
    expect(plan.preset).toBe('values-baremetal-kata.yaml')
    expect(plan.values).toContain('      runtimeClass: kata-clh-runtime-rs')
    expect(plan.values).toContain('          enabled: true')
  })

  it('mixes gVisor and Kata for an operator and keeps Docker off by default', () => {
    const plan = planDeployment('operator', ['isolation', 'docker'])

    expect(plan.combination).toBe('mixed')
    expect(combinationSpecs[plan.combination].runtimes).toEqual(['gvisor', 'kata'])
    expect(plan.values).not.toContain('defaults:')
    expect(plan.reading).toContain('registries')
  })

  it('uses PodCertificate for the data plane on Kata', () => {
    const plan = planDeployment('agents', ['docker', 'dataPlane'])

    expect(plan.notes).toEqual(['kataPodCertificate'])
    expect(plan.values).toContain('    mode: podCertificate')
    expect(plan.values).toContain('    podCertificateSigner: spiffe.io/spire')
  })

  it('uses the SPIFFE CSI driver for the data plane without Kata', () => {
    const plan = planDeployment('agents', ['dataPlane'])

    expect(plan.notes).toEqual([])
    expect(plan.values.startsWith('managerConfig:\n  config:\n    dataPlane:')).toBe(true)
    expect(plan.values).toContain('    mode: csi')
    expect(plan.values).not.toContain('podCertificateSigner')
  })

  it('lists the reading in page order', () => {
    const plan = planDeployment('operator', ['platforms', 'gpu', 'archive', 'warmPool', 'dataPlane'])
    const positions = plan.reading.map(id => readingOrder.indexOf(id))

    expect(positions).toEqual([...positions].sort((a, b) => a - b))
    expect(plan.reading).toEqual(expect.arrayContaining(['devices', 'macos', 'windows', 'hyperv', 'gpu', 'storageArchive', 'warmPools', 'sandboxGateway']))
  })
})

describe('chooseRuntime', () => {
  it('recommends runc without answers', () => {
    expect(chooseRuntime([])).toEqual({
      combination: 'trusted',
      recommended: ['runc'],
      alternatives: [],
      notes: [],
    })
  })

  it('recommends gVisor with Kata as the alternative for untrusted code', () => {
    expect(chooseRuntime(['untrusted'])).toEqual({
      combination: 'untrusted',
      recommended: ['gvisor'],
      alternatives: ['kata'],
      notes: ['kataKernel'],
    })
  })

  it('falls back to gVisor without /dev/kvm', () => {
    const choice = chooseRuntime(['untrusted', 'docker', 'dataPlane', 'noKvm'])

    expect(choice.recommended).toEqual(['gvisor'])
    expect(choice.notes).not.toContain('kataPodCertificate')
    expect(choice.notes).toEqual(['noKvmDocker', 'sysboxDocker'])
    expect(choice.alternatives).toEqual(['sysbox'])
  })

  it('agrees with the wizard on the combination', () => {
    expect(chooseRuntime(['untrusted', 'docker']).combination).toBe(planDeployment('agents', ['isolation', 'docker']).combination)
  })

  it('adds the GPU and platform notes last', () => {
    expect(chooseRuntime(['gpu', 'platforms']).notes).toEqual(['gpuMode', 'platforms'])
  })
})

describe('runtimeChips', () => {
  it('uses the logo of the runtime page', () => {
    for (const [runtime, chip] of Object.entries(runtimeChips))
      expect(chip.logo).toBe(runtimeLogos[runtime as keyof typeof runtimeChips])
  })
})
