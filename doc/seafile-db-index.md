# Seafile 双库速查

按工作区 `72e43c9` 整理。[`ccnet_db`](../scripts/sql/mysql/ccnet.sql) 有 13 张安装表，[`seafile_db`](../scripts/sql/mysql/seafile.sql) 有 46 张安装表。Go 还可以补建 [`GoFileWriteQueue`](../fileserver/internal/seafserver/file_write_queue.go#L17)。两份安装脚本都没有声明外键。

[字段、索引与关联明细](seafile-db-guide.html)　·　[14 组只读 SQL](seafile-read.sql)

## 先记 4 个业务键

| 从哪张表出发 | 字段怎样连 | 关系 |
| --- | --- | --- |
| `EmailUser.email` | `RepoOwner.owner_id`、`SharedRepo.from_email / to_email`、`GroupUser.user_name`、`OrgUser.email` | 账号按字符串对照。系统模板、部门库可有特殊所有者。 |
| `Group.group_id` | `GroupUser.group_id`、`RepoGroup.group_id`、`OrgGroup.group_id` | 人和群组多对多，群组和库也多对多。 |
| `Organization.org_id` | `OrgUser.org_id`、`OrgGroup.org_id`、`OrgRepo.org_id` 和组织共享表 | 组织内共享同时限定组织和目标。 |
| `Repo.repo_id` | `Branch`、`RepoInfo`、`RepoOwner`、`RepoSize`、`VirtualRepo` 等表的 `repo_id` | 主分支再取 `name = 'master'`。别连自增 `id`。 |

## 看一个资料库时，SQL 在哪儿结束？

从 [`get_repo_from_db()`](../server/repo-mgr.c#L742) 的六张表入手。每个非空库 ID 在 Repo 中最多一行。其余表即使允许有多行，也有自己的业务条件。

```text
Repo.repo_id
├── Branch           同库同名分支最多一行，取 master 的 commit_id
├── RepoInfo         至多一行，记录库名、格式版本和状态等摘要
├── RepoSize         至多一行，size 统计到 head_id 所指的提交
├── RepoFileCount    至多一行，文件数与容量一起更新
└── VirtualRepo      至多一行，记录原库、子目录路径、合并基点

Branch.commit_id → Commit.root_id → SeafDir → Seafile → blocks
```

这条 C 查询把 master 条件放在 WHERE。缺少 master 时查不到库，缺少统计时仍能查到。[`load_repo_commit()`](../server/repo-mgr.c#L930) 从对象存储取得提交。[`gen_new_commit()`](../server/repo-op.c#L421) 写新提交后尝试推进分支，容量和文件数另由 [`server/size-sched.c:164`](../server/size-sched.c#L164) 更新。

## 用样本看三种关联

1. **子目录共享**。在 v1 中，`reader@local` 收到 `docs` 的只读共享。`SharedRepo.repo_id` 对应虚拟库 `79e1637e`。查 `VirtualRepo` 得到原库 `855e1df7` 和路径 `/docs`，再按原库 ID 查 `RepoInfo` 才得到 `plain-repo`。虚拟库保留独立的提交链，目录对象与块用原库 ID 取。示例仅展示 ID 前 8 位。见 Q02。
2. **成员与授权**。v2 中 `reader@example.test` 加入 Team。`GroupUser.user_name` 是成员，`RepoGroup.user_name` 是授权者。按 `group_id = 2` 连表后，能看到 `priority` 的群组权限 `rw`。该账号同时收到个人授权 `r`。按 [`server/repo-perm.c:14`](../server/repo-perm.c#L14) 的顺序，个人授权先命中，[`冻结的 C 结果`](../../seafile-compat-tests/fixtures/v2/expected/permissions.json#L14) 是 `r`。见 Q02 至 Q04。
3. **用量和重复计数**。v1 有 4 个库，只有 3 条容量统计。`docs` 的 41,943,040 字节已经计入原库。排除虚拟库后，`fixture@local` 用量为 41,943,499 + 26 = **41,943,525 字节**。见 [`server/quota-mgr.c:467`](../server/quota-mgr.c#L467) 和 Q08。

## 全部表，按一行代表的内容分组

下表列出 MySQL 的非自增唯一键。括号内字段组成一组，分开的多组各自唯一。对允许 NULL 的列，唯一约束按非空值理解。横线表示只有自增主键。点击表名可看建表位置。仅有表结构依据的条目不代表当前部署一定启用。

### 1　ccnet_db · 用户与身份（5）

账号关联优先看 email。三个层级的 is_staff 分别属于系统、群组、组织。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`EmailUser`](../scripts/sql/mysql/ccnet.sql#L9) | `(email)`、`(reference_id)` | **本地账号**。一行一个账号。id 是本表主键，资料库所有者、接收人和群成员通常按 email 匹配。reference_id 是另一条唯一标识。 [`源码`](../common/user-mgr.c#L666) |
| [`UserRole`](../scripts/sql/mysql/ccnet.sql#L101) | `(email)` | **账号角色**。把 email 映射到角色名。MySQL 的唯一列是 email，同一非空账号至多一行。按 role 可查同名策略，策略是否生效取决于实现。 [`源码`](../common/user-mgr.c#L667) |
| [`Binding`](../scripts/sql/mysql/ccnet.sql#L1) | `(peer_id)` | **设备与账号绑定**。peer_id 唯一，可按 email 查询一个账号的多个设备。与同步表的 peer_id 同名，不能据此假定每台同步设备都有绑定记录。　仅据表结构 |
| [`LDAPUsers`](../scripts/sql/mysql/ccnet.sql#L63) | `(email)`、`(reference_id)` | **LDAP 用户记录**。与 EmailUser 分表，独立约束 email 和 reference_id。两张表的自增 id 各自编号，不能互连。　仅据表结构 |
| [`LDAPConfig`](../scripts/sql/mysql/ccnet.sql#L55) | — | **LDAP 配置项**。按 cfg_group 和 cfg_key 描述一项配置，脚本没给这两个字段加联合唯一约束，也没有到用户的逐行关系。　仅据表结构 |

### 2　ccnet_db · 群组与部门（4）

成员、层级、共享分开存。进了一个群组，不等于拥有该群组分享的资料库。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`Group`](../scripts/sql/mysql/ccnet.sql#L24) | — | **群组或部门**。group_id 是成员和共享表共同使用的编号。parent_group_id 为 0 表示独立群组，−1 表示层级根，正数指向父组。SQL 中表名要加反引号。 [`源码`](../common/group-mgr.c#L312) |
| [`GroupUser`](../scripts/sql/mysql/ccnet.sql#L46) | `(group_id, user_name)` | **群组的直接成员**。一行表示一个账号直接加入一个群组。is_staff 只表示本组管理员。user_name 存成员账号，与 RepoGroup.user_name 含义不同。 [`源码`](../common/group-mgr.c#L774) |
| [`GroupStructure`](../scripts/sql/mysql/ccnet.sql#L39) | `(group_id)` | **群组的祖先路径**。层级群组按 group_id 存一条从根到自身的路径，例如 7, 12, 19。独立群组可以没有这一行。按路径展开可查继承的群组关系。 [`源码`](../fileserver/internal/seafserver/identity.go#L151) |
| [`GroupDNPair`](../scripts/sql/mysql/ccnet.sql#L33) | — | **群组与目录服务 DN**。group_id 关联群组，dn 表示目录服务中的可辨别名称。脚本未限制每个群组只能有一条。　仅据表结构 |

### 3　ccnet_db · 组织（4）

org_id 决定组织范围。组织成员和组织下属群组分别登记。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`Organization`](../scripts/sql/mysql/ccnet.sql#L92) | `(url_prefix)` | **组织主体**。org_id 标识组织，url_prefix 是另一个唯一键。创建者写入 creator，成员与管理员身份在 OrgUser。 [`源码`](../common/org-mgr.c#L222) |
| [`OrgUser`](../scripts/sql/mysql/ccnet.sql#L83) | `(org_id, email)` | **组织的成员**。按 org_id 和 email 区分组织成员。is_staff 表示该组织管理员。只有这一行不能证明加入了组织内某个群组。 [`源码`](../common/org-mgr.c#L417) |
| [`OrgGroup`](../scripts/sql/mysql/ccnet.sql#L75) | `(org_id, group_id)` | **组织与群组的关联**。按 org_id、group_id 配对。MySQL 只保证每对唯一，group_id 单列没有唯一约束。组织群组共享同时匹配两列。 [`源码`](../fileserver/internal/seafserver/organization_groups.go#L165) |
| [`OrgFileExtWhiteList`](../scripts/sql/mysql/ccnet.sql#L109) | `(org_id)` | **组织文件扩展名白名单**。每个组织至多一条 white_list。具体编码以及哪些上传路径采用此限制，需要结合实际版本确认。　仅据表结构 |

### 4　seafile_db · 资料库与快照（10）

从 Repo.repo_id 出发。先找到分支头，再沿 commit_id 离开 SQL，读取对象存储。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`Repo`](../scripts/sql/mysql/seafile.sql#L136) | `(repo_id)` | **在用资料库登记**。一个有效 repo_id 表示一个在用资料库。MySQL 的 id 仅在本表内使用。名称、所有人、版本指针分别从其他表取。 [`源码`](../server/repo-mgr.c#L395) |
| [`RepoInfo`](../scripts/sql/mysql/seafile.sql#L173) | `(repo_id)` | **列表摘要与状态**。按 repo_id 保存名称、更新时间、格式版本、加密标志和修改人等摘要。status 为 0 表示正常，1 表示只读。完整资料库仍要读取头提交。 [`源码`](../server/repo-mgr.c#L4716) |
| [`RepoOwner`](../scripts/sql/mysql/seafile.sql#L186) | `(repo_id)` | **资料库所有者**。owner_id 通常存账号字符串。系统模板可写 System，部门库可用 组号@seafile_group。查所有库时应保留没有普通账号匹配的行。 [`源码`](../server/repo-mgr.c#L2128) |
| [`RepoHead`](../scripts/sql/mysql/seafile.sql#L159) | `(repo_id)` | **选中的分支名**。按库记录 branch_name。与 Branch 关联时同时匹配库和分支名。C 的常用读库路径直接筛选 master，下面的 Q01 可对照两者。 [`源码`](../server/repo-mgr.c#L839) |
| [`Branch`](../scripts/sql/mysql/seafile.sql#L1) | `(repo_id, name)` | **分支当前指针**。每个资料库可以有多条分支，(repo_id, name) 唯一。commit_id 指向提交对象。更新时改这条指针，历史保存在各次提交中。 [`源码`](../common/branch-mgr.c#L389) |
| [`RepoSize`](../scripts/sql/mysql/seafile.sql#L194) | `(repo_id)` | **库容量及统计进度**。size 是资料库文件的逻辑字节数。head_id 是计算时的提交。与 master 的 commit_id 不同，意味着两张表对应的快照不同。 [`源码`](../server/size-sched.c#L164) |
| [`RepoFileCount`](../scripts/sql/mysql/seafile.sql#L142) | `(repo_id)` | **文件数**。按库保存文件数。C 的大小调度器同时维护它与 RepoSize。本表没有 head_id，需结合 RepoSize 查看统计进度。 [`源码`](../server/size-sched.c#L196) |
| [`VirtualRepo`](../scripts/sql/mysql/seafile.sql#L306) | `(repo_id)` | **子目录对应的虚拟库**。repo_id 是虚拟库，origin_repo 是原库。path 是原库内路径，base_commit 是同步基点。虚拟库有自己的 Branch 和提交，FS、块共用原库。 [`源码`](../server/repo-mgr.c#L718) |
| [`OrgRepo`](../scripts/sql/mysql/seafile.sql#L105) | `(org_id, repo_id)`、`(repo_id)` | **组织资料库归属**。org_id 确定组织，user 保存归属账号。MySQL 的 repo_id 单列也唯一。组织内共享子目录时，先还原原库，再按组织和原库匹配。 [`源码`](../fileserver/internal/seafserver/share_repo_metadata.go#L32) |
| [`RepoStorageId`](../scripts/sql/mysql/seafile.sql#L202) | `(repo_id)` | **库与存储标识**。保存 repo_id 对应的 storage_id。C 组装 SeafRepo.store_id 时依据 VirtualRepo.origin_repo 或本库 ID，这条路径不读取本表。　仅据表结构 |

### 5　seafile_db · 共享与目录权限（10）

先识别授权对象，再看收件人。普通共享、组织共享和路径级权限分别存放。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`SharedRepo`](../scripts/sql/mysql/seafile.sql#L275) | — | **个人共享**。from_email 分享给 to_email。repo_id 可能指向虚拟库。C 按库、发起人和接收人查重，MySQL 安装脚本仅有三个普通索引。 [`源码`](../server/share-mgr.c#L101) |
| [`RepoGroup`](../scripts/sql/mysql/seafile.sql#L149) | `(group_id, repo_id)` | **群组共享**。一个库对一个群组一条授权。group_id 表示接收群组，user_name 记录传入的 owner 账号。要找接收成员，按 group_id 去 GroupUser。 [`源码`](../server/repo-mgr.c#L3190) |
| [`InnerPubRepo`](../scripts/sql/mysql/seafile.sql#L64) | `(repo_id)` | **站内公开**。按 repo_id 保存站内公开级别。C 普通库权限检查在非 cloud_mode 时才用它兜底。站外分享链接另有实现。 [`源码`](../server/repo-perm.c#L99) |
| [`OrgSharedRepo`](../scripts/sql/mysql/seafile.sql#L116) | — | **组织内个人共享**。一条组织内的用户间授权，方向为 from_email 到 to_email。查询同时带上 org_id，脚本没给分享组合加唯一约束。 [`源码`](../fileserver/internal/seafserver/org_share_reads.go#L21) |
| [`OrgGroupRepo`](../scripts/sql/mysql/seafile.sql#L79) | `(org_id, group_id, repo_id)` | **组织内群组共享**。org_id、group_id、repo_id 确定一条授权。owner 是授权账号，接收方看 group_id。虚拟库需要用原库确认组织归属。 [`源码`](../fileserver/internal/seafserver/share_repo_metadata.go#L30) |
| [`OrgInnerPubRepo`](../scripts/sql/mysql/seafile.sql#L90) | `(org_id, repo_id)` | **组织内公开**。每个组织和资料库组合至多一行。公开范围落在 org_id 对应的组织，区别于全站的 InnerPubRepo。　仅据表结构 |
| [`FolderUserPerm`](../scripts/sql/mysql/seafile.sql#L42) | — | **用户的目录权限**。记录 repo_id、路径、用户和权限。Seahub 有直接查询。查子目录分享还需看 VirtualRepo 和 SharedRepo，两条数据路径分开看。 [`源码`](../../seahub/seahub/utils/db_api.py#L662) |
| [`FolderGroupPerm`](../scripts/sql/mysql/seafile.sql#L26) | — | **群组的目录权限**。在库内某个路径上记录群组权限。group_id 连接身份库的群组，不能只按路径跨库匹配。 [`源码`](../../seahub/seahub/utils/db_api.py#L686) |
| [`FolderPermTimestamp`](../scripts/sql/mysql/seafile.sql#L35) | `(repo_id)` | **目录权限变化时间**。每个库一条变化时间，和同一库的目录授权记录对应，无法表示单个用户在单条路径的权限。　仅据表结构 |
| [`WebAP`](../scripts/sql/mysql/seafile.sql#L316) | `(repo_id)` | **旧版 Web 访问属性**。按库保存 access_property。可单独查询和设置。普通的个人与群组授权检查在其他表中完成。 [`源码`](../server/repo-mgr.c#L3136) |

### 6　seafile_db · 同步、上传与锁（6）

同步关联主要沿 token 找设备。锁与临时上传记录还要看路径。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`RepoUserToken`](../scripts/sql/mysql/seafile.sql#L243) | `(repo_id, token)` | **同步授权与库的关联**。以库和 token 的组合约束唯一，email 标识同步账号。一个账号在同一库可能有多条记录，另两张同步表按 token 关联。 [`源码`](../server/repo-mgr.c#L1697) |
| [`RepoTokenPeerInfo`](../scripts/sql/mysql/seafile.sql#L217) | `(token)` | **同步设备信息**。每个 token 至多一条设备记录。peer_id 标识设备，同一设备可在多条记录中出现。与 RepoUserToken 通常用左连接。 [`源码`](../server/repo-mgr.c#L1531) |
| [`RepoSyncError`](../scripts/sql/mysql/seafile.sql#L209) | `(token)` | **同步错误记录**。按 token 保存错误时间和内容。唯一索引限制一个非空 token 至多一行，不能由此还原历次错误。 [`源码`](../../seahub/seahub/utils/db_api.py#L240) |
| [`WebUploadTempFiles`](../scripts/sql/mysql/seafile.sql#L323) | — | **分段上传临时路径**。file_path 是库内目标路径，tmp_file_path 是服务器临时路径。查询要带 repo_id。此处维护上传中间状态。 [`源码`](../server/repo-mgr.c#L4514) |
| [`FileLocks`](../scripts/sql/mysql/seafile.sql#L16) | — | **文件锁记录**。一行包含资料库、文件路径、锁定人以及锁定和过期信息。DDL 仅索引 repo_id，没有声明路径组合唯一。　仅据表结构 |
| [`FileLockTimestamp`](../scripts/sql/mysql/seafile.sql#L9) | `(repo_id)` | **文件锁变化时间**。每库一行更新标记。查询某个文件实际由谁持锁，需要到 FileLocks 看对应的库与路径。　仅据表结构 |

### 7　seafile_db · 历史、删除与 GC（6）

历史保留、整库回收、物理清理分别记录。回收站中的库通常已经离开 Repo。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`RepoHistoryLimit`](../scripts/sql/mysql/seafile.sql#L166) | `(repo_id)` | **历史保留策略**。days 大于 0 表示保留指定天数，0 不保留历史，负值保留完整可用历史。未设置时回退到全局配置，虚拟库取原库策略。 [`源码`](../server/repo-mgr.c#L2020) |
| [`RepoValidSince`](../scripts/sql/mysql/seafile.sql#L253) | `(repo_id)` | **最早可用历史时间**。记录历史有效起点。保留天数为正时，遍历边界取天数推算时间与本表时间中的较晚者。 [`源码`](../server/repo-mgr.c#L2103) |
| [`RepoTrash`](../scripts/sql/mysql/seafile.sql#L229) | `(repo_id)` | **整库回收站**。保留删除时的名称、owner_id、head_id、大小与时间。普通库的 org_id 可为 −1。恢复时可据此重建 master 和管理记录。 [`源码`](../server/repo-mgr.c#L437) |
| [`GarbageRepos`](../scripts/sql/mysql/seafile.sql#L58) | `(repo_id)` | **待清理资料库**。记录待处理的库 ID。清空整库回收站会登记这张表。C 的 GC 会先确认 Repo 和 RepoTrash 中都没有保留记录。 [`源码`](../server/gc/gc-core.c#L1191) |
| [`GCID`](../scripts/sql/mysql/seafile.sql#L51) | `(repo_id)` | **在线 GC 当前代号**。按底层存储所属库记录本轮 GC 标识。对虚拟库，C 读取原库的 GCID。提交前可对照上传开始时的标识。 [`源码`](../server/repo-mgr.c#L4425) |
| [`LastGCID`](../scripts/sql/mysql/seafile.sql#L71) | `(repo_id, client_id)` | **客户端上次记录的 GC 代号**。按逻辑库与 client_id 存一个标识。和 GCID 比较是否变化，不能把两个 gc_id 当成必须相等的连接条件。 [`源码`](../server/repo-mgr.c#L4443) |

### 8　seafile_db · 配额与限速（12）

使用量来自资料库大小。配额与速率是不同的限制维度，不能把多个层级的值相加。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`UserQuota`](../scripts/sql/mysql/seafile.sql#L292) | `(user)` | **个人容量配额**。按账号存储个人配额，实际已用空间由 RepoOwner 与 RepoSize 汇总，排除虚拟库。缺省值还取决于服务配置。 [`源码`](../server/quota-mgr.c#L207) |
| [`UserShareQuota`](../scripts/sql/mysql/seafile.sql#L299) | `(user)` | **用户共享配额**。按用户存储共享配额，和个人总容量分开。当前源码中仅凭建表语句无法判定共享容量如何计费。　仅据表结构 |
| [`RoleQuota`](../scripts/sql/mysql/seafile.sql#L260) | `(role)` | **按角色设置的配额**。role 是策略名，可与 UserRole.role 对照。多位账号可同属一个角色，DDL 不规定它和个人配额的优先级。　仅据表结构 |
| [`OrgQuota`](../scripts/sql/mysql/seafile.sql#L98) | `(org_id)` | **组织总容量配额**。一个组织一条配额。按 OrgRepo 关联资料库，再汇总 RepoSize 可以查看组织级用量。 [`源码`](../server/quota-mgr.c#L260) |
| [`OrgUserDefaultQuota`](../scripts/sql/mysql/seafile.sql#L359) | `(org_id)` | **组织成员默认配额**。按组织保存一个默认值。单独给成员分配的值位于 OrgUserQuota，两个表的粒度不同。　仅据表结构 |
| [`OrgUserQuota`](../scripts/sql/mysql/seafile.sql#L128) | `(org_id, user)` | **组织内个人配额**。按 org_id 和 user 共同定位成员配额，成员关系用 OrgUser 的 org_id 与 email 对照。 [`源码`](../server/quota-mgr.c#L317) |
| [`UserUploadRateLimit`](../scripts/sql/mysql/seafile.sql#L345) | `(user)` | **用户上传限速**。按用户保存 upload_limit，按账号对照 EmailUser。　仅据表结构 |
| [`UserDownloadRateLimit`](../scripts/sql/mysql/seafile.sql#L352) | `(user)` | **用户下载限速**。按用户保存 download_limit，按账号对照 EmailUser。　仅据表结构 |
| [`RoleUploadRateLimit`](../scripts/sql/mysql/seafile.sql#L331) | `(role)` | **角色上传限速**。按角色名保存 upload_limit，可与 UserRole.role 对照。　仅据表结构 |
| [`RoleDownloadRateLimit`](../scripts/sql/mysql/seafile.sql#L338) | `(role)` | **角色下载限速**。按角色名保存 download_limit，可与 UserRole.role 对照。　仅据表结构 |
| [`OrgUploadRateLimit`](../scripts/sql/mysql/seafile.sql#L372) | `(org_id)` | **组织上传限速**。按 org_id 保存 upload_limit，可与 Organization 对照。　仅据表结构 |
| [`OrgDownloadRateLimit`](../scripts/sql/mysql/seafile.sql#L365) | `(org_id)` | **组织下载限速**。按 org_id 保存 download_limit。Seahub 的数据库工具中有读取此表的查询。 [`源码`](../../seahub/seahub/utils/db_api.py#L848) |

### 9　seafile_db · 配置与后台任务（3）

系统模板、运行配置、Go 文件写入后的待办各自独立。

| 表 | 非自增唯一键 | 一行代表什么、怎么查 |
| --- | --- | --- |
| [`SeafileConf`](../scripts/sql/mysql/seafile.sql#L267) | — | **服务配置**。按 cfg_group 和 cfg_key 读取或写入设置。示例为 history 与 keep_days。DDL 没有对这两列建立联合唯一约束。 [`源码`](../common/config-mgr.c#L99) |
| [`SystemInfo`](../scripts/sql/mysql/seafile.sql#L286) | — | **系统级键值**。例如当 info_key 为 default_repo_id 时，info_value 是系统模板资料库 ID。其他键的值不能一律当作资料库。 [`源码`](../server/seafile-session.c#L535) |
| [`GoFileWriteQueue`](../fileserver/internal/seafserver/file_write_queue.go#L31) | `(repo_id)` | **Go 文件写入待办**。Go 核心可在启动时补建。repo_id 是主键，重复提交时更新到较新的 head_id。任务落在同一个发布事务中，每库至多一条待办。 [`源码`](../fileserver/internal/seafserver/file_write_queue.go#L37) |

## 快速定位 SQL

[打开只读查询文件](seafile-read.sql)。同一实例默认使用 `ccnet_db` 和 `seafile_db`。实际部署表名可先查 Q14。

| 编号 | 问题 |
| --- | --- |
| Q01 | 从资料库查当前版本、统计进度与所有者 |
| Q02 | 谁把哪个子目录分享给了我 |
| Q03 | 用户通过哪些直接群组收到共享 |
| Q04 | 从账号查角色、群组和部门路径 |
| Q05 | 组织内个人授权及成员配额 |
| Q06 | 组织群组共享与原库的关系 |
| Q07 | 公开范围、目录权限和文件锁分别有几条 |
| Q08 | 一个人实际用了多少逻辑容量 |
| Q09 | 资料库同步和未完成上传的记录数 |
| Q10 | 历史策略取自哪个库 |
| Q11 | 已进回收站，还是已登记待清理 |
| Q12 | 对照在线 GC 的当前代号和客户端记录 |
| Q13 | Go 核心提交后还有哪些后台工作 |
| Q14 | 查看实际安装的全部表与外键 |

以上按当前安装脚本和代码整理，样本来自相邻兼容仓库的 SQLite v1、v2，未连接实际 MySQL 实例。
