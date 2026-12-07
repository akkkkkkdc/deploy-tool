import type {
  AppItem,
  DeployMode,
  Group,
  HistoryPage,
  HostKey,
  JarVersion,
  Server,
  Settings,
} from './types'

/**
 * Wails 会在页面里注入 window.go.main.App 与 window.runtime。
 * 这里直接使用它们，避免依赖 wails 代码生成目录，前端可独立构建。
 */
declare global {
  interface Window {
    go?: {
      main: {
        App: Record<string, (...args: any[]) => Promise<any>>
      }
    }
    runtime?: {
      EventsOn: (name: string, cb: (...data: any[]) => void) => () => void
      EventsOff: (name: string) => void
      Quit: () => void
    }
  }
}

function backend() {
  const b = window.go?.main?.App
  if (!b) {
    throw new Error('后端未就绪')
  }
  return b
}

export const API = {
  isReady: () => window.go?.main?.App?.IsReady?.() ?? Promise.resolve(false),

  listServers: () => backend().ListServers() as Promise<Server[]>,
  saveServer: (s: Server, password: string) =>
    backend().SaveServer(s, password) as Promise<number>,
  deleteServer: (id: number) => backend().DeleteServer(id) as Promise<void>,
  /** 解密取回服务器密码，仅用于编辑弹窗回显。 */
  getServerPassword: (id: number) => backend().GetServerPassword(id) as Promise<string>,

  listApps: () => backend().ListApps() as Promise<AppItem[]>,
  saveApp: (a: AppItem) => backend().SaveApp(a) as Promise<number>,
  deleteApp: (id: number) => backend().DeleteApp(id) as Promise<void>,
  /** 单独开关某个应用的启动探活（不覆盖其它配置）。 */
  setAppProbe: (appId: number, enabled: boolean) =>
    backend().SetAppProbe(appId, enabled) as Promise<void>,
  moveApp: (appId: number, serverId: number) =>
    backend().MoveApp(appId, serverId) as Promise<void>,
  copyApp: (id: number) => backend().CopyApp(id) as Promise<AppItem>,

  listGroups: () => backend().ListGroups() as Promise<Group[]>,
  createGroup: (name: string) => backend().CreateGroup(name) as Promise<number>,
  renameGroup: (oldName: string, newName: string) =>
    backend().RenameGroup(oldName, newName) as Promise<void>,
  deleteGroup: (name: string) => backend().DeleteGroup(name) as Promise<void>,
  moveServersToGroup: (ids: number[], group: string) =>
    backend().MoveServersToGroup(ids, group) as Promise<void>,

  getSettings: () => backend().GetSettings() as Promise<Settings>,
  saveSettings: (s: Settings) => backend().SaveSettings(s) as Promise<void>,

  /** 部署历史分页（新的在前）。pageSize 传 0 用后端默认的每页 10 条。 */
  listHistoryPage: (page = 1, pageSize = 0) =>
    backend().ListHistoryPage(page, pageSize) as Promise<HistoryPage>,
  helpText: () => backend().HelpText() as Promise<string>,
  /** 启动脚本模板（已知项已替好，剩下的占位符留给用户填）。 */
  scriptTemplate: (appId: number) => backend().ScriptTemplate(appId) as Promise<string>,

  listHostKeys: () => backend().ListHostKeys() as Promise<HostKey[]>,
  forgetHostKey: (host: string, port: number) =>
    backend().ForgetHostKey(host, port) as Promise<void>,

  testConnection: (host: string, port: number, user: string, password: string) =>
    backend().TestConnection(host, port, user, password) as Promise<{
      ok: boolean
      message: string
      fingerprint: string
    }>,

  startDeploy: (appId: number, mode: DeployMode = 'full', rollbackVersion = '') =>
    backend().StartDeploy(appId, mode, rollbackVersion) as Promise<void>,
  cancelDeploy: () => backend().CancelDeploy() as Promise<void>,
  /** 远端历史里的 jar 版本（新的在前）—— 回滚选版本用。 */
  listJarVersions: (appId: number) =>
    backend().ListJarVersions(appId) as Promise<JarVersion[]>,

  chooseDirectory: (title: string, current: string) =>
    backend().ChooseDirectory(title, current) as Promise<string>,
  revealPath: (path: string) => backend().RevealPath(path) as Promise<void>,

  /**
   * 把日志另存为文件。
   *
   * 走系统「另存为」对话框，返回落盘路径；用户取消时返回空串。
   */
  saveLogFile: (content: string) => backend().SaveLogFile(content) as Promise<string>,

  /**
   * 用户已经看到窗口了 —— 停掉任务栏闪烁。
   * 幂等；后端没就绪时静默跳过。
   */
  ackTaskbarResult: () =>
    window.go?.main?.App?.AckTaskbarResult?.() ?? Promise.resolve(),
}

export function onEvent(name: string, cb: (...data: any[]) => void): () => void {
  return window.runtime?.EventsOn(name, cb) ?? (() => undefined)
}

/** 把后端返回的错误统一转成可读文案。 */
export function errText(e: unknown): string {
  if (typeof e === 'string') return e
  if (e instanceof Error) return e.message
  return String(e ?? '未知错误')
}
