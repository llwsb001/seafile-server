# Git

- 按用户指定的路径和范围修改，保留已有改动。未指定开发方式时，先问用分支还是 worktree。
- 分支用 `codex/<name>`。选 worktree 时，用 `git worktree add` 在 `~/.codex/worktrees/<name>/seafile-server` 创建。相邻仓库按主工作树定位。
- 提交标题用 `type(scope): 摘要`，范围可省略。按验收目标拆分 PR，注明依赖，依次合入 `llwsb001/seafile-server` 的 `master`。
- 实现者开 Draft PR，写明范围、验证命令、结果和未验项。验证、自查通过后转为 **Ready for review**，实现交付至此结束。
- 由其他人或独立 Agent 审查，修复后复审。禁止自审自合。
- 用户要求自动合并时，独立 Agent 确认目标分支正确、最新提交已审、必需检查通过且符合分支保护，再合并并核实结果。
