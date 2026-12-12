# Seafile Server

交流和书写优先中文。Python 使用 `uv`，TypeScript 使用 `bun`。

- 兼容验收。涉及 C → Go、对象格式、SQLite 或协议等价时，查阅相邻仓库 `../seafile-compat-tests/`。其中的 `fixtures/v1`、`versions.lock` 和 `results/baseline-report.md` 分别记录冻结样本、C 基线版本和历史验证结果。验收工作按 [迁移计划](doc/go-migration-plan.md) 和 [测试说明](.aew/standards/testing.md) 执行。
- Seahub。涉及 Seahub 页面、API 或调用方行为时，查阅相邻仓库 `../seahub/`。Seahub 修复在独立维护的 fork 提 PR，目标分支为 `master`。锁定消费者的兼容回放仍按兼容仓库的版本锁执行。 [llwsb001/seahub](https://github.com/llwsb001/seahub)
- 开始任务先读[经验索引](.aew/lessons/index.md)。
- 实现与验证见[编码规范](.aew/standards/coding.md)和[测试规范](.aew/standards/testing.md)。
- 分支、worktree 和 PR 交付见 [Git 规范](.aew/standards/git.md)。
