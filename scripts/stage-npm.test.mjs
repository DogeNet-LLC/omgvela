import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import test from 'node:test'

function stage(t, mismatch) {
  const cwd = mkdtempSync(join(tmpdir(), 'vela-stage-'))
  t.after(() => rmSync(cwd, { recursive: true, force: true }))
  const root = JSON.parse(readFileSync('package.json'))
  mkdirSync(join(cwd, 'bin'))
  for (const file of ['bin/omgvela.mjs', 'LICENSE', 'README.md'])
    copyFileSync(file, join(cwd, file))
  const native = process.platform + '-' + process.arch
  for (const name of Object.keys(root.optionalDependencies)) {
    const platform = name.split('/')[1].replace(/^omgvela-/, '')
    const dir = join(cwd, 'dist', platform)
    mkdirSync(dir, { recursive: true })
    const windows = platform.startsWith('win32-')
    const exe = join(dir, windows ? 'omgvela.exe' : 'omgvela')
    if (platform === native && !mismatch) {
      // The smoke test invokes the native package with "version --json".
      copyFileSync(process.execPath, exe)
      writeFileSync(join(cwd, 'version'), 'console.log(JSON.stringify(' + JSON.stringify({ version: root.version }) + '))')
    } else {
      writeFileSync(exe, platform)
    }
    if (windows) writeFileSync(join(dir, 'omgvelad.exe'), platform)
  }
  if (mismatch) root.optionalDependencies['@dogenetllc/omgvela-' + native] = '9.9.9'
  writeFileSync(join(cwd, 'package.json'), JSON.stringify(root))
  const result = spawnSync(process.execPath, [resolve('scripts/stage-npm.mjs')], { cwd, encoding: 'utf8' })
  return { result, root, dest: join(cwd, 'dist/npm') }
}

test('staged platform packages and Windows supervisors match the launcher', t => {
  const { result, root, dest } = stage(t, false)
  assert.equal(result.status, 0, result.stderr)
  for (const name of Object.keys(root.optionalDependencies)) {
    const platform = name.split('/')[1].replace(/^omgvela-/, '')
    const [os, cpu] = platform.split('-')
    for (const dir of [join(dest, platform), join(dest, 'launcher/node_modules', name)]) {
      const pkg = JSON.parse(readFileSync(join(dir, 'package.json')))
      assert.equal(pkg.name, name)
      assert.equal(pkg.version, root.version)
      assert.deepEqual(pkg.os, [os])
      assert.deepEqual(pkg.cpu, [cpu])
      if (os === 'win32') assert.equal(readFileSync(join(dir, 'bin/omgvelad.exe'), 'utf8'), platform)
    }
  }
})

test('staging rejects mismatched platform versions', t => {
  const { result } = stage(t, true)
  assert.notEqual(result.status, 0)
  assert.match(result.stderr, /Platform version mismatch/)
})
