# 并行测试互删文件

- **现象**　`diff` 偶发找不到存储目录。
- **证据**　[失败日志](https://github.com/llwsb001/seafile-server/actions/runs/48922472407/job/150464793961) 报错路径为 `/tmp/conf/seafile-data/storage/fs`。
- **原因**　六个包共用 `/tmp/conf`，先结束的测试清掉了其他包的数据。
- **处理**　`e4ee79e` 改用 `t.TempDir()`，并行复跑四轮通过。
