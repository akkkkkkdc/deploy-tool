// check-log-filter.mjs - verify the log filter rules without a test framework.
//
// The frontend has no unit-test runner, but the filter logic is the kind of
// thing that breaks silently (case sensitivity, empty query, level + keyword
// combined). This script transpiles the TS module with esbuild (already a
// vite dependency) and runs the assertions in node.
//
//   node scripts/check-log-filter.mjs
//
// Exits non-zero on failure, so it can gate a build.
import { build } from 'esbuild'
import { fileURLToPath, pathToFileURL } from 'node:url'
import path from 'node:path'

const here = path.dirname(fileURLToPath(import.meta.url))
const entry = path.join(here, '..', 'src', 'lib', 'logFilter.ts')

const result = await build({
  entryPoints: [entry],
  bundle: true,
  format: 'esm',
  write: false,
  logLevel: 'silent',
})
const code = result.outputFiles[0].text
const mod = await import(
  'data:text/javascript;charset=utf-8,' + encodeURIComponent(code)
)
const { filterLogs } = mod

let failed = 0
function check(name, cond, extra = '') {
  if (cond) {
    console.log(`  ok   ${name}`)
  } else {
    failed++
    console.log(`  FAIL ${name}${extra ? ' -> ' + extra : ''}`)
  }
}

const L = (id, level, text) => ({ id, level, text, ts: '10:00:00' })
const logs = [
  L(1, 'info', 'Maven 打包中'),
  L(2, 'cmd', '  上传进度 50% (5 MB / 10 MB)'),
  L(3, 'ok', 'Jar 上传完成'),
  L(4, 'warn', '远程文件校验未通过：连接超时'),
  L(5, 'err', '部署失败：SSH 连接被拒绝'),
]

console.log('log filter checks')

check(
  'no query + all levels keeps everything',
  filterLogs(logs, '', 'all').length === 5,
  String(filterLogs(logs, '', 'all').length),
)
check(
  'blank query (spaces) keeps everything',
  filterLogs(logs, '   ', 'all').length === 5,
)
check(
  'keyword match is case-insensitive',
  filterLogs(logs, 'maven', 'all').length === 1 &&
    filterLogs(logs, 'MAVEN', 'all').length === 1,
)
check(
  'keyword matches text only',
  filterLogs(logs, 'err', 'all').length === 0,
  String(filterLogs(logs, 'err', 'all').length),
)
check(
  'level filter alone',
  filterLogs(logs, '', 'err').length === 1 &&
    filterLogs(logs, '', 'warn').length === 1 &&
    filterLogs(logs, '', 'cmd').length === 1,
)
check(
  'level + keyword combined (and)',
  filterLogs(logs, '远程', 'warn').length === 1,
  String(filterLogs(logs, '远程', 'warn').length),
)
check(
  'level + keyword that disagree -> empty',
  filterLogs(logs, '远程', 'err').length === 0,
  String(filterLogs(logs, '远程', 'err').length),
)
check(
  'empty input -> empty output',
  filterLogs([], 'x', 'all').length === 0,
)
check(
  'original array is not mutated',
  logs.length === 5,
)

if (failed > 0) {
  console.log(`RESULT logFilter=FAIL (${failed} failed)`)
  process.exit(1)
}
console.log('RESULT logFilter=PASS')
