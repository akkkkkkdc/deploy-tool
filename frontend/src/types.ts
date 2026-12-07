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
  /** 探活的时间预算（秒）。0 = 用默认的 180 秒。 */
  probeTimeoutSec: number
}

export interface Settings {
  jdkHome: string
  mavenHome: string
  mavenRepo: string
  mavenRealm: string
  /** 增量构建：跳过 clean（默认关，即每次全量 clean）。 */
  mavenIncremental: boolean
  /** -B 批处理模式：去掉 ANSI 颜色与进度条（默认开）。 */
  mavenBatch: boolean
  /** -Dmaven.test.skip=true：连测试源码都不编译（默认关）。 */
  mavenSkipTestCompile: boolean
  /** -o 离线构建（默认关）。 */
  mavenOffline: boolean
  /** -T 1C 多模块并行构建（默认关）。 */
  mavenParallel: boolean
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

/** 部署历史的一页。 */
export interface HistoryPage {
  /** 本页记录（新的在前）。 */
  items: HistoryItem[]
  /** 全部记录条数。 */
  total: number
  /** 当前页码，从 1 开始。 */
  page: number
  /** 每页条数。 */
  pageSize: number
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

/**
 * 部署模式。
 * - full 完整流程（打包 → 上传 → 启动 → 探活）
 * - upload 跳过打包，直接传本地已有的 jar
 * - restart 不打包不上传，只执行启动脚本
 * - rollback 把远端历史里的某个 jar 换回去
 */
export type DeployMode = 'full' | 'upload' | 'restart' | 'rollback'

/** 远端历史里的一个 jar 版本。 */
export interface JarVersion {
  /** 文件名（相对远端 .dt-history/）。 */
  file: string
  /** 修改时间（epoch 秒）。 */
  mtimeUnix: number
  /** 字节数。 */
  size: number
}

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
