#!/usr/bin/env node
import { spawn } from 'node:child_process'
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'

const require = createRequire(import.meta.url)
const root = require('../package.json')
const name = '@dogenetllc/omgvela-' + process.platform + '-' + process.arch

function fail(reason) {
  console.error('OhMyGPT Vela — ' + reason +
    '\nRun npx omgvela@latest or download https://github.com/DogeNet-LLC/omgvela/releases/latest')
  process.exitCode = 1
}

function main() {
  if (!root.optionalDependencies[name]) return fail('Unsupported platform ' + name)
  let file
  try {
    file = require.resolve(name + '/package.json')
    const pkg = require(file)
    if (pkg.name !== name || pkg.version !== root.version)
      return fail('Expected ' + name + '@' + root.version + '. Reinstall matching packages.')
  } catch {
    return fail('Missing ' + name + '. Enable npm optional dependencies.')
  }
  const binary = join(dirname(file), 'bin', process.platform === 'win32' ? 'omgvela.exe' : 'omgvela')
  const child = spawn(binary, process.argv.slice(2), {
    stdio: 'inherit', env: { ...process.env, OMGVELA_LAUNCHER: 'npx' }
  })
  const handlers = new Map()
  for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
    const handler = () => { if (sig !== 'SIGINT') child.kill(sig) }
    handlers.set(sig, handler)
    process.on(sig, handler)
  }
  child.once('error', () => fail('Cannot run the binary from ' + name))
  child.once('close', (code, signal) => {
    for (const [sig, handler] of handlers) process.off(sig, handler)
    if (signal) process.kill(process.pid, signal)
    else process.exitCode = code < 0 ? 1 : code
  })
}
main()
