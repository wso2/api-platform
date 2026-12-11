#!/usr/bin/env node
// Rewrites a V8-derived LCOV report (node --test, c8) to count only the first line of each
// statement, as Istanbul reports do, and makes its source paths repository-relative.

const fs = require('node:fs')
const path = require('node:path')
const { createInstrumenter } = require('istanbul-lib-instrument')

function usage() {
  console.error('usage: lcov-statement-lines.js <input> <output> <repo-root> [--base <dir>]')
  process.exit(2)
}

function statementLines(file) {
  const code = fs.readFileSync(file, 'utf8')
  let lastError
  for (const esModules of [false, true]) {
    try {
      const instrumenter = createInstrumenter({ esModules, compact: false, produceSourceMap: false })
      instrumenter.instrumentSync(code, file)
      const fileCoverage = instrumenter.lastFileCoverage()
      return new Set(Object.values(fileCoverage.statementMap).map((s) => s.start.line))
    } catch (error) {
      lastError = error
    }
  }
  throw lastError
}

function rewriteRecord(lines, repoRoot, base, warnings) {
  const sfIndex = lines.findIndex((line) => line.startsWith('SF:'))
  if (sfIndex < 0) return lines
  const source = lines[sfIndex].slice(3)
  const absolute = path.isAbsolute(source) ? source : path.resolve(base, source)
  const relative = path.relative(repoRoot, absolute).split(path.sep).join('/')
  if (relative.startsWith('..') || !fs.existsSync(absolute)) {
    warnings.push(`${source}: not a file under the repository, left as it is`)
    return lines
  }

  let keep
  try {
    keep = statementLines(absolute)
  } catch (error) {
    warnings.push(`${relative}: cannot be parsed (${error.message}), left as it is`)
    return [`SF:${relative}`, ...lines.filter((line) => !line.startsWith('SF:'))]
  }

  const hits = new Map()
  for (const line of lines) {
    if (!line.startsWith('DA:')) continue
    const [number, count] = line.slice(3).split(',')
    hits.set(Number(number), Number(count))
  }
  const da = [...keep].sort((a, b) => a - b).map((n) => [n, hits.get(n) ?? 0])

  const out = []
  for (const line of lines) {
    if (line.startsWith('SF:')) out.push(`SF:${relative}`)
    else if (line.startsWith('DA:') || line.startsWith('LF:') || line.startsWith('LH:')) continue
    else if (line === 'end_of_record') {
      for (const [n, count] of da) out.push(`DA:${n},${count}`)
      out.push(`LF:${da.length}`)
      out.push(`LH:${da.filter(([, count]) => count > 0).length}`)
      out.push(line)
    } else out.push(line)
  }
  return out
}

function main(argv) {
  const args = argv.slice(2)
  const baseAt = args.indexOf('--base')
  let base
  if (baseAt >= 0) {
    base = args[baseAt + 1]
    if (!base) usage()
    args.splice(baseAt, 2)
  }
  const [input, output, repoRootArg] = args
  if (!input || !output || !repoRootArg) usage()
  const repoRoot = path.resolve(repoRootArg)
  base = path.resolve(base || path.dirname(input))

  const records = []
  let current = []
  for (const line of fs.readFileSync(input, 'utf8').split(/\r?\n/)) {
    if (line === '') continue
    current.push(line)
    if (line === 'end_of_record') {
      records.push(current)
      current = []
    }
  }
  if (current.length) records.push(current)

  const warnings = []
  const rewritten = records.map((record) => rewriteRecord(record, repoRoot, base, warnings))
  fs.writeFileSync(output, rewritten.map((record) => record.join('\n')).join('\n') + '\n')
  for (const warning of warnings) console.warn(`lcov-statement-lines: ${warning}`)
}

main(process.argv)
