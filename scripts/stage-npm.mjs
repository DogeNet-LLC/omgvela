import { readFileSync, readdirSync, writeFileSync, mkdirSync, copyFileSync, chmodSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { execFileSync } from 'node:child_process'

const root = JSON.parse(readFileSync('package.json'))
const base = resolve(process.argv[2] || 'dist')
const target = join(base, 'npm')
const launcher = join(target, 'launcher')
mkdirSync(join(launcher, 'bin'), { recursive: true })
for (const file of ['bin/omgvela.mjs', 'package.json', 'LICENSE', 'README.md'])
  copyFileSync(file, join(launcher, file))
for (const [name, version] of Object.entries(root.optionalDependencies)) {
  if (version !== root.version) throw Error('Platform version mismatch')
  const platform = name.split('/')[1].replace(/^omgvela-/, '')
  const [os, cpu] = platform.split('-')
  const path = join(launcher, 'node_modules', name)
  const pkg = { name, version, os: [os], cpu: [cpu], files: ['bin'], license: root.license,
    repository: root.repository, publishConfig: { access: 'public' } }
  for (const dir of [join(target, platform), path]) {
    mkdirSync(join(dir, 'bin'), { recursive: true })
    writeFileSync(join(dir, 'package.json'), JSON.stringify(pkg, null, 2) + '\n')
    copyFileSync('LICENSE', join(dir, 'LICENSE'))
    for (const file of readdirSync(join(base, platform))) {
      const dest = join(dir, 'bin', file)
      copyFileSync(join(base, platform, file), dest)
      chmodSync(dest, 0o755)
    }
  }
}
const info = JSON.parse(execFileSync(process.execPath, [join(launcher, 'bin/omgvela.mjs'), 'version', '--json']))
if (info.version !== root.version) throw Error('Native launcher smoke test failed')
console.log('Staged and verified', root.version)
