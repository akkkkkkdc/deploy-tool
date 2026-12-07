// 构建后处理：把 dist 里的 .js / .css 换成 .gz，这样打进 exe 的就是压缩过的字节。
//
// main.go 的 gzipAssetsMiddleware 会在运行时解压完再交给 WebView2，
// 所以响应和压缩前完全一样 —— 省的是 exe 体积，不是运行时流量。
//
// index.html 必须留明文：Wails 要往它的 <head> 里插 /wails/runtime.js 和
// /wails/ipc.js（见 assetserver.processIndexHTML），压缩了就插不进去，IPC 直接断。
//
// 不要单独手跑：package.json 的 build 已经接在 vite build 后面了。
import { readdirSync, readFileSync, writeFileSync, unlinkSync } from 'node:fs'
import { gzipSync } from 'node:zlib'
import { join, extname } from 'node:path'
import { fileURLToPath } from 'node:url'

const dist = fileURLToPath(new URL('../dist', import.meta.url))

function walk(dir, out = []) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name)
    if (e.isDirectory()) walk(p, out)
    else out.push(p)
  }
  return out
}

const files = walk(dist)
const targets = files.filter((f) => ['.js', '.css'].includes(extname(f)))

if (!files.some((f) => f.endsWith('index.html'))) {
  console.error('[gzip-assets] dist 里没有 index.html —— 产物不对，中止')
  process.exit(1)
}
if (targets.length === 0) {
  // 已经是压缩过的了（重跑）—— 不算错，但要说一声，免得以为没生效
  console.log('[gzip-assets] dist 里没有明文 .js/.css（可能已经压过），跳过')
  process.exit(0)
}

let before = 0
let after = 0
for (const f of targets) {
  const raw = readFileSync(f)
  const gz = gzipSync(raw, { level: 9 })
  const rel = f.slice(dist.length + 1).replace(/\\/g, '/')

  if (gz.length >= raw.length) {
    // 极小的文件压了反而更大 —— 留着明文，中间件找不到 .gz 会回落到默认处理
    console.log(`[gzip-assets] ${rel}  ${raw.length} 字节，压不动，留明文`)
    before += raw.length
    after += raw.length
    continue
  }

  writeFileSync(f + '.gz', gz)
  try {
    unlinkSync(f)
  } catch (err) {
    // 删不掉就意味着 exe 里会同时存两份 —— 宁可构建失败
    console.error(`[gzip-assets] ${rel} 压好了但删不掉明文：${err.message}`)
    process.exit(1)
  }
  before += raw.length
  after += gz.length
  console.log(`[gzip-assets] ${rel}  ${raw.length} -> ${gz.length}`)
}

console.log(
  `[gzip-assets] 共 ${targets.length} 个文件，${before} -> ${after} 字节，` +
    `省 ${before - after}（${((1 - after / before) * 100).toFixed(1)}%）`,
)
