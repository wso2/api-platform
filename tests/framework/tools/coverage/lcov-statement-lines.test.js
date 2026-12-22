const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { execFileSync, spawnSync } = require('node:child_process')
const test = require('node:test')
const assert = require('node:assert/strict')

const tool = path.join(__dirname, 'lcov-statement-lines.js')

const source = [
  '/*',
  ' * Licence header.',
  ' */',
  '',
  '// A comment.',
  'function add(a, b) {',
  '  return a + b',
  '}',
  '',
  'const total = add(',
  '  1,',
  '  2,',
  ')',
  'module.exports = { total }',
  '',
].join('\n')

function fixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'lcov-statement-lines-'))
  fs.mkdirSync(path.join(root, 'pkg', 'src'), { recursive: true })
  fs.writeFileSync(path.join(root, 'pkg', 'src', 'add.js'), source)
  const lines = source.split('\n').length - 1
  const da = Array.from({ length: lines }, (_, i) => `DA:${i + 1},${i + 1 === 7 ? 0 : 1}`)
  return { root, da }
}

function records(file) {
  return fs.readFileSync(file, 'utf8').trim().split('\n')
}

test('requires input, output and repository root', () => {
  assert.throws(
    () => execFileSync(process.execPath, [tool], { encoding: 'utf8', stdio: 'pipe' }),
    (error) => error.status === 2 && error.stderr.includes('usage: lcov-statement-lines.js'),
  )
})

test('keeps only the first line of each statement and recounts the totals', () => {
  const { root, da } = fixture()
  const input = path.join(root, 'in.info')
  fs.writeFileSync(input, ['TN:', 'SF:src/add.js', 'FN:6,add', 'FNDA:1,add', ...da, `LF:${da.length}`, 'LH:13', 'end_of_record', ''].join('\n'))
  const output = path.join(root, 'out.info')

  execFileSync(process.execPath, [tool, input, output, root, '--base', path.join(root, 'pkg')])

  assert.deepEqual(records(output), [
    'TN:',
    'SF:pkg/src/add.js',
    'FN:6,add',
    'FNDA:1,add',
    'DA:7,0',
    'DA:10,1',
    'DA:14,1',
    'LF:3',
    'LH:2',
    'end_of_record',
  ])
})

test('resolves relative source paths against the report directory by default', () => {
  const { root, da } = fixture()
  fs.mkdirSync(path.join(root, 'out', 'report'), { recursive: true })
  const input = path.join(root, 'out', 'report', 'lcov.info')
  fs.writeFileSync(input, ['SF:../../pkg/src/add.js', ...da, 'end_of_record', ''].join('\n'))

  execFileSync(process.execPath, [tool, input, input, root])

  const out = records(input)
  assert.equal(out[0], 'SF:pkg/src/add.js')
  assert.ok(out.includes('LF:3'))
})

test('leaves a record it cannot place in the repository unchanged and says so', () => {
  const { root } = fixture()
  const input = path.join(root, 'in.info')
  const record = ['SF:/elsewhere/missing.js', 'DA:1,1', 'LF:1', 'LH:1', 'end_of_record']
  fs.writeFileSync(input, record.join('\n') + '\n')
  const output = path.join(root, 'out.info')

  const run = spawnSync(process.execPath, [tool, input, output, root], { encoding: 'utf8' })
  assert.equal(run.status, 0)
  assert.match(run.stderr, /\/elsewhere\/missing\.js: not a file under the repository/)
  assert.deepEqual(records(output), record)
})
