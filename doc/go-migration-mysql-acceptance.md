# MySQL 真实消费者与切换验收

在独立 Linux 容器内复用同一 MySQL 8.4 实例和本地对象存储，运行真实 Seahub、SeafDAV、两台桌面客户端进程与 C、Go 服务端。沿用 [MySQL 迁移计划](go-migration-mysql.md) 的退出条件。

1. 固定运行时依赖及消费者版本。只用合成账号和实例，数据库、端口、对象、进程、缓存与宿主机隔离。
2. 先让 C 版本写入，切换 Go 后验证 Seahub 文件访问、WebDAV 读写及双客户端同步，检查旧数据、历史和权限。排空队列，停服后由 C 再接管。
3. 单独运行同机性能对比，冻结工作量，记录延迟、吞吐与内存。保留实际测量结果和未验项。两条开发线合入后在同一提交上复跑联合回归。

## 复现

需要 Docker BuildKit、Go、Git、OpenSSL、shasum 和 [兼容仓库](https://github.com/llwsb001/seafile-compat-tests) 的完整检出。使用 [版本锁](../ci/mysql-runtime/runtime.lock) 对应的兼容提交 `ed0c44cd`、C 核心 `fa46d4c4`、Seahub fork `8f2810f7`、SeafDAV `1d29df54`、seafobj `65b5bd58` 和桌面客户端 `5826a133`。兼容脚本从锁定提交导出，不读取未提交文件。

```sh
export SEAFILE_COMPAT_TESTS=/path/to/seafile-compat-tests
bash ci/mysql-runtime/build.sh
bash ci/test-go-mysql.sh handoff
for mode in bench-c bench-go bench-go bench-c; do
    bash ci/test-go-mysql.sh "$mode" || break
done
```

构建脚本核对兼容仓库的依赖清单与构建脚本，默认复用本机 `seafile-mysql-compat:fa46d4c`，不存在时构建带 MySQL 支持的 C 基线。可用 `SEAFILE_MYSQL_C_IMAGE` 指定同版本基线，`SEAFILE_MYSQL_CONSUMER_IMAGE` 指定生成和使用的消费者镜像。首次构建需联网。测试不映射主机端口或目录，使用 MySQL 的隔离网络运行 Redis、通知、Seahub、SeafDAV 和两个桌面进程，结束时清理实例。

## 同机对照

按 C、Go、Go、C 顺序分别启动独立的 MySQL 8.4 和消费者实例。每次预热一轮，再记录五轮。每轮通过 Seahub 获取链接，上传、下载并校验一个新的 24 MiB 文件，传输计时不含签发链接。两个桌面进程分别写入 32 个 4 KiB 文件，计时直到两端目录与预期内容一致。核对统计后记录 C 进程或 Go controller、核心及 HTTP 进程的 RSS 之和。

沿用 [SQLite 首次对照](go-migration-sqlite-first-go.md) 中相同指标的偏差作排查参考。Go 的上传、下载、同步延迟 p95 不超过 C 的 1.25 倍，传输吞吐 p50 至少为 C 的 80%，RSS p95 不超过 C 的 1.5 倍。每端合并十次原始观测，p50 取中位数，p95 取最近秩。短测不替代正式发行的持续负载验收和峰值内存采样。

## 2026-12-12 实测

Go 服务端 `bcb436f3`，OrbStack Linux arm64，12 个逻辑 CPU，11.73 GiB 内存。MySQL 8.4.13、Redis 6.0.16，回环网络和本地存储。见[四次独立运行的原始观测](go-migration-mysql-samples.json)。吞吐按 HTTP 传输计时，不包含客户端等待和磁盘持久化后的二次校验。

| 指标 | C | Go | Go / C |
| --- | ---: | ---: | ---: |
| 上传 p95，ms | 87.26 | 119.77 | 1.37 |
| 下载 p95，ms | 11.37 | 9.14 | 0.80 |
| 上传吞吐 p50，MiB/s | 386.12 | 297.89 | 0.77 |
| 下载吞吐 p50，MiB/s | 3355.87 | 5068.81 | 1.51 |
| 双端同步 p50，ms | 2866.61 | 2885.85 | 1.01 |
| 双端同步 p95，ms | 2897.98 | 3811.30 | 1.32 |
| 服务端进程合计 RSS p95，MiB | 48.6 | 110.5 | 2.27 |

功能回放通过。C 建库、分享和上传后，Go 核对历史与文件，完成 Web 上传、WebDAV 新建与覆盖、双客户端克隆及双向增量、虚拟库回写和移入回收站。等统计与 head 一致、写队列排空并停服，再用 C 读取五个文件、核对历史和权限、恢复回收站库、读取虚拟库和原库并继续上传。回放中 controller 对 SeafDAV 用过 6 秒超时后的强制停止，切换脚本等到 controller 结束且旧 RPC 与 HTTP 都已离线。

下载的两项指标符合参考范围。上传延迟和吞吐、双端同步 p95、RSS 超出参考范围。每端只有十次计时，p95 落在最大观测值。后续需在目标机器上复测持续负载并排查这些差异，当前保留原部署默认值。
