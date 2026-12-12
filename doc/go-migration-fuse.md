# Go 只读挂载计划

阶段 7 在 Linux 交付可选命令 `seaf-fuse`，SQLite 和 MySQL 共用本地对象存储。保留 [C 实现](../fuse/) 供对照，主服务不依赖挂载。

1. 复用 Go 服务的数据库、用户和对象读取逻辑。按 `/用户/库 UUID_库名/库内路径` 映射目录。按 [C 用户管理器](../common/user-mgr.c) 的规则列出 `EmailUser` 中的账号，排除群组伪账号和仅存在于 `LDAPUsers` 的记录。应用排除名单，隐藏虚拟库与加密库。直接查找也检查归属和可见性。
2. 实现属性、列目录、只读打开和按偏移读取。验证多块、空文件、EOF、缺块及非法写入，保证已打开的文件读取同一版本。
3. 将命令接入 Linux 发行构建。在隔离环境实挂载，检查目录、文件内容、写入拒绝和卸载。分别验证两种数据库，核对冻结样本，记录未验证项。

## 挂载与卸载

[SQLite](../release/sqlite/README.md) 和 [MySQL](../release/mysql/README.md) 构建都包含 `seaf-fuse`。也可单独构建。以下命令在 Linux 上运行，挂载目录须为空。

```sh
CGO_ENABLED=0 go -C fileserver build -o "$PWD/seaf-fuse" ./cmd/seaffuse
mkdir -p /mnt/seafile
./seaf-fuse -F /srv/seafile/conf -c /srv/seafile/ccnet -d /srv/seafile/seafile-data /mnt/seafile
ls /mnt/seafile
fusermount3 -u /mnt/seafile
```

需要内核 FUSE 和 `/dev/fuse`。普通用户需安装 `fusermount3` 或 `fusermount`。root 直接挂载，使用 `umount` 卸载。默认等挂载成功后转入后台，日志在数据目录的 `seaf-fuse.log`。加 `-f -l -` 前台运行并输出到标准错误，收到 SIGINT 或 SIGTERM 时尝试卸载。离线维护前先卸载。

数据库设置沿用服务端的 `seafile.conf` 和 MySQL 环境变量。SQLite 从 `-c` 指定的 ccnet 目录读取身份库。下例从挂载视图中排除两个账号。

```ini
[fuse]
excluded_users = first@example.test, second@example.test
```

挂载者可读所有未排除账号的普通库。库名中的 `/` 替换为 `_`。只认列出的完整库目录名。默认仅挂载者可访问，`-o allow_other` 会把同一视图开放给其他本机用户。支持的其余选项为 `ro`、`default_permissions`、`noexec`、`nosuid` 和 `nodev`。写入选项会被拒绝。

## 验收

```sh
go -C fileserver test -race ./internal/seaffuse
SEAFILE_TEST_FUSE=1 bash ci/test-go-mysql.sh
SEAFILE_TEST_FUSE=1 SEAFILE_MYSQL_LEGACY_COLLATION=1 bash ci/test-go-mysql.sh
```

单测用独立 SQLite 库和真实对象覆盖可见性、属性、变长块并发读取、缺块和打开后的版本一致性。MySQL 脚本仅在显式开启挂载测试时为独立测试容器添加 `/dev/fuse` 和 `SYS_ADMIN`。同时指定 `SEAFILE_MYSQL_C_IMAGE` 可核对 C 写入的文件。

SQLite 实挂载使用兼容仓库的 v2 `permissions` 副本。按其 `fixtures/v2/README.md` 准备后，将副本根目录、`ccnet/` 和 `data/` 分别传给 `-F`、`-c` 和 `-d`。核对 `owner@example.test` 的 7 个普通库、`origin/docs/near/deep`、虚拟库不可见、写入失败和卸载。v1 全量对象校验另按[测试规范](../.aew/standards/testing.md)执行。
