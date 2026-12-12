# 验收

在当前工作树根目录按改动选测。全量命令见 [CI](../../.github/workflows/ci.yml) 和 [lint](../../.github/workflows/golangci-lint.yml)。

| 改动 | 验证 |
| --- | --- |
| Go 核心、维护、HTTP | `rtk go -C fileserver test ./internal/... .` |
| 通知 | `rtk go -C notification-server test ./...` |
| MySQL | `rtk bash ci/test-go-mysql.sh`。改 SQL 加测 `SEAFILE_MYSQL_LEGACY_COLLATION=1`，接管测试设置 `SEAFILE_MYSQL_C_IMAGE` |
| C 基线 | [SQLite](../../baseline/BUILD_NOTES.md) · [MySQL](../../ci/run.py) |
| 文档 | `rtk git diff --check`，核对链接和命令 |

**冻结样本**　将 `SEAFILE_COMPAT_TESTS` 指向兼容仓库的 `main` 检出目录（含 [PR #1](https://github.com/llwsb001/seafile-compat-tests/pull/1)），备好 `fixtures/v1/storage.tar`。

```sh
rtk make -C "$SEAFILE_COMPAT_TESTS" verify-fixtures test-data IMPL=go SEAFILE_SERVER_DIR="$PWD"
```

v1 归档与数据库 SHA-256 匹配，8 个块、78 个 FS 对象、27 个 commit 零差异，且 `TestReadFixturesV1` 通过。缺样本或跳过用例记为未验证。

**数据与权限**　C 集成测试仅用隔离环境。[run.py](../../ci/run.py) 清理 `/tmp/seafile-tests`，[serverctl.py](../../ci/serverctl.py) 重建 MySQL 测试库 `ccnet` 和 `seafile`。写入、GC 和 `fsck --repair` 各用独立数据副本。凭据从环境注入，报告脱敏。

写入核对落库与回滚。RPC、HTTP、同步以实际调用为准。差异记录基线、样本版本、操作和结果。
