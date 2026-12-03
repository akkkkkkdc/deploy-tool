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
  deployedAt: string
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
  | { type: 'group'; group?: Group }
  | { type: 'move'; serverId: number }
  | { type: 'confirm'; title: string; message: string; danger?: boolean; confirmText?: string; onConfirm: () => void }
  | null
