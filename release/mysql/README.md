# Linux 上使用 Go 核心和 MySQL

适用范围为单机、本地对象存储、同一 MySQL 8.4 实例上的两个 InnoDB 库。使用仓库现有的 [ccnet](../../scripts/sql/mysql/ccnet.sql) 和 [seafile](../../scripts/sql/mysql/seafile.sql) 表结构。已有部署先用一致快照的副本演练，保留原版二进制、配置和完整备份。

## 构建与配置

从仓库根目录执行以下命令，按 Linux 主机选择 `amd64` 或 `arm64`。脚本以 `CGO_ENABLED=0` 构建 controller、核心、文件服务、通知服务、fsck、GC 和可选的 [`seaf-fuse` 只读挂载](../../doc/go-migration-fuse.md)。输出目录应独立于现有安装。

```sh
GOARCH=amd64 bash release/mysql/build.sh /srv/seafile/go-version/seafile/bin
```

在 `/srv/seafile/conf/seafile.conf` 中设置以下选项，保留原有业务配置。

```ini
[database]
type = mysql
connection_charset = utf8mb4

[fileserver]
use_go_fileserver = true
host = 127.0.0.1
port = 8082
```

Go 文件服务按目录缓存的实际容量预算每 2 KiB 分配一个访问频率计数器。上述配置默认使用 524288 个计数器，计数表和布隆过滤器合计约 2 MiB。大库如需恢复原先的计数规模，可在 `[fileserver]` 设置 `fs_cache_counters = 10000000` 并重启。有效范围为 1024 到 10000000，超出范围或格式错误时记录警告并自动计算。此项不改变 `fs_cache_limit` 控制的对象容量。

通过服务管理器注入 `JWT_PRIVATE_KEY`、`SEAFILE_MYSQL_DB_HOST`、`SEAFILE_MYSQL_DB_USER` 和 `SEAFILE_MYSQL_DB_PASSWORD`。可用 `SEAFILE_MYSQL_DB_PORT`、`SEAFILE_MYSQL_DB_CCNET_DB_NAME`、`SEAFILE_MYSQL_DB_SEAFILE_DB_NAME` 覆盖端口和库名，默认值分别为 3306、`ccnet_db`、`seafile_db`。环境变量优先于配置文件。数据库名允许 1 至 64 个 ASCII 字母、数字、下划线、连字符和美元符。核心和文件服务使用 MySQL TLS 时，在 `[database]` 下设置 `use_ssl = true` 和 `ca_path` 指向可信 CA 文件。

同一个应用账号需要两个库的 SELECT、INSERT、UPDATE、DELETE 权限。首次启动会在 seafile 库中创建后台任务表。也可由管理员预建，应用账号随后无需 CREATE。

```sql
CREATE TABLE IF NOT EXISTS GoFileWriteQueue (
    repo_id CHAR(36) PRIMARY KEY,
    head_id CHAR(40) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci;
```

## 预检、启动与回退

先停旧服务，确认数据目录及其 `tmpfiles` 子目录、ccnet 目录、配置目录存在。用运行服务的账号执行。预检只读，检查连接和基础表。启动后 controller 会设置 `SEAFILE_GO_CORE=true` 并拉起 Go 核心和文件服务。通知服务按原部署单独启停。独立启动的 MySQL fileserver 默认沿用 C 核心协议。

```sh
cd /srv/seafile
bin=$PWD/go-version/seafile/bin
"$bin/seafile-controller" -t -F conf -c ccnet -d seafile-data
"$bin/seafile-controller" -f -F conf -c ccnet -d seafile-data
```

RPC socket 位于 `go-version/runtime/seafile.sock`，仅授权本机可信服务访问。回退前先停入口写入，等待 `SELECT COUNT(*) FROM GoFileWriteQueue` 返回 0，确认库统计与文件一致，停止 Go 服务后再启动原版 C 服务。避免并行写同一份数据。

fsck 和 GC 只支持停服后执行。Go 服务和维护命令在本机数据目录上互斥，该锁不覆盖旧 C 进程和其他主机。先检查和预演，确认候选对象后再决定是否实际清理。

```sh
"$bin/seaf-fsck" -F conf -c ccnet -d seafile-data
"$bin/seafserv-gc" -D -F conf -c ccnet -d seafile-data
```

## 验证

完整的 [真实消费者验收](../../doc/go-migration-mysql-acceptance.md) 另需兼容仓库和 C 基线。构建测试镜像后，运行 `bash ci/test-go-mysql.sh handoff` 验证 C → Go → C，分别用 `bench-c` 和 `bench-go` 测量同机负载。

在仓库根目录运行 `bash ci/test-go-mysql.sh`。脚本在隔离的 MySQL 8.4 容器中加载仓库 SQL，运行 Linux 二进制和集成测试，无需本机 MySQL，也不会映射数据库端口。

若已有与 [兼容仓库版本锁](https://github.com/llwsb001/seafile-compat-tests/blob/main/ci/sqlite-fileserver.lock) 一致、带 MySQL 支持的 Linux C 基线镜像，可设置 `SEAFILE_MYSQL_C_IMAGE` 后执行同一命令。镜像需要提供 `/opt/seafile/bin/seaf-server` 和运行依赖。脚本将依次启动 C、Go、C，复用隔离实例内的库和对象目录。发布前的其他验收项见[迁移计划](../../doc/go-migration-mysql.md)。
