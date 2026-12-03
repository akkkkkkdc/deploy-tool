# 启动脚本模板

## 先搞清楚：不写脚本也能部署

应用的「启动脚本」**可以留空**。留空时工具会用默认方式启动：

1. 先停掉远端同名的旧进程
2. `nohup java -jar <Jar 包名> &` 后台启动
3. 输出写进远端部署目录下的 `nohup.out`（探活失败时日志里能看到它）

默认方式够用就别写脚本。只有下面这些情况才需要自己写：

- 要带 Spring profile、端口、GC 参数、多个 Jar 依赖
- 要区分 `start` / `stop` / `status`（工具默认传 `restart`）
- 应用不是「一个 Jar 直接跑」这种形态

---

## 模板

把下面内容存成一个 `.sh` 文件（文件名随意，例如 `uu-industry.sh`），
传到应用的**远端部署目录**里，再在应用配置里把「启动脚本」填成这个文件名
（只填文件名，不带路径）。

```bash
#!/bin/bash
# 载入系统环境（JDK、PATH 都在这里面）
source /etc/profile

# ═══ 需要你填的部分 ═══════════════════════════════════════
# Jar 包名（要和部署上去的文件名一致）
APP_NAME={{JAR_NAME}}

# 服务端口（要和应用里配置的端口一致）
SERVER_PORT={{PORT}}

# 启动环境（Spring profile，比如 dev / test / uat / prod）
ACTIVE={{ACTIVE_PROFILE}}

# Jar 所在的远端部署目录
JAR_HOME={{REMOTE_DIR}}

# OOM dump 文件名前缀（内存溢出时会在 JAR_HOME 下生成 <OOM_NAME>.hprof）
OOM_NAME={{OOM_NAME}}
# ══════════════════════════════════════════════════════════

# 下面这些不用改

# 使用说明
usage() {
    echo "Usage: sh $0 [start|stop|restart|status]"
    exit 1
}

# 检查程序是否在运行：用端口找进程
is_exist() {
    pid=$(ps -ef | grep $SERVER_PORT | grep -v grep | awk '{print $2}')
    if [ -z "${pid}" ]; then
        return 1
    else
        return 0
    fi
}

# 启动
start() {
    is_exist
    if [ $? -eq "0" ]; then
        echo "${APP_NAME} is already running. pid=${pid} ."
    else
        cd $JAR_HOME
        nohup java -jar $APP_NAME \
            --spring.profiles.active=$ACTIVE \
            --server.port=$SERVER_PORT \
            -XX:+HeapDumpOnOutOfMemoryError \
            -XX:HeapDumpPath=$JAR_HOME/$OOM_NAME.hprof \
            > $JAR_HOME/nohup.out 2>&1 &
        echo "${APP_NAME} is started."
    fi
}

# 停止：先给一次 SIGTERM 让它优雅退出，不行再强杀
stop() {
    is_exist
    if [ $? -eq "0" ]; then
        kill $pid 2>/dev/null
        sleep 2
        kill -9 $pid 2>/dev/null
        echo "${APP_NAME} stoped"
    else
        echo "${APP_NAME} is not running"
    fi
}

# 输出运行状态
status() {
    is_exist
    if [ $? -eq "0" ]; then
        echo "${APP_NAME} is running. Pid is ${pid}"
    else
        echo "${APP_NAME} is NOT running."
    fi
}

# 重启
restart() {
    stop
    start
}

# 根据输入参数选择对应方法，不输入则打印使用说明
case "$1" in
    "start")
        start
        ;;
    "stop")
        stop
        ;;
    "status")
        status
        ;;
    "restart")
        restart
        ;;
    *)
        usage
        ;;
esac
```

---

## 占位符对照表

| 占位符 | 填什么 | 谁来填 |
|---|---|---|
| `{{JAR_NAME}}` | Jar 包名，和部署上去的文件名一致（如 `industry-0.0.1-SNAPSHOT.jar`） | **自动填**，取当前应用的 Jar 名 |
| `{{REMOTE_DIR}}` | 远端部署目录（如 `/home/wuyuan/server/shuangdi-imaster`） | **自动填**，取当前应用的远端部署目录 |
| `{{PORT}}` | 服务端口（如 `9500`） | **要自己填** |
| `{{ACTIVE_PROFILE}}` | 启动环境，Spring profile（如 `uat`） | **要自己填** |
| `{{OOM_NAME}}` | OOM dump 文件名前缀（如 `industry`） | **要自己填** |

自动填的两项来自当前选中的应用；标「要自己填」的三项工具不知道，只能你补。
补完再存成 `.sh` 传到远端部署目录。

---

## 几个容易踩的坑

- **`source /etc/profile` 要在 shebang 后面**。写在第一行的话 shebang 就被当成注释了，
  直接 `./xxx.sh` 执行会用默认 shell（可能是 `sh` 而不是 `bash`），
  里面用 `[[ ]]`、数组这些 bash 语法就会炸。
  用 `sh xxx.sh` 调的话没这个问题，但 `source /etc/profile` 这行照样要留着 —— 它负责把 JDK 加进 PATH。
- **`--spring.profiles.active` 是两个减号**。写成四个减号（`----spring...`）有的 Spring 版本能容错，有的不能，
  自己写就按标准来。
- **输出重定向到 `nohup.out`**。工具的启动探活默认就读部署目录里最近修改的 `nohup.out` / `*.log`，
  起了日志它才能读出「应用自报的启动耗时」，起不来时也能把远端日志打进部署日志。
- **脚本要支持 `restart`**。工具默认传的参数就是 `restart`（`stop` 然后 `start`）。
- **别忘了 `chmod +x xxx.sh`**。虽然工具是用 `sh xxx.sh` 调的，不加也能跑，但加上更保险。
