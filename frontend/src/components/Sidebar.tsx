import { useMemo, useState } from 'react'
import type { AppItem, Group, Selection, Server } from '../types'
import {
  IconChevron,
  IconCopy,
  IconEdit,
  IconFolder,
  IconPackage,
  IconPlus,
  IconSearch,
  IconServer,
  IconTrash,
  IconX,
} from './Icon'

/** 树里的一行：一台服务器 + 它下面的应用。 */
interface Row {
  server: Server
  apps: AppItem[]
}

/** 一个分组（文件夹）及其下的服务器。 */
interface GroupBlock {
  group: Group
  rows: Row[]
}

interface Props {
  servers: Server[]
  apps: AppItem[]
  groups: Group[]
  selection: Selection
  query: string
  onQuery: (q: string) => void
  onSelect: (s: Selection) => void
  onAddServer: () => void
  onAddApp: () => void
  onNewGroup: () => void
  onEdit: () => void
  onDelete: () => void
  onCopy: () => void
  onContextMenu?: (sel: NonNullable<Selection>, x: number, y: number) => void
  onGroupMenu?: (group: Group, x: number, y: number) => void
}

/** 把命中的关键词包一层高亮标记。 */
function Highlight({ text, query }: { text: string; query: string }) {
  const q = query.trim().toLowerCase()
  if (!q) return <>{text}</>
  const idx = text.toLowerCase().indexOf(q)
  if (idx < 0) return <>{text}</>
  return (
    <>
      {text.slice(0, idx)}
      <mark className="hit">{text.slice(idx, idx + q.length)}</mark>
      {text.slice(idx + q.length)}
    </>
  )
}

export default function Sidebar(p: Props) {
  const { servers, apps, groups, selection, query } = p
  const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(new Set())
  const [collapsedServers, setCollapsedServers] = useState<Set<number>>(new Set())

  const appsByServer = useMemo(() => {
    const m = new Map<number, AppItem[]>()
    for (const a of apps) {
      const list = m.get(a.serverId)
      if (list) list.push(a)
      else m.set(a.serverId, [a])
    }
    return m
  }, [apps])

  const q = query.trim().toLowerCase()

  /**
   * 搜索过滤：服务器自身命中（名称/IP/账号/备注）→ 保留它和它全部应用；
   * 否则只保留名字或 Jar 名命中的应用；都没有命中 → 整台服务器不显示。
   */
  const matchRow = (row: Row): Row | null => {
    if (!q) return row
    const s = row.server
    const serverHit =
      s.name.toLowerCase().includes(q) ||
      s.ip.toLowerCase().includes(q) ||
      (s.remark ?? '').toLowerCase().includes(q) ||
      (s.username ?? '').toLowerCase().includes(q)
    if (serverHit) return row
    const hitApps = row.apps.filter(
      (a) => a.name.toLowerCase().includes(q) || a.jarName.toLowerCase().includes(q),
    )
    return hitApps.length > 0 ? { server: s, apps: hitApps } : null
  }

  /** 分组 → 服务器。未归类的服务器单独拿出来放在根层。 */
  const { blocks, loose } = useMemo(() => {
    const rowsByGroup = new Map<string, Row[]>()
    for (const g of groups) rowsByGroup.set(g.name, [])
    const looseRows: Row[] = []

    for (const s of servers) {
      const row: Row = { server: s, apps: appsByServer.get(s.id) ?? [] }
      const g = (s.group ?? '').trim()
      if (!g) {
        looseRows.push(row)
        continue
      }
      if (!rowsByGroup.has(g)) rowsByGroup.set(g, [])
      rowsByGroup.get(g)!.push(row)
    }

    const outBlocks: GroupBlock[] = []
    for (const g of groups) {
      const rows = (rowsByGroup.get(g.name) ?? [])
        .map(matchRow)
        .filter((r): r is Row => r !== null)
      // 分组名命中时整组保留；否则按服务器命中情况过滤，全空则不显示该分组
      const groupHit = q ? g.name.toLowerCase().includes(q) : false
      const shown = groupHit ? (rowsByGroup.get(g.name) ?? []) : rows
      if (shown.length === 0 && !groupHit) continue
      outBlocks.push({
        group: g,
        rows: groupHit ? shown : rows,
      })
    }

    return {
      blocks: outBlocks,
      loose: looseRows.map(matchRow).filter((r): r is Row => r !== null),
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [servers, groups, appsByServer, q])

  const toggleGroup = (name: string) => {
    setCollapsedGroups((prev) => {
      const next = new Set(prev)
      next.has(name) ? next.delete(name) : next.add(name)
      return next
    })
  }

  const toggleServer = (id: number) => {
    setCollapsedServers((prev) => {
      const next = new Set(prev)
      next.has(id) ? next.delete(id) : next.add(id)
      return next
    })
  }

  const hasSelection = selection !== null
  const isApp = selection?.kind === 'app'
  const totalApps = apps.length

  /** 一台服务器 + 它下面的应用。服务器与分组内 / 根层两种位置共用。 */
  const renderServer = (row: Row) => {
    const s = row.server
    const sCollapsed = collapsedServers.has(s.id)
    const isSel = selection?.kind === 'server' && selection.id === s.id
    return (
      <div className="branch" key={s.id}>
        <button
          className={'node node-server' + (isSel ? ' selected' : '')}
          onClick={() => p.onSelect({ kind: 'server', id: s.id })}
          onDoubleClick={() => toggleServer(s.id)}
          onContextMenu={(e) => {
            e.preventDefault()
            p.onSelect({ kind: 'server', id: s.id })
            p.onContextMenu?.({ kind: 'server', id: s.id }, e.clientX, e.clientY)
          }}
          title={`${s.name} — ${s.username}@${s.ip}:${s.port}`}
        >
          <span
            className="chev"
            onClick={(e) => {
              e.stopPropagation()
              toggleServer(s.id)
            }}
          >
            {sCollapsed ? (
              <IconChevron size={12} />
            ) : (
              <IconChevron size={12} className="collapsed" />
            )}
          </span>
          <span className="node-icon node-icon-server">
            <IconServer size={15} />
          </span>
          <span className="node-label">
            <Highlight text={s.name} query={query} />
          </span>
          <span className="node-badge">{row.apps.length}</span>
        </button>

        {!sCollapsed && row.apps.length > 0 && (
          <div className="branch-apps">
            {row.apps.map((a) => {
              const aSel = selection?.kind === 'app' && selection.id === a.id
              return (
                <button
                  key={a.id}
                  className={'node node-app' + (aSel ? ' selected' : '')}
                  onClick={() => p.onSelect({ kind: 'app', id: a.id })}
                  onContextMenu={(e) => {
                    e.preventDefault()
                    p.onSelect({ kind: 'app', id: a.id })
                    p.onContextMenu?.({ kind: 'app', id: a.id }, e.clientX, e.clientY)
                  }}
                  title={`${a.name} — ${a.jarName}`}
                >
                  <span className="node-icon node-icon-app">
                    <IconPackage size={13} />
                  </span>
                  <span className="node-label">
                    <Highlight text={a.name} query={query} />
                  </span>
                </button>
              )
            })}
          </div>
        )}
      </div>
    )
  }

  return (
    <aside className="sidebar">
      <div className="sidebar-toolbar">
        <div className="search">
          <IconSearch size={14} />
          <input
            value={query}
            placeholder="搜索服务器 / 应用 / IP"
            onChange={(e) => p.onQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') p.onQuery('')
            }}
          />
          {query && (
            <button className="search-clear" title="清除" onClick={() => p.onQuery('')}>
              <IconX size={12} />
            </button>
          )}
        </div>
        <div className="toolbar-row">
          <button className="btn btn-primary btn-sm" onClick={p.onAddServer} title="新增服务器">
            <IconServer size={13} />
            新增服务器
          </button>
          <button
            className="btn btn-sm"
            disabled={servers.length === 0}
            onClick={p.onAddApp}
            title={servers.length === 0 ? '请先添加服务器' : '新增应用'}
          >
            <IconPackage size={13} />
            新增应用
          </button>
        </div>
      </div>

      <div className="tree">
        <div className="tree-section">
          <span>分组</span>
          <button className="tree-section-add" title="新建分组" onClick={p.onNewGroup}>
            <IconPlus size={13} />
          </button>
        </div>

        {servers.length === 0 && (
          <div className="tree-empty">
            <strong>还没有任何服务器</strong>
            点上方「新增服务器」添加第一台
            <br />
            配置保存在本机，不会离开这台电脑
          </div>
        )}

        {servers.length > 0 && blocks.length === 0 && loose.length === 0 && (
          <div className="tree-empty">
            <strong>没有匹配的结果</strong>
            换个关键词试试
          </div>
        )}

        {blocks.map((b) => {
          const gCollapsed = collapsedGroups.has(b.group.name)
          const appCount = b.rows.reduce((n, r) => n + r.apps.length, 0)
          return (
            <div className="group" key={b.group.name}>
              <button
                className={'group-head' + (gCollapsed ? ' collapsed' : '')}
                onClick={() => toggleGroup(b.group.name)}
                onContextMenu={(e) => {
                  e.preventDefault()
                  p.onGroupMenu?.(b.group, e.clientX, e.clientY)
                }}
                title={`分组：${b.group.name}`}
              >
                <span className="chev">
                  <IconChevron size={12} className="collapsed" />
                </span>
                <span className="node-icon node-icon-group">
                  <IconFolder size={14} />
                </span>
                <span className="group-name">{b.group.name}</span>
                <span className="group-count">{appCount}</span>
              </button>

              {!gCollapsed && b.rows.map((r) => renderServer(r))}
            </div>
          )
        })}

        {loose.length > 0 && (
          <>
            {blocks.length > 0 && <div className="tree-divider" />}
            <div className="tree-section">
              <span>未分组</span>
              <span className="tree-section-hint">直接放在根层</span>
            </div>
            {loose.map((r) => renderServer(r))}
          </>
        )}
      </div>

      <div className="sidebar-footer">
        <button className="btn btn-sm" disabled={!hasSelection} onClick={p.onEdit} title="编辑选中项">
          <IconEdit size={13} />
          编辑
        </button>
        <button className="btn btn-sm" disabled={!hasSelection} onClick={p.onDelete} title="删除选中项">
          <IconTrash size={13} />
          删除
        </button>
        <button className="btn btn-sm" disabled={!isApp} onClick={p.onCopy} title="复制应用">
          <IconCopy size={13} />
          复制
        </button>
      </div>

      <div className="sidebar-status">
        <span className="status-item">
          {servers.length} 台服务器 · {totalApps} 个应用
        </span>
        <span className="spacer" />
        <span className="status-item">{groups.length} 个分组</span>
      </div>
    </aside>
  )
}
