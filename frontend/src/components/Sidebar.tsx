import { memo, useCallback, useMemo, useRef, useState, type MouseEvent, type ReactNode } from 'react'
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

/**
 * 展开 / 折叠的小箭头。
 *
 * 它原本只是个 <span>：鼠标点得到，键盘够不着 —— 树只能半截用键盘操作。
 * 补上 role / tabIndex / 键盘处理之后，Tab 能停在箭头上，Enter / 空格能展开收起。
 *
 * 按键处理里 preventDefault + stopPropagation 都不能省：
 * 不 stopPropagation，Enter 会冒泡给外层的节点按钮，把"选中服务器"一起触发；
 * 不 preventDefault，浏览器还会补一次 click，展开收起会连按两下。
 */
function Chevron({
  collapsed,
  onToggle,
  label,
  children,
}: {
  collapsed: boolean
  onToggle: () => void
  label: string
  children: ReactNode
}) {
  return (
    <span
      className="chev"
      role="button"
      tabIndex={0}
      aria-expanded={!collapsed}
      aria-label={label}
      onClick={(e) => {
        e.stopPropagation()
        onToggle()
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          e.stopPropagation()
          onToggle()
        }
      }}
    >
      {children}
    </span>
  )
}

interface AppRowProps {
  app: AppItem
  query: string
  selected: boolean
  onSelect: (id: number) => void
  onContextMenu: (sel: NonNullable<Selection>, x: number, y: number) => void
}

/**
 * 应用行（服务器下面那一层）。
 *
 * memo 要真的生效，props 就必须是稳定引用：
 * - app / query / selected：对象引用来自后端数据，父组件不重建就一直是同一个；
 *   query、selected 是原始值，比对永远可靠。
 * - onSelect / onContextMenu：Sidebar 用 useCallback 包过，引用恒定。
 *
 * 所以父组件状态一变（选中别的应用、日志又刷了几百行……），
 * 没变化的行不会跟着重渲染。
 */
const AppRow = memo(function AppRow(p: AppRowProps) {
  const { app, query, selected, onSelect, onContextMenu } = p

  const handleSelect = useCallback(() => onSelect(app.id), [onSelect, app.id])
  const handleContextMenu = useCallback(
    (e: MouseEvent<HTMLButtonElement>) => {
      e.preventDefault()
      onSelect(app.id)
      onContextMenu({ kind: 'app', id: app.id }, e.clientX, e.clientY)
    },
    [onSelect, onContextMenu, app.id],
  )

  return (
    <button
      className={'node node-app' + (selected ? ' selected' : '')}
      onClick={handleSelect}
      onContextMenu={handleContextMenu}
      title={`${app.name} — ${app.jarName}`}
    >
      <span className="node-icon node-icon-app">
        <IconPackage size={13} />
      </span>
      <span className="node-label">
        <Highlight text={app.name} query={query} />
      </span>
    </button>
  )
})

interface ServerRowProps {
  server: Server
  apps: AppItem[]
  query: string
  /** 这台服务器本身被选中了没有。 */
  selected: boolean
  /** 当前被选中的应用 id（没有选中应用时为 null）。 */
  selectedAppId: number | null
  collapsed: boolean
  onSelect: (id: number) => void
  onSelectApp: (id: number) => void
  onToggle: (id: number) => void
  onContextMenu: (sel: NonNullable<Selection>, x: number, y: number) => void
}

/**
 * 一台服务器 + 它下面的应用。
 *
 * props 稳定性同 AppRow，另外两条：
 * - server / apps 来自 Sidebar 里 useMemo 出来的 blocks / loose，
 *   只要 servers / apps / groups / 搜索词没变，这两个引用就不会变；
 * - collapsed、selected、selectedAppId 都是原始值。
 */
const ServerRow = memo(function ServerRow(p: ServerRowProps) {
  const { server, apps, query, selected, selectedAppId, collapsed, onSelect, onSelectApp, onToggle, onContextMenu } =
    p

  const handleSelect = useCallback(() => onSelect(server.id), [onSelect, server.id])
  const handleToggle = useCallback(() => onToggle(server.id), [onToggle, server.id])
  const handleContextMenu = useCallback(
    (e: MouseEvent<HTMLButtonElement>) => {
      e.preventDefault()
      onSelect(server.id)
      onContextMenu({ kind: 'server', id: server.id }, e.clientX, e.clientY)
    },
    [onSelect, onContextMenu, server.id],
  )

  return (
    <div className="branch">
      <button
        className={'node node-server' + (selected ? ' selected' : '')}
        onClick={handleSelect}
        onDoubleClick={handleToggle}
        onContextMenu={handleContextMenu}
        title={`${server.name} — ${server.username}@${server.ip}:${server.port}`}
      >
        <Chevron collapsed={collapsed} onToggle={handleToggle} label={`展开或折叠 ${server.name}`}>
          {collapsed ? (
            <IconChevron size={12} />
          ) : (
            <IconChevron size={12} className="collapsed" />
          )}
        </Chevron>
        <span className="node-icon node-icon-server">
          <IconServer size={15} />
        </span>
        <span className="node-label">
          <Highlight text={server.name} query={query} />
        </span>
        <span className="node-badge">{apps.length}</span>
      </button>

      {!collapsed && apps.length > 0 && (
        <div className="branch-apps">
          {apps.map((a) => (
            <AppRow
              key={a.id}
              app={a}
              query={query}
              selected={selectedAppId === a.id}
              onSelect={onSelectApp}
              onContextMenu={onContextMenu}
            />
          ))}
        </div>
      )}
    </div>
  )
})

interface GroupHeadProps {
  group: Group
  appCount: number
  collapsed: boolean
  onToggle: (name: string) => void
  onContextMenu: (group: Group, x: number, y: number) => void
}

/**
 * 分组标题（文件夹那一行）。
 *
 * 整行就是一个 button，点它 / 键盘 Enter 都展开收起，
 * 所以里面的箭头只是装饰，不用再单独占一个 Tab 位。
 */
const GroupHead = memo(function GroupHead(p: GroupHeadProps) {
  const { group, appCount, collapsed, onToggle, onContextMenu } = p

  const handleToggle = useCallback(() => onToggle(group.name), [onToggle, group.name])
  const handleContextMenu = useCallback(
    (e: MouseEvent<HTMLButtonElement>) => {
      e.preventDefault()
      onContextMenu(group, e.clientX, e.clientY)
    },
    [onContextMenu, group],
  )

  return (
    <button
      className={'group-head' + (collapsed ? ' collapsed' : '')}
      onClick={handleToggle}
      onContextMenu={handleContextMenu}
      title={`分组：${group.name}`}
    >
      <span className="chev">
        <IconChevron size={12} className="collapsed" />
      </span>
      <span className="node-icon node-icon-group">
        <IconFolder size={14} />
      </span>
      <span className="group-name">{group.name}</span>
      <span className="group-count">{appCount}</span>
    </button>
  )
})

export default memo(function Sidebar(p: Props) {
  const { servers, apps, groups, selection, query } = p
  const [collapsedGroups, setCollapsedGroups] = useState<Set<string>>(new Set())
  const [collapsedServers, setCollapsedServers] = useState<Set<number>>(new Set())

  /**
   * 把父组件传进来的回调钉成恒定引用。
   *
   * App.tsx 里的 onContextMenu / onGroupMenu 是每次渲染都新建的函数，
   * 直接透传给 memo 化的行，行就会跟着一起重渲染 —— memo 等于白做。
   * 用 ref 存住最新版、外包一层 useCallback，回调引用就恒定不变了。
   * （ref 每次渲染都会更新，所以拿到的永远是父组件最新的那个函数。）
   */
  const selectRef = useRef(p.onSelect)
  selectRef.current = p.onSelect
  const onSelectServer = useCallback((id: number) => {
    selectRef.current({ kind: 'server', id })
  }, [])
  const onSelectApp = useCallback((id: number) => {
    selectRef.current({ kind: 'app', id })
  }, [])

  const ctxRef = useRef(p.onContextMenu)
  ctxRef.current = p.onContextMenu
  const onContextMenu = useCallback(
    (sel: NonNullable<Selection>, x: number, y: number) => ctxRef.current?.(sel, x, y),
    [],
  )

  const groupMenuRef = useRef(p.onGroupMenu)
  groupMenuRef.current = p.onGroupMenu
  const onGroupMenu = useCallback(
    (g: Group, x: number, y: number) => groupMenuRef.current?.(g, x, y),
    [],
  )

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

  const toggleGroup = useCallback((name: string) => {
    setCollapsedGroups((prev) => {
      const next = new Set(prev)
      next.has(name) ? next.delete(name) : next.add(name)
      return next
    })
  }, [])

  const toggleServer = useCallback((id: number) => {
    setCollapsedServers((prev) => {
      const next = new Set(prev)
      next.has(id) ? next.delete(id) : next.add(id)
      return next
    })
  }, [])

  const hasSelection = selection !== null
  const isApp = selection?.kind === 'app'
  const totalApps = apps.length

  // 选中项只以原始值传给行：只有真的被选中的那一两行会重渲染。
  const selectedServerId = selection?.kind === 'server' ? selection.id : null
  const selectedAppId = selection?.kind === 'app' ? selection.id : null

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
              <GroupHead
                group={b.group}
                appCount={appCount}
                collapsed={gCollapsed}
                onToggle={toggleGroup}
                onContextMenu={onGroupMenu}
              />

              {!gCollapsed &&
                b.rows.map((r) => (
                  <ServerRow
                    key={r.server.id}
                    server={r.server}
                    apps={r.apps}
                    query={query}
                    selected={selectedServerId === r.server.id}
                    selectedAppId={selectedAppId}
                    collapsed={collapsedServers.has(r.server.id)}
                    onSelect={onSelectServer}
                    onSelectApp={onSelectApp}
                    onToggle={toggleServer}
                    onContextMenu={onContextMenu}
                  />
                ))}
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
            {loose.map((r) => (
              <ServerRow
                key={r.server.id}
                server={r.server}
                apps={r.apps}
                query={query}
                selected={selectedServerId === r.server.id}
                selectedAppId={selectedAppId}
                collapsed={collapsedServers.has(r.server.id)}
                onSelect={onSelectServer}
                onSelectApp={onSelectApp}
                onToggle={toggleServer}
                onContextMenu={onContextMenu}
              />
            ))}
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
})
