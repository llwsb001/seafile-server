-- Seafile Server 72e43c9 · MySQL 8 · 只读查询
-- 默认库名为 ccnet_db 和 seafile_db。自定义部署请同时替换两个库名。
-- 示例账号来自冻结测试库。可替换 reader@local、fixture@local、reader@example.test。建议按问题单独执行。
-- Q12 需要 MySQL 在线 GC 表。Q13 需要 Go 核心表。首次查看实际实例可先执行 Q14。
-- 查询展示存储的关系，不计算最终访问权限。不会输出口令、令牌原值或临时文件路径。

-- Q01 | 从资料库查当前版本、统计进度与所有者
-- 从 Repo 开始。LEFT JOIN 保留尚未建立统计行的库。head_id 与 commit_id 相同表示统计记录指向该提交。
SELECT r.repo_id, i.name, o.owner_id, u.email AS matched_account,
       a.org_id, a.`user` AS org_owner,
       v.origin_repo, v.path, COALESCE(v.origin_repo, r.repo_id) AS store_id,
       h.branch_name, chosen.commit_id AS selected_head,
       b.commit_id AS master_head, s.head_id AS sized_head,
       s.size AS logical_bytes, f.file_count, i.status,
       CASE WHEN b.commit_id IS NULL THEN 'no master'
            WHEN s.head_id IS NULL THEN 'no statistics'
            WHEN s.head_id = b.commit_id THEN 'same head' ELSE 'different head' END AS size_state,
       EXISTS (SELECT 1 FROM seafile_db.SystemInfo si
               WHERE si.info_key = 'default_repo_id' AND si.info_value = r.repo_id) AS is_template
FROM seafile_db.Repo r
LEFT JOIN seafile_db.RepoInfo i ON i.repo_id = r.repo_id
LEFT JOIN seafile_db.RepoOwner o ON o.repo_id = r.repo_id
LEFT JOIN ccnet_db.EmailUser u ON u.email = o.owner_id
LEFT JOIN seafile_db.OrgRepo a ON a.repo_id = r.repo_id
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = r.repo_id
LEFT JOIN seafile_db.RepoHead h ON h.repo_id = r.repo_id
LEFT JOIN seafile_db.Branch chosen ON chosen.repo_id = r.repo_id AND chosen.name = h.branch_name
LEFT JOIN seafile_db.Branch b ON b.repo_id = r.repo_id AND b.name = 'master'
LEFT JOIN seafile_db.RepoSize s ON s.repo_id = r.repo_id
LEFT JOIN seafile_db.RepoFileCount f ON f.repo_id = r.repo_id
-- 查单个库时，可在这里加 WHERE r.repo_id = '完整的资料库 UUID'
ORDER BY i.update_time DESC, r.repo_id LIMIT 100;

-- Q02 | 谁把哪个子目录分享给了我
-- 虚拟库的库名与原库名称分列显示。没有 VirtualRepo 行的授权指向整库。
SELECT sh.from_email, sh.to_email, sh.permission,
       sh.repo_id AS shared_id, i.name AS shared_name, b.commit_id AS shared_head,
       COALESCE(v.origin_repo, sh.repo_id) AS store_id,
       base.name AS origin_name, COALESCE(v.path, '/') AS shared_path,
       v.base_commit AS merge_base
FROM seafile_db.SharedRepo sh
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = sh.repo_id
LEFT JOIN seafile_db.RepoInfo i ON i.repo_id = sh.repo_id
LEFT JOIN seafile_db.RepoInfo base ON base.repo_id = COALESCE(v.origin_repo, sh.repo_id)
LEFT JOIN seafile_db.Branch b ON b.repo_id = sh.repo_id AND b.name = 'master'
WHERE sh.to_email = 'reader@local'
ORDER BY sh.repo_id, sh.from_email LIMIT 100;

-- Q03 | 用户通过哪些直接群组收到共享
-- GroupUser.user_name 是成员，RepoGroup.user_name 是授权账号。v2 的 priority 库还可用同账号跑 Q02。父组另看 Q04。
SELECT m.user_name AS member_account, g.group_id, g.group_name,
       m.is_staff AS group_admin, rg.user_name AS shared_by,
       rg.repo_id, i.name, v.origin_repo, v.path, rg.permission
FROM ccnet_db.GroupUser m
JOIN ccnet_db.`Group` g ON g.group_id = m.group_id
JOIN seafile_db.RepoGroup rg ON rg.group_id = m.group_id
LEFT JOIN seafile_db.RepoInfo i ON i.repo_id = rg.repo_id
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = rg.repo_id
WHERE m.user_name = 'reader@example.test'
ORDER BY g.group_id, rg.repo_id LIMIT 100;

-- Q04 | 从账号查角色、群组和部门路径
-- 路径从根组到自身。独立群组可以没有路径。系统管理员与群组管理员分别显示。
SELECT u.email, u.is_active, u.is_staff AS system_admin, ur.`role`,
       m.is_staff AS group_admin, g.group_id, g.group_name,
       g.parent_group_id, p.group_name AS parent_name, gs.path AS ancestor_path
FROM ccnet_db.EmailUser u
LEFT JOIN ccnet_db.UserRole ur ON ur.email = u.email
LEFT JOIN ccnet_db.GroupUser m ON m.user_name = u.email
LEFT JOIN ccnet_db.`Group` g ON g.group_id = m.group_id
LEFT JOIN ccnet_db.`Group` p ON g.parent_group_id > 0 AND p.group_id = g.parent_group_id
LEFT JOIN ccnet_db.GroupStructure gs ON gs.group_id = g.group_id
WHERE u.email = 'reader@example.test'
ORDER BY g.group_id LIMIT 100;

-- Q05 | 组织内个人授权及成员配额
-- 以组织内个人分享为起点，同时看发件人、接收者的组织身份、配额与原库归属。缺少匹配行时保留 NULL。
SELECT a.org_id, a.org_name, sh.repo_id, v.path, sh.from_email,
       sh.to_email, sh.permission, m.is_staff AS org_admin, r.`user` AS org_repo_owner,
       q.quota AS org_quota, uq.quota AS member_quota
FROM seafile_db.OrgSharedRepo sh
JOIN ccnet_db.Organization a ON a.org_id = sh.org_id
LEFT JOIN ccnet_db.OrgUser m ON m.org_id = sh.org_id AND m.email = sh.to_email
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = sh.repo_id
LEFT JOIN seafile_db.OrgRepo r ON r.org_id = sh.org_id AND r.repo_id = COALESCE(v.origin_repo, sh.repo_id)
LEFT JOIN seafile_db.OrgQuota q ON q.org_id = sh.org_id
LEFT JOIN seafile_db.OrgUserQuota uq ON uq.org_id = sh.org_id AND uq.`user` = sh.to_email
WHERE sh.to_email = 'reader@local'
ORDER BY a.org_id, sh.repo_id LIMIT 100;

-- Q06 | 组织群组共享与原库的关系
-- 组织 ID 和群组 ID 共同约束 OrgGroup，虚拟库则按原库找 OrgRepo。
SELECT org.org_name, sh.org_id, g.group_id, g.group_name, sh.owner AS shared_by,
       sh.repo_id AS shared_id, v.path, r.repo_id AS org_repo_id, sh.permission
FROM seafile_db.OrgGroupRepo sh
JOIN ccnet_db.Organization org ON org.org_id = sh.org_id
JOIN ccnet_db.OrgGroup x ON x.org_id = sh.org_id AND x.group_id = sh.group_id
JOIN ccnet_db.`Group` g ON g.group_id = x.group_id
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = sh.repo_id
JOIN seafile_db.OrgRepo r ON r.org_id = sh.org_id AND r.repo_id = COALESCE(v.origin_repo, sh.repo_id)
ORDER BY sh.org_id, sh.group_id, sh.repo_id LIMIT 100;

-- Q07 | 公开范围、目录权限和文件锁分别有几条
-- 每种一对多关系单独计数，避免两张明细表互相放大行数。path 级权限与子目录共享的区别见 Q02。
SELECT r.repo_id, i.name, pub.permission AS site_visibility, w.access_property,
       (SELECT COUNT(*) FROM seafile_db.OrgInnerPubRepo op WHERE op.repo_id = r.repo_id) AS org_public_rows,
       (SELECT COUNT(*) FROM seafile_db.FolderUserPerm fu WHERE fu.repo_id = r.repo_id) AS folder_user_rows,
       (SELECT COUNT(*) FROM seafile_db.FolderGroupPerm fg WHERE fg.repo_id = r.repo_id) AS folder_group_rows,
       ft.`timestamp` AS folder_stamp,
       (SELECT COUNT(*) FROM seafile_db.FileLocks fl WHERE fl.repo_id = r.repo_id) AS lock_rows,
       lt.update_time AS lock_stamp
FROM seafile_db.Repo r
LEFT JOIN seafile_db.RepoInfo i ON i.repo_id = r.repo_id
LEFT JOIN seafile_db.InnerPubRepo pub ON pub.repo_id = r.repo_id
LEFT JOIN seafile_db.WebAP w ON w.repo_id = r.repo_id
LEFT JOIN seafile_db.FolderPermTimestamp ft ON ft.repo_id = r.repo_id
LEFT JOIN seafile_db.FileLockTimestamp lt ON lt.repo_id = r.repo_id
ORDER BY r.repo_id LIMIT 100;

-- Q08 | 一个人实际用了多少逻辑容量
-- 在加总前排除虚拟库。配额各列显示原始设置，未计算默认值或各项优先级。
SELECT u.email, totals.repo_count, totals.sized_count, totals.bytes_used,
       uq.quota AS user_quota, sq.quota AS share_quota, ur.`role`, rq.quota AS role_quota
FROM ccnet_db.EmailUser u
LEFT JOIN (
    SELECT o.owner_id, COUNT(*) AS repo_count, COUNT(s.size) AS sized_count,
           SUM(s.size) AS bytes_used
    FROM seafile_db.RepoOwner o
    LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = o.repo_id
    LEFT JOIN seafile_db.RepoSize s ON s.repo_id = o.repo_id
    WHERE v.repo_id IS NULL
    GROUP BY o.owner_id
) totals ON totals.owner_id = u.email
LEFT JOIN seafile_db.UserQuota uq ON uq.`user` = u.email
LEFT JOIN seafile_db.UserShareQuota sq ON sq.`user` = u.email
LEFT JOIN ccnet_db.UserRole ur ON ur.email = u.email
LEFT JOIN seafile_db.RoleQuota rq ON rq.`role` = ur.`role`
WHERE u.email = 'fixture@local';

-- Q09 | 资料库同步和未完成上传的记录数
-- 同步记录按 token 关联，只输出聚合结果。设备数按 peer_id 去重。临时上传按库单独汇总。
SELECT r.repo_id, syncs.grant_rows, syncs.device_count, syncs.error_rows,
       (SELECT COUNT(*) FROM seafile_db.WebUploadTempFiles w WHERE w.repo_id = r.repo_id) AS upload_rows
FROM seafile_db.Repo r
LEFT JOIN (
    SELECT t.repo_id, COUNT(*) AS grant_rows, COUNT(DISTINCT p.peer_id) AS device_count,
           COUNT(e.token) AS error_rows
    FROM seafile_db.RepoUserToken t
    LEFT JOIN seafile_db.RepoTokenPeerInfo p ON p.token = t.token
    LEFT JOIN seafile_db.RepoSyncError e ON e.token = t.token
    GROUP BY t.repo_id
) syncs ON syncs.repo_id = r.repo_id
ORDER BY r.repo_id LIMIT 100;

-- Q10 | 历史策略取自哪个库
-- 先看原库的保留天数，再看逻辑库的有效时间。缺少全局配置行时还可能使用配置文件或程序默认值。
SELECT r.repo_id, COALESCE(v.origin_repo, r.repo_id) AS history_policy_repo,
       h.days AS explicit_days, a.`timestamp` AS valid_since,
       (SELECT c.`value` FROM seafile_db.SeafileConf c
        WHERE c.cfg_group = 'history' AND c.cfg_key = 'keep_days' LIMIT 1) AS global_days_in_db
FROM seafile_db.Repo r
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = r.repo_id
LEFT JOIN seafile_db.RepoHistoryLimit h ON h.repo_id = COALESCE(v.origin_repo, r.repo_id)
LEFT JOIN seafile_db.RepoValidSince a ON a.repo_id = r.repo_id
ORDER BY r.repo_id LIMIT 100;

-- Q11 | 已进回收站，还是已登记待清理
-- 从两个阶段的 ID 并集出发。待清理库可能已经没有 Repo 行。
SELECT k.repo_id, t.repo_name, t.del_time, t.head_id AS trash_head,
       CASE WHEN r.repo_id IS NULL THEN 0 ELSE 1 END AS in_repo,
       CASE WHEN t.repo_id IS NULL THEN 0 ELSE 1 END AS in_trash,
       CASE WHEN g.repo_id IS NULL THEN 0 ELSE 1 END AS queued_for_gc
FROM (SELECT repo_id FROM seafile_db.RepoTrash
      UNION SELECT repo_id FROM seafile_db.GarbageRepos) k
LEFT JOIN seafile_db.Repo r ON r.repo_id = k.repo_id
LEFT JOIN seafile_db.RepoTrash t ON t.repo_id = k.repo_id
LEFT JOIN seafile_db.GarbageRepos g ON g.repo_id = k.repo_id
ORDER BY k.repo_id LIMIT 100;

-- Q12 | 对照在线 GC 的当前代号和客户端记录
-- MySQL 专用。LastGCID 查逻辑库，GCID 查底层存储所属库。计数保留缺失和不同两种状态。
SELECT l.repo_id, COALESCE(v.origin_repo, l.repo_id) AS gc_repo_id,
       COUNT(*) AS client_rows,
       SUM(CASE WHEN g.gc_id IS NULL OR l.gc_id IS NULL THEN 1 ELSE 0 END) AS missing_rows,
       SUM(CASE WHEN g.gc_id <> l.gc_id THEN 1 ELSE 0 END) AS different_rows
FROM seafile_db.LastGCID l
LEFT JOIN seafile_db.VirtualRepo v ON v.repo_id = l.repo_id
LEFT JOIN seafile_db.GCID g ON g.repo_id = COALESCE(v.origin_repo, l.repo_id)
GROUP BY l.repo_id, COALESCE(v.origin_repo, l.repo_id)
ORDER BY l.repo_id LIMIT 100;

-- Q13 | Go 核心提交后还有哪些后台工作
-- 仅在 GoFileWriteQueue 存在时执行。每库只保留最新一条待办，不能把行数当作提交总数。
SELECT q.repo_id, q.head_id AS queued_head, b.commit_id AS master_head, s.head_id AS sized_head
FROM seafile_db.GoFileWriteQueue q
LEFT JOIN seafile_db.Branch b ON b.repo_id = CAST(q.repo_id AS BINARY) AND b.name = 'master'
LEFT JOIN seafile_db.RepoSize s ON s.repo_id = CAST(q.repo_id AS BINARY)
ORDER BY q.repo_id LIMIT 100;

-- Q14 | 查看实际安装的全部表与外键
-- MySQL 专用。只列当前账号可见的持久表。已升级或定制实例可以和安装脚本逐项对照。
SELECT t.table_schema, t.table_name, t.engine,
       COUNT(DISTINCT k.constraint_name) AS foreign_key_count
FROM information_schema.tables t
LEFT JOIN information_schema.key_column_usage k
       ON k.table_schema = t.table_schema AND k.table_name = t.table_name
      AND k.referenced_table_name IS NOT NULL
WHERE t.table_schema IN ('ccnet_db', 'seafile_db') AND t.table_type = 'BASE TABLE'
GROUP BY t.table_schema, t.table_name, t.engine
ORDER BY t.table_schema, t.table_name;
