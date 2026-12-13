# Seafile Server 架构与从零验收

**第一次验收，先跑第 1 节。** 跟着 `roundtrip.txt` 看 Go 服务端如何签发令牌、接收上传、保存版本，再把文件下载回来。准备切换部署时，还要用 C 接回同一份数据，确认能继续读写。

本文按 [`7338a9e` 到 `ccf77dc`](https://github.com/llwsb001/seafile-server/compare/7338a9e...ccf77dc) 的合入记录整理，重点是 #130–#134。验收其他提交时，以实际 SHA 和运行日志为准。

| 想确认什么 | 从哪里开始 | 能拿到的证据 |
| --- | --- | --- |
| 刚检出代码，服务能用吗 | [1. 跑通一次上传和下载](#first-run) | RPC 发令牌、HTTP 上传下载、重启后读回 |
| 这次跑的是 C 还是 Go，谁直连数据库 | [2. 认清进程](#architecture) · [3. 跟踪写入](#write-path) | 启动组合、数据归属、两条写入路径 |
| 最近五个 PR 改了什么 | [4. 逐项回归](#regression) | 正常结果、故障回滚、对应测试 |
| 老数据能读吗，切回 C 还能写吗 | [5. SQLite 兼容](#sqlite) · [6. MySQL 接管](#mysql) | 冻结对象、锁定版本回放、双向接管 |
| 能否切换实际部署 | [7. 人工验收与签收](#sign-off) | 真实消费者、数据一致性、回退记录 |

<a id="first-run"></a>
## 1. 跑通一次上传和下载

新环境准备 Git、Bash、Go、OpenSSL、Docker。[CI](../.github/workflows/ci.yml) 使用 Go 1.24.13。Docker 需运行 Linux amd64 或 arm64 容器。首次运行会下载 Go 模块和 `mysql:8.4`。已有检出直接进入仓库根目录，跳过克隆。

```bash
git clone --branch master https://github.com/llwsb001/seafile-server.git
cd seafile-server
```

后面的命令默认在同一个 Bash 会话、仓库根目录执行。先记下版本和临时日志目录。没有 Docker 时跳过最后两行，先跑 [Go 包测试](#go-tests)。

```bash
set -o pipefail
SERVER_SHA=$(git rev-parse HEAD)
OUT=$(mktemp -d)
printf '版本 %s\n日志 %s\n' "$SERVER_SHA" "$OUT"
git status --short
git log --first-parent --oneline 7338a9e..HEAD
go version
docker info --format '{{.OSType}}/{{.Architecture}}'
bash ci/test-go-mysql.sh 2>&1 | tee "$OUT/mysql.log"
```

**通过标准**　命令退出码为 0，日志末尾有 `--- PASS: TestMySQLInstallation` 和 `PASS`。直接跑 `go -C fileserver test ./integration` 会因缺少集成环境而跳过。若修改过源码，另存 `git diff HEAD` 和新增文件，单独记录工作区结果。

[脚本](../ci/test-go-mysql.sh) 构建 [六个 Linux 程序](../release/mysql/build.sh)，在隔离容器中建临时库 `seafile-db` 和 `ccnet`，随机生成凭据。它不使用宿主机 MySQL，不映射端口，退出即清理容器。**同一工作区按顺序跑**，脚本共用 `.cache/mysql-test/`。

打开 [TestMySQLInstallation](../fileserver/integration/mysql_test.go)，按下面的顺序对照断言。每一行都能在这个测试里找到，日志只打印部分过程。

| 阶段 | 实际动作 | 通过标准 |
| --- | --- | --- |
| 启动前 | `seafile-controller -t`，再故意把身份库配置成 `seafile-db` | 正确配置通过，错误配置失败，预检没有创建 `GoFileWriteQueue` |
| 启动后 | 单独探测通知服务，启动 controller，调用 Searpc 和 HTTP | `:8083/ping` 和 `:8082/protocol-version` 均返回 200，`searpc`、`repomgr` 用例实际执行 |
| 写文件 | 核心签发上传令牌，`POST /upload-api/{token}` 写 `roundtrip.txt` | 返回 200。正文是 `MySQL Seafile\n` 重复 4096 次，共 57,344 字节 |
| 读文件 | 按路径取文件 ID，再签发下载令牌，`GET /files/{token}/roundtrip.txt` | 返回 200，下载内容和原始字节完全相同 |
| 虚拟库与重启 | 新建 `/docs/记录.txt`，把 `/docs` 映射为虚拟库。停服后放入待处理任务，再启动 | 虚拟库从 `/记录.txt` 读到文件 ID。重启后队列排空，源库文件仍可查 |
| 离线维护 | 在线尝试 GC 预演，停服后在本次临时数据中放入孤立块，执行 fsck、GC 预演和清理 | 在线拒绝维护。预演保留孤立块，实际 GC 清掉孤立块，再次 fsck 通过 |

日志里的 `seafile-db.EmailUser` 不存在和 `cannot lock /instance/seafile-data` 分别来自错误配置、在线维护两项故障测试。只有出现在对应步骤且整项通过时才符合预期。普通启动出现同样信息，应检查库名或占用数据目录的进程。

<a id="architecture"></a>
## 2. 认清进程

![Seafile Server 进程图。Seahub 调用核心并直接操作数据库，客户端直连文件服务，核心与文件服务共享元数据和对象。](server-architecture.svg)

### 同名 controller 可以启动不同组合

先看 `seafile-controller` 的可执行文件来自哪个版本目录，再查 `conf/seafile.conf` 的 `[database] type`、`[fileserver] use_go_fileserver` 和实际子进程。下表按配置启动，假定外部没有强制设置 `ENABLE_GO_FILESERVER`。图中核心和 HTTP 是两个职责，C 内置 HTTP 时都在同一进程里。

| controller 实现 | 数据库 | `use_go_fileserver` | 核心进程 | 文件 HTTP |
| --- | --- | --- | --- | --- |
| C 或 Go，目录中有 C 程序 | SQLite / MySQL | `false` | `seaf-server`（C） | C 内置 |
| C | SQLite | `true` | `seaf-server-go` | Go `fileserver` |
| C | MySQL | `true` | `seaf-server`（C） | Go `fileserver` |
| Go | SQLite / MySQL | `true` | `seaf-server-go` | Go `fileserver` |

**最容易看错的是 MySQL。** 单看 `fileserver` 进程、`seaf-server.pid` 或 8082 都无法判断核心实现。Go controller 选用 Go 核心时给子进程设置 `SEAFILE_GO_CORE=true`。单独启动 MySQL fileserver 默认按 C 核心协议工作。Go 发行包不含旧版 C 程序，回退要保留原安装目录。

对照 [C 选择逻辑](../controller/seafile-controller.c) 的 `should_start_go_fileserver`、[Go 配置](../fileserver/cmd/seafilecontroller/config.go)、[Go 子进程管理](../fileserver/cmd/seafilecontroller/supervisor.go) 和 [UsesGoCore](../fileserver/option/option.go)。Go controller 等核心 RPC 就绪再拉起文件服务，按配置启动 SeafDAV。Seahub 和通知服务独立启停。

### 一次 Web 下载经过谁

1. **Seahub** 处理登录和 Web API，经 [Python seaserv](../python/seaserv/service.py) 连接版本目录下的 `runtime/seafile.sock`，向核心申请下载令牌。核心入口分别在 [C](../server/seaf-server.c) 和 [Go](../fileserver/cmd/seafserver/main.go)。
2. **浏览器** 拿到链接后访问文件 HTTP，默认 8082。对照 [C HTTP](../server/http-server.c)、[Go 路由](../fileserver/fileserver.go) 和 [Go 文件处理](../fileserver/fileop.go)。独立 Go 文件服务通过 Searpc 查令牌、取解密密钥，也直接访问 SQL 和文件对象。部分访问检查会回调 Seahub 的 `check-access` 或 `check-share-link-access`。
3. **同步客户端** 走 [同步接口](../fileserver/sync_api.go)。启用通知时，服务端向 [notification-server](../notification-server/server.go) 发送 `POST /events`，通知服务经 WebSocket 推送给客户端。它会读 [GroupUser](../notification-server/event.go) 解析群组成员。`/ping` 成功只证明服务可达。

### Seahub 直接操作哪些数据库

| 数据 | 访问方式 | 验收时查哪里 |
| --- | --- | --- |
| Seahub 自有数据，如分享链接、评论 | Django ORM 读写 [FileShare](https://github.com/llwsb001/seahub/blob/8f2810f7667d99a44ff1efc08dafee6d8eb79b55/seahub/share/models.py#L364)、[FileComment](https://github.com/llwsb001/seahub/blob/8f2810f7667d99a44ff1efc08dafee6d8eb79b55/seahub/base/models.py#L88) | Django 业务库。SQLite 初始化会单建 [seahub.db](../release/sqlite/init.py) |
| 仓库、分享和部门 | MySQL 下部分逻辑直接执行跨库 SQL，包含写入 | [set_repo_owner](https://github.com/llwsb001/seahub/blob/8f2810f7667d99a44ff1efc08dafee6d8eb79b55/seahub/utils/db_api.py#L422) 更新 `RepoOwner` 或 `OrgRepo`，[move_department](https://github.com/llwsb001/seahub/blob/8f2810f7667d99a44ff1efc08dafee6d8eb79b55/seahub/utils/ccnet_db.py#L294) 更新 `Group`、`GroupStructure` |
| 普通用户搜索的目录权限 | Seahub fork 的 [搜索调用](https://github.com/llwsb001/seahub/blob/8f2810f7667d99a44ff1efc08dafee6d8eb79b55/seahub/search/utils.py#L325) 在 SQLite 下[只读打开 seafile.db](https://github.com/llwsb001/seahub/blob/8f2810f7667d99a44ff1efc08dafee6d8eb79b55/seahub/utils/db_api.py#L57) | 核对 `FolderUserPerm`、`FolderGroupPerm` 和实际搜索结果 |

这里的调用方是 `llwsb001/seahub@8f2810f`。兼容仓库锁定的上游 Seahub 是 `62ab79b`，验收记录要写明实际版本。排查“RPC 正常但页面数据不对”时，也要核对 Seahub 连接的实例、库名、目录权限和 SQL 权限。

<a id="write-path"></a>
## 3. 跟踪一次写入

### 同一操作在 C 和 Go 的入口

| 操作 | C | Go |
| --- | --- | --- |
| 签发和查询令牌 | [rpc-service.c](../common/rpc-service.c) → [web-accesstoken-mgr.c](../server/web-accesstoken-mgr.c) | [web_access_tokens.go](../fileserver/internal/seafserver/web_access_tokens.go) |
| `seafile_post_dir` 新建目录 | [rpc-service.c](../common/rpc-service.c) → [repo-op.c](../server/repo-op.c) | [file_write.go](../fileserver/internal/seafserver/file_write.go) |
| 上传 / 下载 | [upload-file.c](../server/upload-file.c) · [access-file.c](../server/access-file.c) | [fileop.go](../fileserver/fileop.go) |
| 校验旧版本并发布分支 | [branch-mgr.c](../common/branch-mgr.c) | [branch_write.go](../fileserver/internal/seafserver/branch_write.go) |
| 恢复已删库 / 清理垃圾库 | [repo-mgr.c](../server/repo-mgr.c) · [gc-core.c](../server/gc/gc-core.c) | [repo_trash_restore.go](../fileserver/internal/seafserver/repo_trash_restore.go) · [gc_deleted.go](../fileserver/internal/maintenance/gc_deleted.go) |

### Go 写入后，如何确认内容已生效

![Go 写入图。RPC 新建目录与 HTTP 上传都要发布分支，只有左侧示例把后台任务和分支一起写入数据库。](go-file-write.svg)

**head** 是资料库当前版本，即 `Branch` 中 `name = 'master'` 的 `commit_id`。顺着它可以从 SQL 找回文件内容。

```text
Branch.commit_id → commit.root_id → 目录 FS → 文件 FS → 按顺序读取 blocks
```

- **数据库**　[SQLite](../scripts/sql/sqlite/) 用 `seafile-data/seafile.db` 保存仓库数据，`ccnet/` 下另有 `PeerMgr/usermgr.db`、`GroupMgr/groupmgr.db`、`OrgMgr/orgmgr.db`、`misc/config.db`。[Go MySQL](../release/mysql/README.md) 使用同一实例的两个 InnoDB 库，部署默认名为 `seafile_db`、`ccnet_db`。连接入口见 [OpenStores](../fileserver/internal/seafserver/stores.go)。
- **对象**　`seafile-data/storage/{commits,fs,blocks}/<库或存储 ID>/<对象 ID 前两位>/<余下 38 位>`。普通库按自身 ID 找。虚拟库有自己的 commit，FS 和 blocks 从 `VirtualRepo.origin_repo` 对应的源库存储读取。见 [Reader](../fileserver/internal/seafserver/reader.go)。
- **发布**　先写对象，再在事务里按旧 head 条件更新 [Branch 与 RepoInfo](../fileserver/internal/seafserver/branch_write.go)。两个请求基于同一旧版本发布不同提交时只能有一个成功。失败后先核对可见分支，磁盘上可能留下未被引用的对象。
- **后台处理**　[RPC 文件写入](../fileserver/internal/seafserver/file_write.go) 同事务更新 [GoFileWriteQueue](../fileserver/internal/seafserver/file_write_queue.go)，每库保留最新任务。[fileserver](../fileserver/rpc_file_writes.go) 合并虚拟库并更新统计，按 `repo_id + head_id` 删除已完成任务。[HTTP 上传](../fileserver/fileop.go) 的 `updateBranch` 走 `PublishBranch`，随后另行调度合并和[统计](../fileserver/size_sched.go)。**队列为空仍要核对内容和统计。**

<a id="regression"></a>
## 4. 逐项回归近期改动

| 改动 | 应当主动验证的失败条件 | 成功或重试后要看到什么 |
| --- | --- | --- |
| [#130 跨库移动](../fileserver/internal/seafserver/file_cross_move_test.go)与[块校验](../fileserver/internal/seafserver/file_transfer_objects_test.go) | 只读目标、重复目标名要拒绝。注入源库分支更新失败，两库 head 都不变。源块或目标已有块损坏要报错 | 去掉故障后重试，两库 head 一起变化，目标文件内容正确 |
| [#131 恢复文件](../fileserver/internal/seafserver/file_restore_test.go)与[合并冲突](../fileserver/merge_test.go) | 父目录已删，恢复时队列写入失败。旧 head、旧任务保留，不能发成功事件 | 重试后先补父目录再恢复文件，事件按顺序出现。文件冲突名用传入文件的修改者和 mtime，目录冲突名用远端作者和合并时间 |
| [#132 C 回收站与 GC](../tests/test_trashed_repos/test_trashed_repos.py) | 删除或恢复中途 SQL 失败，`RepoTrash` 仍有记录，`Repo`、`GarbageRepos` 均无新记录 | 重试成功。另造同时存在回收站和旧垃圾标记的副本，GC 后两条记录和 commit 字节都保留 |
| [#133 SQLite 读竞争](../fileserver/internal/seafserver/sqlite_read_test.go)与[过期清理](../fileserver/internal/seafserver/repo_trash_prune_test.go) | 短锁等待后读到库，超时报 `Repository database is busy`。清理失败应回滚垃圾标记 | 数据库 `expire_days` 覆盖配置文件。删除时间早于或等于截止点才标记回收，晚一秒仍保留 |
| [#134 Go MySQL](../fileserver/integration/mysql_test.go) | 账号重名时库所有者不变，元数据写失败时分支回滚，过期 `GCID` 拒绝发布 | 跨库改名成功、权限正确、重启续跑、旧表排序规则和 C 接管均通过。详见[第 6 节](#mysql) |

<a id="go-tests"></a>
### 4.1 Go 包测试

按 [CI](../.github/workflows/ci.yml) 的包范围执行。`-count=1` 强制重新跑，`-v` 便于核对跳过项。每条命令单独检查退出码。Linux 专属 controller 用例要在 Linux 上跑。

```bash
export CGO_ENABLED=0
go -C fileserver test -count=1 -v ./cmd/... ./internal/... ./option \
  ./blockmgr ./commitmgr ./diff ./fsmgr ./objstore . 2>&1 | tee "$OUT/go.log"
go -C notification-server test -count=1 -v ./... 2>&1 | tee "$OUT/notify.log"
go -C fileserver vet ./...
```

只复查 #130、#131、#133 及分支发布时，缩小到下面这些用例。检查每组都有 `--- PASS`。日志里的 `fixture branch failure`、`restore queue failure` 是主动注入的错误。

```bash
go -C fileserver test -count=1 -v ./internal/seafserver . \
  -run 'Test(CrossLibraryMove|PlaintextTransfer|FileRestoreWithNewParents|SQLiteMerge|SQLiteBranchPublication|GetRepoWaits|SQLiteReadOnlyWaits|PruneExpiredTrash|EmptyTrashRollsBack|RepoTrashExpiry)'
```

`searpc` 和 `repomgr` 的集成用例依赖运行中的服务，由第 1 节脚本执行。`TestReadFixturesV1` 和 `TestEncryptedFixtureV1RPC` 需要第 5 节的样本。看到 `SKIP` 或 `no tests to run`，该项记为**未验证**。

### 4.2 准备兼容仓库

第 4.3、5、6 节会用到 [seafile-compat-tests](https://github.com/llwsb001/seafile-compat-tests)。另需 `uv`、`make`、`sqlite3` 和 `tar`。已有相邻仓库时跳过第一行。确认当前检出包含 `tests/verify_go_read_path.py` 和 `fixtures/v1/storage.tar.sha256`，旧版请另取 `main`。本文核对的兼容仓库提交为 `ed0c44c`。

```bash
git clone --branch main https://github.com/llwsb001/seafile-compat-tests.git ../seafile-compat-tests
COMPAT=$(cd ../seafile-compat-tests && pwd -P)
git -C "$COMPAT" rev-parse HEAD
```

[版本锁](https://github.com/llwsb001/seafile-compat-tests/blob/ed0c44cd0496a7a2ef18b56319c6fb54f881660e/versions.lock) 说明原始 C 基线和消费者版本。[历史报告](https://github.com/llwsb001/seafile-compat-tests/blob/ed0c44cd0496a7a2ef18b56319c6fb54f881660e/results/baseline-report.md) 可用于比对，当前候选要另跑。

### 4.3 用当前 C 源码验 #132

以下命令在 Docker 中构建和测试。已有隔离 Linux 构建环境也可按 [C 构建说明](../baseline/BUILD_NOTES.md) 直接执行。兼容仓库的 `baseline` 镜像提供编译环境，`git archive` 再把**当前提交**放入独立目录，重新编译 C 核心、内置 HTTP 和 GC。首次构建需要访问依赖源。

```bash
docker build --target baseline -t seafile-c-check:local \
  -f "$COMPAT/ci/SQLiteFileserver.Dockerfile" "$COMPAT/ci"
git archive --prefix=seafile-server/ "$SERVER_SHA" |
  docker run --rm -i -w /tmp -e PYTEST_ADDOPTS='-k test_trashed_repos' \
    seafile-c-check:local bash -euc '
      tar -xf -
      cd seafile-server
      ./autogen.sh
      ./configure --prefix="$SEAFILE_PREFIX" --disable-static --disable-fuse
      make -j4
      export SEAFILE_INSTALL_PREFIX="$SEAFILE_PREFIX"
      uv run --no-project --with-requirements ci/requirements.txt python ci/run_sqlite_tests.py
    ' 2>&1 | tee "$OUT/c-sqlite.log"
```

核对 `test_sqlite_trash_mutation_rolls_back` 的三处故障和 `test_gc_preserves_trash_with_legacy_garbage_mark` 都执行并通过。去掉 `-e PYTEST_ADDOPTS='-k test_trashed_repos'` 可跑完整 C SQLite 套件。若要验 [save_obj_contents](../common/obj-backend-fs.c) 的写入、同步、关闭、重命名失败清理，另做文件系统故障注入，核对返回错误、临时文件清理和描述符释放。

[SQLite 入口](../ci/run_sqlite_tests.py) 使用源码树中的 `server/seaf-server`。若还要验 MySQL 下的 C 核心，查 [CI 的 build 作业](../.github/workflows/ci.yml) 和 [ci/run.py](../ci/run.py)。它依次用 Go HTTP、C HTTP 配合同一个 C 核心实现。脚本会清理 `/tmp/seafile-tests`，MySQL 流程还会[重建测试库](../ci/serverctl.py) `ccnet`、`seafile`，只在隔离环境使用。

<a id="sqlite"></a>
## 5. SQLite 兼容验收

### 5.1 先认一份真实的老数据

只需兼容仓库里的数据库，暂时没有对象归档也可以做这步。

```bash
V1="$COMPAT/fixtures/v1"
sqlite3 -readonly -header -column "$V1/db/seafile.db" <<'SQL'
  SELECT i.name, b.repo_id, b.commit_id, v.origin_repo, v.path
  FROM Branch b JOIN RepoInfo i ON i.repo_id = b.repo_id
  LEFT JOIN VirtualRepo v ON v.repo_id = b.repo_id
  WHERE b.name = 'master';
SQL
```

找到 `plain-repo`、`enc-repo` 和 `docs`。`docs` 有独立的 head，`origin_repo` 等于 `plain-repo` 的 ID，`path` 为 `/docs`。`My Library Template` 是系统模板。这里只核对了元数据。

### 5.2 复算对象并用 Go 读回

`storage.tar` 没有提交到 Git。按 [v1 归档说明](https://github.com/llwsb001/seafile-compat-tests/blob/ed0c44cd0496a7a2ef18b56319c6fb54f881660e/fixtures/v1/README.md#取得冻结归档)，从原生成环境的 `~/seafile-fixtures/v1/storage.tar` 或备份取得同一归档，放到 `$V1/storage.tar`。已有完整独立样本时，直接把 `V1` 改为该目录的绝对路径。保留原始 v1，勿重新生成覆盖。

```bash
make -C "$COMPAT" verify-fixtures test-data IMPL=go \
  FIXTURES_DIR="$V1" SEAFILE_SERVER_DIR="$PWD"
```

确认归档和数据库 SHA-256 都匹配，8 个 block、78 个 FS 对象、27 个 commit 共 113 个对象零差异。[TestReadFixturesV1](../fileserver/internal/seafserver/fixtures_test.go) 要实际通过，覆盖 3 个业务库、15 个目录、8 个文件。校验成功后，再在临时目录解包，单独验加密读取。

```bash
DATA=$(mktemp -d)
tar -xf "$V1/storage.tar" -C "$DATA"
SEAFILE_FIXTURES_V1="$V1" SEAFILE_FIXTURES_DATA="$DATA" \
  go -C fileserver test -count=1 -v -run '^TestEncryptedFixtureV1RPC$' .
```

[TestEncryptedFixtureV1RPC](../fileserver/repo_password_rpc_test.go) 要通过密钥 RPC、解密和明文摘要检查。缺归档时 `make verify-fixtures` 应失败，两项读回待补。仍可单独跑下一节。

### 5.3 比较 C 和 Go，再验发行包

以下脚本用完整 `SERVER_SHA` 从远端取源码，只包含已推送的提交。需要 Git、Docker BuildKit 和 `sha256sum`。v7、v8 使用 Linux amd64 容器。发行回放在原生 Linux amd64、arm64 环境分别跑，分别保存结果。

```bash
export SQLITE_CI_GO_REVISION="$SERVER_SHA"
bash "$COMPAT/ci/test-sqlite-fileserver.sh" 2>&1 | tee "$OUT/v7.log"
bash "$COMPAT/ci/test-sqlite-lifecycle.sh" 2>&1 | tee "$OUT/v8.log"
SQLITE_CI_V10=1 SQLITE_CI_REMAINING=1 SQLITE_CI_GO_LOAD=1 \
  bash "$COMPAT/ci/test-sqlite-release.sh" "$OUT/release"
```

| 阶段 | 怎样判定 |
| --- | --- |
| v7 文件服务 | 先看 C 对 C 能否复现，再看 C 对 Go 的上传、下载、同步和权限场景，逐项核对差异 |
| v8 生命周期 | 资料库操作、离线 fsck / GC、controller 和恢复后的接管均通过 |
| 发行包 | `versions.txt` 中的候选、C 基线、架构和归档摘要正确。核对 `acceptance.log` 中的安装、同数据 C → Go → C 与快照恢复，检查 `v10.json`、`remaining.json`、`go-load.json` 的场景结果和负载后重启检查 |

[首个 SQLite Go 版本记录](go-migration-sqlite-first-go.md) 用于查历史基线。持续负载通过、同机 C / Go 性能达标、当前版本真实客户端通过要分开记录。

<a id="mysql"></a>
## 6. MySQL 接管验收

### 6.1 先复查 Go 路径

第 1 节已经跑过默认表结构。再模拟旧 C 表使用 `utf8mb4_0900_ai_ci`，而新队列表使用 `utf8mb4_general_ci`。

```bash
SEAFILE_MYSQL_LEGACY_COLLATION=1 bash ci/test-go-mysql.sh 2>&1 | tee "$OUT/mysql-legacy.log"
```

两轮都要看到 `TestMySQLInstallation` 通过。若只有旧表失败、队列长期不动，且日志报 `Illegal mix of collations`，查 [PendingFileWrites](../fileserver/internal/seafserver/file_write_queue.go) 关联 `Branch` 时的排序规则，再查 [MySQL 连接](../fileserver/internal/dbutil/mysql.go) 和库名。

| 要查的行为 | [集成测试](../fileserver/integration/mysql_test.go) 中的判据 |
| --- | --- |
| 身份和分享 | 未分享时访客无权。群组成员得 `r`，单独分享的访客得 `rw`。改成已有账号失败后 owner 不变，合法改名后同步更新 |
| 路径和配额 | `Report`、`/Report` 的续传偏移为 4，`/report` 为 0。默认额度 `1GB` 的测试请求 `quota-check?delta=1000000000` 预期 HTTP 状态码 `443` |
| 加密库 | 升级密码哈希、删除再恢复后，旧令牌在 `RepoUserToken` 和 `RepoTokenPeerInfo` 中均无残留 |
| 并发与回滚 | `testConcurrentPublish` 中同一旧 head 只有一个发布成功，另一个返回 `ErrSQLiteBranchChanged`。写 `RepoInfo` 失败要回滚 `Branch`，过期上传返回 `ErrGCChanged` |

### 6.2 再让 C 写入和接回

准备同架构、带 MySQL 支持的 Linux C 镜像，含 `/opt/seafile/bin/seaf-server` 和运行库。对照 [C 版本锁](https://github.com/llwsb001/seafile-compat-tests/blob/ed0c44cd0496a7a2ef18b56319c6fb54f881660e/ci/sqlite-fileserver.lock) 核实构建来源，记录镜像 ID。第 4.3 节的 SQLite 构建镜像不保证支持 MySQL。以下镜像名为示例，按本机实际名称替换。

```bash
C_IMAGE=seafile-mysql-compat:fa46d4c
docker image inspect "$C_IMAGE" --format '{{.Id}} {{.Architecture}}'
SEAFILE_MYSQL_C_IMAGE="$C_IMAGE" bash ci/test-go-mysql.sh 2>&1 | tee "$OUT/mysql-handoff.log"
```

按 [legacyRoundtrip](../fileserver/integration/mysql_test.go) 核对同一份库和对象目录上的三段动作。

1. **C 写入**　建库、写 `before.txt`、授予读者 `r`。日志出现 `C wrote before.txt`。
2. **Go 接管**　下载并逐字节比对 C 文件，核对读权限，在原库写 `after.txt`。另建库上传 `roundtrip.txt`，给访客 `rw`。
3. **C 接回**　核对新库文件 ID、访客权限和原库 `after.txt`，再写 `resumed.txt`。日志出现 `C wrote resumed.txt`，最终 `PASS`。

两条 `C wrote` 日志缺一条就不能签收接管。也可以在第 6.1 节命令前同时设置 `SEAFILE_MYSQL_C_IMAGE="$C_IMAGE"`，验证旧排序规则下的接管。

<a id="sign-off"></a>
## 7. 人工验收与签收

### 7.1 在独立实例上实际操作

第 1 节的容器已退出。手工验收另建一套能保留数据的测试实例，使用两名普通用户 A、B。SQLite 从[构建](../release/sqlite/README.md)、[初始化](../release/sqlite/INIT.md)到[启停](../release/sqlite/SERVICE.md)操作。MySQL 按[部署说明](../release/mysql/README.md)准备两个库、配置和凭据，先 `-t` 预检，再 `-f` 前台启动。Seahub、SeafDAV 和桌面客户端按实际部署版本接入，记录各自 SHA 或版本号。

在实例所在主机检查进程与探针。示例使用默认端口，只有启用通知服务才执行最后一行。

```bash
ps -eo pid,ppid,args | grep -E '[s]eafile-controller|[s]eaf-server|[f]ileserver|[n]otification-server'
curl -fsS http://127.0.0.1:8082/protocol-version
curl -fsS http://127.0.0.1:8083/ping
```

Go 文件服务预期返回 `{"version": 2}`。SQLite 的 `seafile-sqlite status` 要看 JSON 里的 `state` 字段，值应为 `running`。`degraded` 也会退出 0。RPC 连不上时先查版本目录、`runtime/seafile.sock` 和日志，再查数据库。

| 勾选 | 操作 | 通过标准 |
| --- | --- | --- |
| [ ] | A 在 Seahub 新建两个资料库，在第一个库建 `docs`，上传中文文件和大文件，下载后比较 `sha256sum` | 摘要相同，文件路径和大小正确。尚未分享时 B 无权访问 |
| [ ] | A 将 `docs` 只读分享给 B，再改为可写，最后撤销。B 逐次试浏览、搜索、下载和修改 | B 在虚拟库根目录看到文件。只读时修改失败，可写时 A 看到更新。撤销后新请求无权，搜索结果不再显示该目录 |
| [ ] | A 把大文件移到第二个库，删除第一个库的 `docs`，从历史恢复中文文件。再删除资料库并从回收站恢复 | 大文件在源库消失，目标库摘要一致。恢复中文文件时补齐父目录，恢复资料库后能再次打开 |
| [ ] | 两台桌面客户端同步同一库，离线改同一文件后重连。用 WebDAV 再新建、改名、下载 | 两端最终目录与内容一致，冲突时保留两个版本。WebDAV 写入能从 Web 和客户端读回 |
| [ ] | 启用通知后让一个客户端在线，从另一端修改同一库的文件 | 目标客户端收到对应仓库的 WebSocket 更新，再拉取到新版本 |
| [ ] | 停写、排空、停服、重启，再从另一端增量同步 | 最新 head、历史、文件摘要、分享权限和统计符合预期 |

### 7.2 查库和回退

停写后在 **Go 实例的 seafile 库**执行以下只读查询。第一条查 RPC 待办，第二条可按本次测试库 ID 过滤。`head_id` 应追上 `commit_id`，再与实际文件数、大小和虚拟库内容比对。

```sql
SELECT repo_id, head_id FROM GoFileWriteQueue;

SELECT b.repo_id, b.commit_id, s.head_id, s.size, f.file_count
FROM Branch b
LEFT JOIN RepoSize s ON s.repo_id = b.repo_id
LEFT JOIN RepoFileCount f ON f.repo_id = b.repo_id
WHERE b.name = 'master';
```

1. **切换前**　关闭 Web、同步、WebDAV 和后台写入入口，让 Go fileserver 继续处理待办。队列无行且统计和内容一致后，停 Go 服务，核对进程已退出，保存数据库、对象、配置的一致快照。SQLite 可按[快照说明](../release/sqlite/SNAPSHOT.md)操作。
2. **离线维护**　停服后先运行 `seaf-fsck` 和 `seafserv-gc -D` 预演。真实 GC、`fsck --repair`、写入演练各用独立副本。Go MySQL 的本机目录锁管不到旧 C 进程和其他主机。
3. **回退演练**　用原 C 安装接管同一测试副本，切回对应 socket，读 Go 写过的文件、历史和授权，再新写一份文件并读回。两套核心不能同时写同一副本。发现数据、权限或同步差异时，保留日志与快照，暂停切换。

### 7.3 复制这张表记录结果

每项写 **通过 / 失败 / 未验证**。记录实际执行的版本、架构、日志和差异。脱敏后保存证据，临时目录中的日志另行归档。

| 验收项 | 结果 | 版本、证据或阻塞原因 |
| --- | --- | --- |
| 候选范围 | | Server SHA、工作区差异、兼容仓库 SHA、C 镜像 ID、架构 |
| Go 包、通知、vet 与 #130 / #131 / #133 | | |
| 当前 C SQLite 与 #132 | | |
| v1 对象、加密读回、v7 / v8、SQLite 发行与接管 | | |
| #134 MySQL 默认表、旧表、C → Go → C | | |
| Seahub、WebDAV、双端同步、通知 | | |
| 离线维护、快照恢复、同机性能 | | |
| 本轮结论 | | 已验证范围、未通过步骤、复现方法、是否具备切换条件 |

发布前对照[迁移计划](go-migration-plan.md)、[MySQL 验收范围](go-migration-mysql.md)和[测试规范](../.aew/standards/testing.md)。只做代码回归时，保留未验证的发布项，避免把单次脚本通过写成整套部署已签收。
