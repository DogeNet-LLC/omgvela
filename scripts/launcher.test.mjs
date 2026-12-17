import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'

function fixture(t, version) {
  const dir = mkdtempSync(join(tmpdir(), 'vela-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const main = join(dir, 'bin/omgvela.mjs')
  mkdirSync(join(dir, 'bin'))
  copyFileSync('bin/omgvela.mjs', main)
  copyFileSync('package.json', join(dir, 'package.json'))
  const root = JSON.parse(readFileSync('package.json'))
  const name = '@dogenetllc/omgvela-' + process.platform + '-' + process.arch
  const platform = join(dir, 'node_modules', name)
  if (version) {
    mkdirSync(join(platform, 'bin'), { recursive: true })
    writeFileSync(join(platform, 'package.json'), JSON.stringify({ name, version: version === true ? root.version : version }))
    copyFileSync(process.execPath, join(platform, 'bin', process.platform === 'win32' ? 'omgvela.exe' : 'omgvela'))
  }
  return main
}
test('six optional packages with matching versions and no install script', () => {
  const p = JSON.parse(readFileSync('package.json'))
  assert.deepEqual(Object.values(p.optionalDependencies), Array(6).fill(p.version))
  assert.equal(p.scripts, undefined)
})
for (const version of [false, '9.9.9']) {
  test(version ? 'version mismatch' : 'optional package missing', t => {
    const r = spawnSync(process.execPath, [fixture(t, version)], { encoding: 'utf8' })
    assert.equal(r.status, 1)
    assert.match(r.stderr, /npx omgvela@latest/)
    assert.match(r.stderr, /releases/)
  })
}
test('inherits arguments and reports the exact exit status', t => {
  const r = spawnSync(process.execPath, [fixture(t, true), '-e', 'console.log(process.env.OMGVELA_LAUNCHER,process.argv[1]);process.exitCode=75', 'two words'], {encoding:'utf8'})
  assert.equal(r.stdout.trim(), 'npx two words')
  assert.equal(r.status, 75)
})
for (const sig of ['SIGTERM','SIGHUP']) {
  test('forwards ' + sig, {skip:process.platform === 'win32', timeout:5000}, async t => {
    const p = spawn(process.execPath, [fixture(t,true), '-e', 'process.on("' + sig + '",()=>process.exit(23));console.log("ready");setTimeout(()=>{},3000)'])
    await once(p.stdout,'data')
    const exit = once(p,'exit')
    p.kill('SIGINT')
    p.kill(sig)
    assert.equal((await exit)[0],23)
  })
}
