export interface Server {
  id: number
  name: string
  ip: string
  port: number
  username: string
  serverPath: string
  remark: string
  group: string
  hasPassword: boolean
}

export interface AppItem {
  id: number
  serverId: number
  name: string
  jarName: string
  shName: string
  shPath: string
  scriptArgs: string
  mavenModule: string
  localProjectPath: string
  serverName: string
  ip: string
  port: number
  username: string
  serverPath: string
  /** 部署后是否做启动探活（等应用真正起来）。 */
  probeEnabled: boolean
  /** 健康检查地址（可选）。 */
  probeUrl: string
  /** 启动日志文件名（可选，相对远端部署目录）。 */
  probeLog: string
  /** 服务端口（可选）。填了探活就优先按这个端口有没有开始监听判定就绪。 */
  probePort: number
}

export interface Settings {
  jdkHome: string
  mavenHome: string
  mavenRepo: string
  mavenRealm: string
}

export interface HistoryItem {
  id: number
  appId: number
  appName: string
  jarName: string
  serverIp: string
  status: string
  /** 部署完成时间（已由后端转成本地时区）。 */
  deployedAt: string
  /** 从点击「部署」到结束的总耗时（毫秒）。 */
  durationMs: number
  /** 从启动脚本执行完到探活确认应用起来的耗时（毫秒）。 */
  startupMs: number
}

export interface HostKey {
  host: string
  port: number
  fingerprint: string
  keyType: string
  addedAt: string
}

/** 一个服务器分组，对应侧边栏里的一个「文件夹」。 */
export interface Group {
  id: number
  name: string
  sortOrder: number
  serverCount: number
}

export type LogLevel = 'info' | 'cmd' | 'ok' | 'warn' | 'err'

export interface LogLine {
  id: number
  level: LogLevel
  text: string
  ts: string
}

export type Selection =
  | { kind: 'server'; id: number }
  | { kind: 'app'; id: number }
  | null

export type DialogState =
  | { type: 'server'; server?: Server }
  | { type: 'app'; app?: AppItem; presetServerId?: number }
  | { type: 'settings' }
  | { type: 'history' }
  | { type: 'help' }
  | { type: 'template' }
  | { type: 'group'; group?: Group }
  | { type: 'move'; serverId: number }
  | { type: 'confirm'; title: string; message: string; danger?: boolean; confirmText?: string; onConfirm: () => void }
  | null
