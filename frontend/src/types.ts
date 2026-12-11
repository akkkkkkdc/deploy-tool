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
  /** 认证方式：password（密码）/ key（私钥）。 */
  authType: string
  /** 是否已经存了私钥（只给标记，不给私钥正文）。 */
  hasPrivateKey: boolean
}

/**
 * 服务器的认证凭据（入参）。
 *
 * 私钥正文与口令只往上传，不往回传 —— 后端不回显它们。
 */
export interface ServerAuthInput {
  /** 密码（authType=password 时用）。 */
  password: string
  /** 私钥正文（PEM / OpenSSH 格式，authType=key 时用）。 */
  privateKey: string
  /** 私钥口令（私钥本身带口令时才需要）。 */
  passphrase: string
}

/** 服务器的认证方式。 */
export type AuthType = 'password' | 'key'

/** 导入配置的结果摘要。 */
export interface ImportSummary {
  /** 导入的文件路径。 */
  path: string
  /** 新建的服务器数。 */
  serversAdded: number
  /** 更新（复用已有）的服务器数。 */
  serversUpdated: number
  /** 新建的应用数。 */
  appsAdded: number
  /** 更新（复用已有）的应用数。 */
  appsUpdated: number
  /** 新建的分组数。 */
  groupsAdded: number
  /** 是否导入了全局设置。 */
  settingsImported: boolean
  /** 导入后仍然没有凭据的服务器名。 */
  missingCredentials: string[]
  /** 导入过程中的提醒。 */
  warnings: string[]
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
  /**
   * 打包时用的分支（留空 = 用当前工作目录打包）。
   *
   * 填的分支和当前分支不一样时，部署会先把该分支的已提交内容导出到临时目录
   * 再打包 —— 不切分支、不 stash、不动用户的工作目录。
   */
  branch: string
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

/** git 仓库里的一个分支。 */
export interface GitBranch {
  /** 分支名。远程分支是 origin/main 这种形式。 */
  name: string
  /** 当前工作目录就在这个分支上。 */
  current: boolean
  /** 是远程分支（本地只缓存了它的引用，没有检出）。 */
  remote: boolean
}

/** 本地项目目录的 git 情况。 */
export interface BranchInfo {
  /** 这个目录在一个 git 仓库里。 */
  isRepo: boolean
  /** 仓库根目录（不是仓库时为空）。 */
  root: string
  /** 当前分支（不是仓库时为空）。 */
  current: string
  /** 可选的分支列表。 */
  branches: GitBranch[]
  /** 不能选分支时的说明（界面直接显示）。 */
  message: string
}

/** 部署前的分支核对结果。 */
export interface BranchCheck {
  /** 应用配置里指定的部署分支（没配就是空串）。 */
  selected: string
  /** 本地当前在哪个分支上（读不到就是空串）。 */
  current: string
  /** 两个分支不一致 —— 要弹二次确认。 */
  differs: boolean
  /** 说给用户听的话，界面直接显示。 */
  message: string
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
  /**
   * 部署失败时自动把远端换回备份版本（默认关）。
   *
   * 打开后：完整部署 / 只上传一旦失败（探活起不来、校验对不上），
   * 会自动把覆盖前的 jar 换回去并重新启动。
   * 用户主动取消时**不会**回滚 —— 取消的意思是"别碰这台机器"。
   */
  autoRollback: boolean
  /**
   * 就地打包：直接在项目目录里跑 Maven，不复制临时副本（默认开）。
   *
   * 关掉就退回旧行为：把工作目录复制到临时副本再打包 ——
   * 好处是不跟 IDE 抢同一个 target/。
   *
   * 跨分支打包（选了别的分支）不受这个开关影响。
   */
  buildInPlace: boolean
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
  /** true = 当前跑着的就是这一版（选「上一版」时要跳过它）。 */
  current: boolean
}

export interface LogLine {
  id: number
  level: LogLevel
  text: string
  ts: string
}

/**
 * 构建失败诊断（后端从 Maven 输出里提炼出来的）。
 *
 * Maven 动辄几千行输出，光在日志里翻太慢 —— 这份结构化结论
 * 让「哪一阶段、哪个文件第几行、怎么改」一眼可见。
 */
export interface BuildDiag {
  /** 失败阶段标识（compile / testCompile / resources / package / deps …）。 */
  stage: string
  /** 阶段的中文说明。 */
  stageText: string
  /** 错误总数。 */
  errorCount: number
  /** 错误集中出现的文件。 */
  files: DiagFile[]
  /** 关键错误条目。 */
  items: DiagItem[]
  /** 通用建议。 */
  hints: string[]
  /** 命中的内置知识点。 */
  knowledge: DiagKB[]
}

/** 诊断里出现的一个文件。 */
export interface DiagFile {
  /** 绝对路径。 */
  path: string
  /** 这个文件里有多少处错误。 */
  count: number
  /** 出错的行号。 */
  lines?: number[]
}

/** 一条编译错误。 */
export interface DiagItem {
  /** 出错文件（绝对路径）。 */
  file: string
  /** 行号（0 = 没解析出来）。 */
  line: number
  /** 列号（0 = 没解析出来）。 */
  col: number
  /** 错误正文。 */
  msg: string
  /** 错误类别（constructor / symbol / package …）。 */
  kind: string
  /** 错误下面的补充行（「需要: …」「找到: …」）。 */
  detail?: string[]
}

/** 一条内置知识点。 */
export interface DiagKB {
  /** 标题：这属于哪一类问题。 */
  title: string
  /** 为什么会出现。 */
  why: string
  /** 怎么办，一条一条。 */
  how?: string[]
}

/** 上一次部署的失败信息（「重试」「复制错误」用）。 */
export interface DeployFailure {
  /** 出错的应用 id（0 = 不知道）。 */
  appId: number
  /** 应用名。 */
  appName: string
  /** 这次的部署模式。 */
  mode: DeployMode
  /** 失败原因（后端给的原始信息）。 */
  error: string
  /** 是用户主动取消的（取消不是失败，措辞要分开）。 */
  cancelled?: boolean
}

/** 远端部署目录里的一个日志文件。 */
export interface RemoteLogFile {
  /** 相对部署目录的路径，例如 logs/industry-error.log。 */
  path: string
  /** 文件名。 */
  name: string
  /** 字节数。 */
  size: number
  /** 修改时间（epoch 秒，0 = 未知）。 */
  modUnix: number
  /** 文件性质：error / success / debug / log。 */
  kind: 'error' | 'success' | 'debug' | 'log'
  /**
   * 是不是归档 / 历史文件。
   *
   * 归档 = 放在 bak/ 这类归档目录里，或者文件名带日期后缀
   *（industry-error-2026-12-05.log 这种按天滚动的历史文件）。
   * 界面默认不显示这些。
   */
  archived: boolean
}

/** 读到的远端日志内容。 */
export interface RemoteLogContent {
  path: string
  content: string
  /** 文件总字节数。 */
  totalSize: number
  /** 是否只取了尾部。 */
  truncated: boolean
  /** 远端文件编码：utf-8 / gbk / unknown。 */
  encoding: string
  /** 返回了多少行（已经被行数上限裁过）。 */
  lines: number
  /** 行数有没有被上限裁掉（true = 界面只显示了最后几行）。 */
  lineTruncated: boolean
  /** 尾部窗口的行数（常规 200；为了带上时间点可能变多）。界面用它提示「只显示最后 N 行」。 */
  maxLines: number
  /**
   * 保底的那个时间点（最近一个带时间戳的行）。
   *
   * 尾部窗口里一个时间戳都没有时，后端会往回多带一些行，
   * 至少带出一个时间点 —— 空 = 这份日志从头到尾都没有时间戳。
   */
  anchorTS: string
  /** 锚点和尾部窗口之间折叠了多少行（0 = 没折叠）。 */
  anchorSkipped: number
  /** 带时间戳的那些行 —— 界面靠它做「按时间跳转」。 */
  entries: RemoteLogEntry[]
}

/** 日志里带时间戳的一行。 */
export interface RemoteLogEntry {
  /** 行号（0 起，对应 content 的行）。 */
  line: number
  /** 时间文本，原样保留（如 "2026-12-07 10:00:01"）。 */
  ts: string
  /** epoch 毫秒（本地时区）。只有时分秒的行用推断出来的日期。 */
  ms: number
}

/** 远端应用进程状态。 */
export interface RemoteProcessStatus {
  /** 找到的 pid 文件名。 */
  pidFile: string
  /** 进程号（0 = 没读到）。 */
  pid: number
  /** 进程还在不在。 */
  alive: boolean
  /** 补充说明。 */
  note: string
  /** 凭什么这么判断的：'pid 文件' / '进程扫描' / ''（没判断出来）。 */
  source: string
  /** 进程正在监听的端口（扫进程时才有）。 */
  ports: number[]
}

/**
 * 远端服务器的实况（一次 SSH 往返采回来的一组数）。
 *
 * 对应 Spug 的监控中心 / FinalShell 的服务器面板 —— 部署失败最常见的两条原因
 * （磁盘满、端口被占）都能从这儿提前看出来。
 */
export interface RemoteFacts {
  hostname: string
  os: string
  kernel: string
  arch: string
  /** CPU 核数。 */
  cores: number
  /** 1/5/15 分钟负载。 */
  loadAvg: string
  /** 开机时长。 */
  uptime: string
  /** 远端 java -version 的第一行（取不到就是空串）。 */
  javaVersion: string
  /** 内存总量（MB）。 */
  memTotalMb: number
  /** 已用内存（MB）。 */
  memUsedMb: number
  /** 可用内存（MB）。 */
  memAvailableMb: number
  /** 内存占用百分比。 */
  memPercent: number
  /** 部署目录所在分区的总容量（MB）。 */
  diskTotalMb: number
  /** 已用空间（MB）。 */
  diskUsedMb: number
  /** 剩余空间（MB）。 */
  diskFreeMb: number
  /** 磁盘占用百分比。 */
  diskPercent: number
  /** 部署目录所在的挂载点。 */
  diskMount: string
  /** 采集不到的项的说明（直接显示给用户看）。 */
  notes: string[]
}

/** 远端端口占用检查结果。 */
export interface PortCheck {
  /** 检查的端口。 */
  port: number
  /** 有没有人在监听。 */
  inUse: boolean
  /** 占用者信息（进程名 / pid），取不到就是空串。 */
  listener: string
  /** 靠什么判断的：'ss' / 'netstat' / 'proc' / ''（判断不了）。 */
  source: string
  /** 补充说明。 */
  note: string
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
  | { type: 'remotelogs'; app: AppItem }
  | { type: 'rollback'; app: AppItem }
  | { type: 'confirm'; title: string; message: string; danger?: boolean; confirmText?: string; onConfirm: () => void }
  | null
