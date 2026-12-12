#!/usr/bin/env bash
# Run the actual Go binaries in an isolated MySQL instance. No host database,
# published port, host mount or persistent volume is used.
set -euo pipefail
cd "$(dirname "$0")/.."
out="$PWD/.cache/mysql-test"
bin="$out/instance/version/seafile/bin"
mkdir -p "$bin"
export CGO_ENABLED=0 GOOS=linux
case "$(docker info --format '{{.Architecture}}')" in
    arm64|aarch64) export GOARCH=arm64 ;;
    amd64|x86_64) export GOARCH=amd64 ;;
    *) echo "Unsupported Docker architecture" >&2; exit 1 ;;
esac
# Retry transient registry errors only. Test failures are never retried.
if ! docker image inspect mysql:8.4 >/dev/null 2>&1; then
    for delay in 2 5 10; do
        if docker pull mysql:8.4; then break; fi
        sleep "$delay"
    done
    docker image inspect mysql:8.4 >/dev/null
fi
export MYSQL_ROOT_PASSWORD
MYSQL_ROOT_PASSWORD=$(openssl rand -hex 24)
cid=$(docker run --rm --network none -d -e MYSQL_ROOT_PASSWORD mysql:8.4)
target=$cid
cleanup() {
    if [[ "$target" != "$cid" ]]; then docker stop "$target" >/dev/null; fi
    docker stop "$cid" >/dev/null
}
trap cleanup EXIT
baseline=""
mount_args=()
if [[ "${SEAFILE_TEST_FUSE:-}" == 1 ]]; then
    mount_args=(--device /dev/fuse --cap-add SYS_ADMIN)
fi
if [[ -n "${SEAFILE_MYSQL_C_IMAGE:-}" ]]; then
    baseline=/opt/seafile/bin/seaf-server
fi
if [[ -n "$baseline" || "${SEAFILE_TEST_FUSE:-}" == 1 ]]; then
    # Grant mount access only to the disposable test process, never to mysqld.
    target=$(docker run -d --rm --network "container:$cid" "${mount_args[@]}" "${SEAFILE_MYSQL_C_IMAGE:-mysql:8.4}" sleep 600)
fi
bash release/mysql/build.sh "$bin"
go -C fileserver test -mod=readonly -c -o "$out/mysql.test" ./integration
for suite in searpc repomgr; do
    go -C fileserver test -mod=readonly -c -o "$bin/$suite.test" "./$suite"
done
docker cp "$out/instance" "$target:/instance"
docker cp "$out/mysql.test" "$target:/mysql.test"
mysql_root() {
    docker exec -i "$cid" sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql --protocol=TCP -h127.0.0.1 -uroot "$@"' sh "$@"
}
for _ in {1..90}; do
    if mysql_root -e 'SELECT 1' >/dev/null 2>&1; then break; fi
    sleep 1
done
export SEAFILE_MYSQL_DB_PASSWORD
SEAFILE_MYSQL_DB_PASSWORD=$(openssl rand -hex 16)
mysql_root <<SQL
CREATE DATABASE \`seafile-db\` CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci;
CREATE DATABASE ccnet CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci;
CREATE USER 'seafile'@'%' IDENTIFIED BY '$SEAFILE_MYSQL_DB_PASSWORD';
GRANT SELECT,INSERT,UPDATE,DELETE,CREATE ON \`seafile-db\`.* TO 'seafile'@'%';
GRANT SELECT,INSERT,UPDATE,DELETE ON ccnet.* TO 'seafile'@'%';
SQL
# Older C installations inherited the MySQL 8 default collation for their
# existing tables, which may differ from that of the new Go queue.
if [[ "${SEAFILE_MYSQL_LEGACY_COLLATION:-}" == 1 ]]; then
    sed 's/utf8mb4_general_ci/utf8mb4_0900_ai_ci/g' scripts/sql/mysql/seafile.sql | mysql_root seafile-db
else
    mysql_root seafile-db <scripts/sql/mysql/seafile.sql
fi
mysql_root ccnet <scripts/sql/mysql/ccnet.sql
docker exec -e SEAFILE_TEST_FUSE="${SEAFILE_TEST_FUSE:-}" -e SEAFILE_MYSQL_DB_HOST=127.0.0.1 -e SEAFILE_MYSQL_DB_USER=seafile \
    -e SEAFILE_MYSQL_C_BINARY="$baseline" -e SEAFILE_MYSQL_DB_PASSWORD -e SEAFILE_MYSQL_DB_CCNET_DB_NAME=ccnet \
    -e SEAFILE_MYSQL_DB_SEAFILE_DB_NAME=seafile-db -e SEAFILE_GO_MYSQL_TEST=1 "$target" /mysql.test -test.v -test.timeout=120s
