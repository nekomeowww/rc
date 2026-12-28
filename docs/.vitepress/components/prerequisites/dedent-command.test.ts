import { describe, expect, it } from 'vitest'

import { dedentCommand } from './dedent-command'

describe('dedentCommand', () => {
  it('keeps a one-line command as written', () => {
    expect(dedentCommand('rcctl doctor')).toBe('rcctl doctor')
  })

  it('drops leading blank lines and trailing whitespace', () => {
    expect(dedentCommand('\n\nrcctl doctor  \n')).toBe('rcctl doctor')
  })

  it('removes the indentation the continuation lines share', () => {
    expect(dedentCommand('kubectl get pods \\\n    --namespace rc-system \\\n      -o wide'))
      .toBe('kubectl get pods \\\n--namespace rc-system \\\n  -o wide')
  })

  it('ignores blank lines when it measures the shared indentation', () => {
    expect(dedentCommand('a\n    b\n\n    c')).toBe('a\nb\n\nc')
  })
})
