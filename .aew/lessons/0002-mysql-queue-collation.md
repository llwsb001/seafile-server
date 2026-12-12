# MySQL 写入队列无法排空

- **现象**　查询待处理任务报 `ERROR 1267 Illegal mix of collations`。
- **证据**　旧 `Branch` 使用 `utf8mb4_0900_ai_ci`，新队列表使用 `utf8mb4_general_ci`。
- **原因**　关联 `repo_id` 时两列排序规则冲突。
- **处理**　`3686ae0` 改按 UUID 字节比较，两种排序规则均通过重启恢复测试。
