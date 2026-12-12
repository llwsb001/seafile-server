# FUSE 挂载账号范围

- **现象**　初版 Go 挂载多列了群组伪账号和仅存在于 `LDAPUsers` 的账号。
- **证据**　[列目录](../../fuse/readdir.c) 请求 DB 和 LDAPImport，但 [C 用户管理器](../../common/user-mgr.c) 只返回 DB 账号，并过滤 `%@seafile_group`。
- **原因**　迁移时只核对了调用处，遗漏了底层查询的过滤条件。
- **处理**　列目录和直接查找共用 `realAccounts`。[回归测试](../../fileserver/internal/seaffuse/tree_test.go) 同时覆盖旧 LDAP 表存在和缺失的情况。
