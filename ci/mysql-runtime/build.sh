#!/usr/bin/env bash
set -euo pipefail

runtime=$(cd "$(dirname "$0")" && pwd)
compat=$(cd "${SEAFILE_COMPAT_TESTS:?Set SEAFILE_COMPAT_TESTS to the seafile-compat-tests checkout}" && pwd)
# 兼容仓库 ed0c44cd0496a7a2ef18b56319c6fb54f881660e。允许后续提交复用相同输入。
(cd "$compat" && shasum -a 256 -c "$runtime/compat.sha256")
c_image=${SEAFILE_MYSQL_C_IMAGE:-seafile-mysql-compat:fa46d4c}
if [[ -z "${SEAFILE_MYSQL_C_IMAGE:-}" ]] && ! docker image inspect "$c_image" >/dev/null 2>&1; then
    # C configure 会检测 mysqlclient。仅调整兼容仓库的构建输入，保留冻结源码。
    sed 's/gettext sqlite3 python3-dev$/& libmysqlclient-dev/' "$compat/ci/SQLiteFileserver.Dockerfile" |
        docker build --target baseline --tag "$c_image" -f - "$compat/ci"
fi
docker build --build-context "compat=$compat" \
    --build-arg "C_IMAGE=$c_image" \
    --tag "${SEAFILE_MYSQL_CONSUMER_IMAGE:-seafile-mysql-consumers:local}" "$runtime"
