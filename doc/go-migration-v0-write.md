# 存量 v0 库写入迁移

对应[迁移计划](go-migration-plan.md)阶段 5、6。保留现有库版本、对象存储归属和提交历史，新建库继续用 v1。

## 实施顺序

1. 对照 [C 索引](../common/fs-mgr.c)、[CDC](../common/cdc/cdc.c) 和 [Rabin](../common/cdc/rabin-checksum.c)，用 Go 实现 48 字节滚动窗口，最小、目标、最大块长为 6、8、10 MiB。先分块，再逐块加密和计算 SHA-1。v1 保留可配置的固定块长。
2. 在 `fsmgr` 复用离线修复的 v0 目录编码，增加文件编码。文件 ID 取块摘要串的 SHA-1，目录 ID 按名称降序计算，空文件和空目录沿用全零 ID。
3. 接入 RPC 导入与覆盖、HTTP 上传与按块更新。复制和移动按目标库格式落盘，合并递归保留库版本。先写块和 FS 对象，再沿用现有提交与分支条件更新。
4. 在隔离 SQLite 副本演练 C 写入 → Go 读写 → C 读写。核对块边界、块 ID、文件和目录原始字节、提交版本、历史和下载内容。保留失败时 head 不变的回归。

## 格式与写入约束

- [分块](../fileserver/internal/chunking/chunking.go)只缓存一个最大块。C 每次更新指纹都截为 32 位。窗口移出字节的贡献用多项式 `0xbfe6b8a5bf378d83` 预计算，低 23 位等于 `0x13` 时切块。客户端已提交的块列表按原顺序使用，允许重复块。跨版本复制保留原块边界，按目标库版本重编码 FS 对象。
- [对象编码](../fileserver/fsmgr/legacy.go)中，文件头是大端类型和 64 位大小，后接每块 20 字节的原始摘要。目录条目用大端 mode、40 字节十六进制对象 ID、大端名称字节数和名称。计算目录 ID 时，依次输入 ID、名称和小端 mode。v0 新目录用 `S_IFDIR`。
- v0 目录条目没有大小、修改人和时间。RPC 覆盖按原文件对象计算配额增量。容量统计从文件对象重算，按块提交成功后也要调度刷新。冲突命名沿保留相同路径和对象的父提交查找修改人和时间。若同秒重写导致提交 ID 相同而父提交不同，递增时间重新计算 ID，保留原历史。

## 验收命令

在服务端根目录执行。已有同时支持 SQLite 和 MySQL 的 `seafile-mysql-compat:fa46d4c` 时，直接运行下面的测试。单独构建 SQLite 基线时，使用独立标签，避免覆盖 MySQL 验收镜像。

```sh
export SEAFILE_V0_C_IMAGE=seafile-sqlite-compat:fa46d4c
rtk docker build --target baseline -t "$SEAFILE_V0_C_IMAGE" \
  -f "$SEAFILE_COMPAT_TESTS/ci/SQLiteFileserver.Dockerfile" "$SEAFILE_COMPAT_TESTS/ci"
```

```sh
rtk go -C fileserver test ./fsmgr ./commitmgr ./internal/... .
rtk env CGO_ENABLED=0 GOOS=linux go -C fileserver build ./cmd/...
rtk uv run --no-project ci/test-go-v0.py
```

[回放脚本](../ci/test-go-v0.py)使用兼容仓库 `ed0c44cd0496a7a2ef18b56319c6fb54f881660e` 中的 SQLite 基线，C 版本为 `fa46d4c43a9a23ff2f70acf92c14e6cb28955664`。容器禁用外部网络，数据和配置均在临时目录内。参照兼容仓库的 v8 构造空根和初始提交，后续目录和种子文件由真实 C 服务写入。

## 对拍结果与检查点

v0 目录 ID 不含修改时间，C 提交 ID 不含父提交。同秒写入相同内容时，两个合并可能有相同的 ID 和不同的第二父提交。Go 核心使用同目录临时文件和硬链接原子发布提交，本地对象存储须支持该操作。ID 已存在时，v0 对比两个父提交，历史相同则复用，否则递增提交时间再计算 ID。用 `go -C fileserver test -race -count=20 -run '^TestConcurrentLegacyMergeParents$' ./commitmgr` 验证多实例并发写和重试。

固定块配置设为 1 MiB。对 26 MiB 加 17 字节的 SHAKE-256 输入，C、Go RPC 和 Go HTTP 在三个独立库写得相同的块、文件及目录字节。

| 检查点 | C 与 Go 一致的值 |
| --- | --- |
| 块长，单位为字节 | `7984875`、`10485760`、`8792358` |
| `payload.bin` 文件 ID | `bb4e2f9423a5fd559cdd02a99279557211d804a1` |
| 同时存在种子文件的根 ID | `b42de80fe8f80df38dc53c552424e3196b6e298b` |
| 相对路径上传至 `/docs/new/sub` 后的根 ID | `c6175a5bf53d9a177e0393eb81b6a504528f27a4` |

回放还检查 v0 → v1 → v0 递归目录复制、同库复制、`/upload-blks-api` 和 `/update-blks-api` 的重复块、双父提交合并、SQLite 事务回滚和重试。每次按块提交都单独检查 `RepoSize.head_id` 与 `Branch.commit_id`、库大小和文件数。最后切回 C，读取原 head 和当前目录，逐字节核对下载，再写入空文件。目录 mode 和按块更新统计的差异记录在[回放经验](../.aew/lessons/0004-v0-directory-mode.md)。

加密后块摘要、同名冲突的历史回溯和跨版本移动由 Go 测试覆盖。上述 C 回放使用普通 SQLite 库。冻结 v1 数据按[测试规范](../.aew/standards/testing.md)另行校验。
