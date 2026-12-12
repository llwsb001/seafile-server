# 编码与构建

- 用 `rg` 搜内容，`fd` 找文件。迁移前更新 [doc/](../../doc/) 下的计划。协议、命令或验收条件变化时同步更新说明。
- Go 服务和维护命令在 `fileserver/cmd/`，共用实现在 `fileserver/internal/`。
- Go 用 `gofmt`，分模块检查。见 [fileserver](../../fileserver/.golangci.yml)、[notification-server](../../notification-server/.golangci.yml)。
- Linux 构建检查用 `rtk env CGO_ENABLED=0 GOOS=linux go -C fileserver build ./cmd/...`。交付见 [SQLite](../../release/sqlite/README.md)、[MySQL](../../release/mysql/README.md)。
- C 沿用所在模块风格，按 [Autotools 配置](../../configure.ac)构建。

Agent 将问题记入 `.aew/lessons/NNNN-简要标题.md`，从 `0001` 递增，写清现象、证据、原因、处理。[经验索引](../lessons/index.md)仅由人工整理。
