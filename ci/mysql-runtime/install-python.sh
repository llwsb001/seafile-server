#!/usr/bin/env bash
set -euo pipefail
source /opt/ci/sqlite-release-runtime.lock

runtime=/opt/mysql-runtime
export UV_PYTHON_INSTALL_DIR="$runtime/python"
UV_PYTHON_DOWNLOADS=automatic uv python install "$SQLITE_RELEASE_SEAHUB_PYTHON"
hub_python="$(uv python find "$SQLITE_RELEASE_SEAHUB_PYTHON")"
ln -s "$hub_python" "$runtime/seahub-python"
uv pip sync --python "$hub_python" --target "$runtime/hubdeps" /opt/ci/seahub-requirements.lock
grep '^mysqlclient==' /opt/ci/seahub-requirements.lock > /opt/ci/mysqlclient.lock
uv pip sync --python /usr/bin/python3 --target "$runtime/davdeps" \
    /opt/ci/sqlite-release-dav-requirements.lock /opt/ci/mysqlclient.lock
mkdir "$runtime/dav-hubdeps"
for dep in "$runtime"/hubdeps/*; do
    case "${dep##*/}" in
        hiredis*|MySQLdb|mysqlclient*) continue ;;
    esac
    ln -s "$dep" "$runtime/dav-hubdeps/"
done
