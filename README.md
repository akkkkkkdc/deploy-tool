# 一键部署工具

[![⬇ 下载 DeployTool.exe（Windows x64）](https://img.shields.io/badge/%E2%AC%87%20%E4%B8%8B%E8%BD%BD%20DeployTool.exe-2EC46B?style=for-the-badge&logo=github&logoColor=white)](https://github.com/akkkkkkdc/deploy-tool/releases/latest/download/DeployTool.exe)

**Windows 10 / 11 x64 · 单文件 exe 约 15 MB · 双击即用 · 不用装任何运行时**

Java 微服务一键部署工具：本地 Maven 打包 → 上传到服务器 → 执行启动脚本 → **等应用真的起来**。

![主界面](docs/screenshots/00-main.png)

---

## 功能

### 一键部署

选中应用点一下「部署」，自动走完：

```
Maven 打包 → 定位 Jar → SFTP 上传 → 写部署记录 → 校验远端文件 → 执行启动脚本 → 探活
```

每一步都有实时日志，步骤条实时显示进度，失败时直接标红在哪一步。
部署过程中可以随时取消。

### 启动探活 —— 等应用真的起来

启动脚本跑完 ≠ 应用起来了。Java 进程往往还要几十秒才就绪，
脚本早就返回了，界面却显示「部署完成」。

探活会继续等，判定按从强到弱：

1. **日志**：远端日志里出现 `Started Xxx in 12.345 seconds` → 判定就绪，顺带拿到应用自报的真实启动耗时
2. **端口开始监听**（默认走这条）：找到这个 Jar 的 java 进程，看它实际监听了哪个端口，
   端口进入 LISTEN 状态才算就绪

> 「进程存在」**不算**就绪 —— `nohup` 一执行进程就有了，但那时 Spring 上下文
> 可能还要十几秒才起来，端口还没监听。按进程判定等于没探。

端口从三个地方拿，任选其一：

- 应用配置里手填「**服务端口**」（最省事，填了就只认这个端口）
- 日志里应用自己报的端口（`Tomcat started on port(s): 8080`、`Netty started on port(s): 8080`）
- 该 jar 进程实际持有的监听端口（从 `ss` / `netstat` 反查）

> 同一台机器上有多个应用用**同一个 jar 名**时，工具会再按「进程的工作目录 = 远端部署目录」
> 精确认人，认不错。

第一次立即探，之后每 30 秒一次、最多 5 次。起不来会告诉你**还在等哪个端口**。

判定也只看**本次启动新写出来的**日志 —— 你自己的脚本如果用 `>>` 追加日志，
上一轮残留的 `Started X in ...` 不会被误当成本次启动成功。

开关在**控制台右上角**，按应用单独设置；关掉后步骤条和日志编号同步少一步。

![探活开关](docs/screenshots/15-probe-toggle-on.png)

### 探活失败时，直接把这次的日志摆给你看

不用自己 ssh 上去翻日志。探活没过，部署日志区里直接贴出**本次部署新写出来的**
那些行 —— 红色，一眼能看见：

```
本次部署日志（logs/app.log，新增 3 行）：
2026-12-03 10:00:05 INFO  ... Tomcat started on port(s): 9500 (http)
2026-12-03 10:00:06 ERROR ... APPLICATION FAILED TO START
Caused by: java.lang.IllegalStateException: bean init failed
```

日志文件**自动找**，不用配路径：扫描远端部署目录往下 0~2 层的
`*.log` / `*.out`（所以 `<部署目录>/logs/`、`<部署目录>/logs/bak/` 都覆盖到）。

关键是「**本次**」两个字：

- 启动脚本跑之前，工具先给每个候选日志文件记一个大小快照
- 探活时只取**快照之后新增的部分** —— 你 `>>` 追加的旧内容不会混进来
- 本次新起的日志文件整份贴出；被轮转（`mv` 到 `bak/`）出来的归档文件不会被误当成新日志

> 你的启动脚本如果把输出重定向到了 `/dev/null`（`>/dev/null 2>&1`），
> 远端就一个日志文件都没有，这里自然贴不出来。
> 把脚本改成 `> logs/<名字>.log 2>&1`（`logs/` 目录工具会自动扫到）就行。

### 任务栏图标：部署完了没、成没成，一眼看见

点完「部署」就可以去干别的了。部署一有结果，**任务栏的图标会闪起来**，
同时换成对应的颜色：

- **绿勾** = 部署成功
- **红叉** = 部署失败

闪烁会一直持续到**你点开窗口**为止 —— 它在闪，就说明有结果你还没看。
点开了，闪烁自动停。

图标颜色会保留到下一次部署开始，方便你随时在任务栏上确认「上次那趟成没成」。
部署被**取消**不算失败，不会给红叉。

### 部署前环境预检

点「部署」之前先把配置检查一遍：JDK / Maven 路径有没有效、本地项目路径对不对、
`pom.xml` 在不在、密码填没填……

缺什么**一次列全**，每条都写清楚去哪儿改；预检不过**根本不去连服务器**。

![环境预检](docs/screenshots/17-preflight-check.png)

### 启动方式：写脚本，或者不写

应用的「启动脚本」**可以留空**。留空时工具用默认方式启动：

1. 先停掉远端同名的旧进程
2. `nohup java -jar <Jar 包名> &` 后台启动
3. 输出写进部署目录的 `nohup.out`（探活起不来时日志里能看到它）

需要带 Spring profile、端口、GC 参数，或者要区分 `start` / `stop` / `status`，
就自己写脚本 —— 顶栏的「**脚本模板**」按钮里有一份完整的参考：

![脚本模板](docs/screenshots/19-script-template.png)

模板里**工具知道的已经替好了**（Jar 包名、远端部署目录），
剩下 `{{PORT}}` / `{{ACTIVE_PROFILE}}` / `{{OOM_NAME}}` 三个占位符留着，
模板自带对照表说明每个填什么，填完存成 `.sh` 传到远端部署目录，
再在应用配置里填「启动脚本」的文件名就行。

### 服务器与应用管理

- **服务器分组**（测试 / 生产 / 自定义），可建、改名、删、移动服务器
- 每个应用单独配：远端部署目录、Jar 包名、启动脚本（可选）、脚本参数、本地项目路径、Maven 模块、服务端口
- **密码用 Windows DPAPI 加密**后存本地，不是明文
- 首次连接记录 **SSH 主机密钥指纹**，之后对不上直接拒绝连接（防中间人）
- 侧边栏搜索过滤、宽度可拖拽；右键菜单：部署 / 编辑 / 复制 / 删除
  （右键菜单**只作用于你右键的那一行**，不会串到别的东西上）

### 部署历史

每次部署的时间、状态、**总耗时**、**启动耗时**都记着，随时回查。

![部署历史](docs/screenshots/13-history-dialog.png)

### 其它

- 快捷键：`Ctrl+F` 搜索、`Ctrl+D` 部署、`Esc` 关闭弹窗
- 部署可随时取消
- 部署日志可一键复制

---

## 快速开始

1. **设置** → 填 JDK、Maven、本地仓库路径
   （留空就用系统 PATH 里的 `java` / `mvn`，也行）
2. **新增服务器** → 名称、IP、SSH 端口、账号、密码
   填完点「测试连接」确认能连上
3. **新增应用** → 选这台服务器，填 Jar 包名、
   以及**本地项目路径**（含 `pom.xml` 的 Maven 工程目录）
   - 启动脚本**留空**＝默认启动（`java -jar`）
   - 要自己控制就点顶栏「脚本模板」拿一份参考
4. 选中应用 → 点右上角「部署」

---

## 说明

- 数据存在 `%APPDATA%\deploy-tool\data\deploy_tool.db`（SQLite），完全本地，不上传到任何地方
- 服务器密码用 Windows DPAPI 加密，换机器 / 换 Windows 账号就解不开了
- 私有仓库账号目前是明文存的，用不到就别填
- 旧版本历史见 [Releases 页面](https://github.com/akkkkkkdc/deploy-tool/releases)

## 从源码构建

需要 Go 1.25 + Node 20。

```bash
go install github.com/wailsapp/wails/v2/cmd/wails@v2.10.2
cd frontend && npm install && cd ..
wails build -o DeployTool
```

产物在 `build/bin/DeployTool`（改名成 `DeployTool.exe` 即可运行）。
单元测试：`go test ./...`。

> 更详细的开发记录（逐版本变更、架构取舍、数据迁移、验证过程）见
> [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md)。

## 技术栈

Go 1.25 · Wails v2 · React 18 · TypeScript · SQLite
