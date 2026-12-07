import type { LogLevel, LogLine } from '../types'

/**
 * 按关键词 + 日志级别过滤。
 *
 * 抽成纯函数是为了能单独验证 —— 前端没有测试框架，
 * 但这段逻辑很容易写错（大小写、空关键词、级别组合）。
 * `frontend/scripts/check-log-filter.mjs` 会把它转成 JS 在 node 里跑断言。
 *
 * - 关键词对**正文**做大小写无关的包含匹配。
 * - 级别是精确匹配（'all' 表示不过滤）。
 * - 两个条件是「与」的关系。
 */
export function filterLogs(
  logs: LogLine[],
  query: string,
  level: LogLevel | 'all',
): LogLine[] {
  const q = query.trim().toLowerCase()
  return logs.filter((l) => {
    if (level !== 'all' && l.level !== level) return false
    if (q && !l.text.toLowerCase().includes(q)) return false
    return true
  })
}
