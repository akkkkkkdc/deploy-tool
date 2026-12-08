import type {
  AppItem,
  BranchCheck,
  BranchInfo,
  DeployMode,
  Group,
  HistoryPage,
  HostKey,
  ImportSummary,
  JarVersion,
  PortCheck,
  RemoteFacts,
  RemoteLogContent,
  RemoteLogFile,
  RemoteProcessStatus,
  Server,
  ServerAuthInput,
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
  saveServer: (s: Server, password: string, auth: ServerAuthInput) =>
    backend().SaveServer(s, password, auth) as Promise<number>,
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

  /**
   * 本地项目目录的 git 情况（分支列表）。
   *
   * 不是仓库 / 没装 git 都不会报错 —— 返回的 isRepo 为 false，message 里说明原因。
   */
  listBranches: (projectPath: string) =>
    backend().ListBranches(projectPath) as Promise<BranchInfo>,

  /**
   * 部署前的分支核对：这次要打的分支和本地当前分支一不一样。
   *
   * 不一样时界面要弹二次确认 —— 打错分支上线是很疼的事。
   */
  deployBranchCheck: (appId: number) =>
    backend().DeployBranchCheck(appId) as Promise<BranchCheck>,

  /**
   * 改这个应用打包时用的分支（详情页的分支徽标用）。
   *
   * 传空串 = 跟随本地当前分支。
   */
  setAppBranch: (appId: number, branch: string) =>
    backend().SetAppBranch(appId, branch) as Promise<void>,

  listGroups: () => backend().ListGroups() as Promise<Group[]>,
  createGroup: (name: string) => backend().CreateGroup(name) as Promise<number>,
  renameGroup: (oldName: string, newName: string) =>
    backend().RenameGroup(oldName, newName) as Promise<void>,
  deleteGroup: (name: string) => backend().DeleteGroup(name) as Promise<void>,
  moveServersToGroup: (ids: number[], group: string) =>
    backend().MoveServersToGroup(ids, group) as Promise<void>,

  getSettings: () => backend().GetSettings() as Promise<Settings>,
  saveSettings: (s: Settings) => backend().SaveSettings(s) as Promise<void>,

  /**
   * 部署历史分页。
   * pageSize 传 0 用后端默认的每页 10 条；
   * order 传排序方式（time_desc / time_asc / duration_desc / duration_asc /
   * status / app_name / server_ip），空值按时间倒序。
   */
  listHistoryPage: (page = 1, pageSize = 0, order = '') =>
    backend().ListHistoryPage(page, pageSize, order) as Promise<HistoryPage>,
  helpText: () => backend().HelpText() as Promise<string>,
  /** 启动脚本模板（已知项已替好，剩下的占位符留给用户填）。 */
  scriptTemplate: (appId: number) => backend().ScriptTemplate(appId) as Promise<string>,

  listHostKeys: () => backend().ListHostKeys() as Promise<HostKey[]>,
  forgetHostKey: (host: string, port: number) =>
    backend().ForgetHostKey(host, port) as Promise<void>,

  testConnection: (host: string, port: number, user: string, auth: ServerAuthInput) =>
    backend().TestConnection(host, port, user, auth) as Promise<{
      ok: boolean
      message: string
      fingerprint: string
    }>,

  /**
   * 弹系统文件对话框选一个私钥文件，返回它的内容。
   *
   * 浏览器读不了任意本地路径，所以这一步必须走后端。
   */
  pickPrivateKeyFile: () => backend().PickPrivateKeyFile() as Promise<string>,

  /**
   * 把当前配置导出成 JSON（系统「另存为」），返回落盘路径。
   *
   * 导出文件不含密码和私钥 —— 那些用 DPAPI 加密，跨机器解不开。
   */
  exportConfig: () => backend().ExportConfig() as Promise<string>,
  /** 从 JSON 文件导入配置（系统「打开文件」）。 */
  importConfig: () => backend().ImportConfig() as Promise<ImportSummary>,

  startDeploy: (appId: number, mode: DeployMode = 'full', rollbackVersion = '') =>
    backend().StartDeploy(appId, mode, rollbackVersion) as Promise<void>,
  cancelDeploy: () => backend().CancelDeploy() as Promise<void>,
  /** 远端历史里的 jar 版本（新的在前）—— 回滚选版本用。 */
  listJarVersions: (appId: number) =>
    backend().ListJarVersions(appId) as Promise<JarVersion[]>,

  /** 远端部署目录下的日志文件列表（error/success 会标出来）。 */
  listRemoteLogs: (appId: number) =>
    backend().ListRemoteLogs(appId) as Promise<RemoteLogFile[]>,
  /** 读远端日志的尾部内容。maxBytes 传 0 用后端默认。 */
  readRemoteLog: (appId: number, relPath: string, maxBytes = 0) =>
    backend().ReadRemoteLog(appId, relPath, maxBytes) as Promise<RemoteLogContent>,
  /** 下载远端日志到本地（系统「另存为」对话框），返回落盘路径。 */
  downloadRemoteLog: (appId: number, relPath: string) =>
    backend().DownloadRemoteLog(appId, relPath) as Promise<string>,
  /** 远端应用进程状态（pid 文件 + 进程在不在）。 */
  remoteStatus: (appId: number) =>
    backend().RemoteStatus(appId) as Promise<RemoteProcessStatus>,
  /** 远端服务器的实况（CPU / 内存 / 磁盘 / Java 版本）。 */
  remoteFacts: (appId: number) => backend().RemoteFacts(appId) as Promise<RemoteFacts>,
  /** 远端某个端口有没有被占用。 */
  remotePortCheck: (appId: number, port: number) =>
    backend().RemotePortCheck(appId, port) as Promise<PortCheck>,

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
