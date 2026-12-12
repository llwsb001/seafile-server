"""Run pinned consumers inside the disposable MySQL test network."""

from contextlib import contextmanager
from hashlib import shake_256
import json
import os
from pathlib import Path
from statistics import median
import subprocess
import sys
from time import perf_counter
from types import SimpleNamespace
from urllib.parse import quote
from urllib.error import URLError

import MySQLdb

import check_fileserver_seahub as hub
from check_fileserver_sync_client import await_condition, expect
from check_sqlite_release import dav_ready, webdav
from compare_share_writes import RecordingClient, check, rpc_socket_ready


ROOT = Path("/instance")
CONF = ROOT / "conf"
DATA = ROOT / "seafile-data"
BIN = ROOT / "version/seafile/bin"
RPC = ROOT / "version/runtime"
LOG = ROOT / "logs"
SRC = Path("/opt/seafile-src")
DEPS = Path("/opt/mysql-runtime")
SEAHUB = SRC / "seahub"
DAV_PORT = 8080
READER = "reader@example.test"
NAME = "MySQL handoff"


def configure():
    for directory in (CONF, DATA / "storage", DATA / "tmpfiles", ROOT / "ccnet", RPC, LOG, ROOT / "pids"):
        directory.mkdir(parents=True, exist_ok=True)
    (ROOT / "version/seahub").symlink_to(SEAHUB)
    (CONF / "seahub_settings.py").write_text(f"""import os
DATABASES = {{"default": {{"ENGINE": "django.db.backends.mysql", "HOST": "{hub.HOST}",
    "NAME": "seahub", "USER": "seafile", "PASSWORD": os.environ["SEAFILE_MYSQL_DB_PASSWORD"],
    "OPTIONS": {{"charset": "utf8mb4"}}}}}}
ALLOWED_HOSTS = ["{hub.HOST}", "localhost"]
FILE_SERVER_ROOT = "{hub.FILES}"
ENABLE_NOTIFICATION_SERVER = True
NOTIFICATION_SERVER_URL = "{hub.NOTIFICATION}"
""")
    os.environ.update(JWT_PRIVATE_KEY=hub.JWT_KEY, SITE_ROOT="/", REDIS_HOST=hub.HOST,
                      NOTIFICATION_SERVER_HOST=hub.HOST, NOTIFICATION_SERVER_PORT="8083",
                      ENABLE_NOTIFICATION_SERVER="true", INNER_NOTIFICATION_SERVER_URL=hub.NOTIFICATION,
                      SEAFILE_LOG_TO_STDOUT="true", SEAFDAV_WORKERS="1", SEAHUB_DIR=str(SEAHUB),
                      SEAFILE_CENTRAL_CONF_DIR=str(CONF), SEAFILE_DATA_DIR=str(DATA),
                      CCNET_CONF_DIR=str(ROOT / "ccnet"), SEAFILE_RPC_PIPE_PATH=str(RPC),
                      SEAHUB_LOG_DIR=str(LOG), PYTHONDONTWRITEBYTECODE="1")


def service_config(go, dav):
    (CONF / "seafile.conf").write_text(f"""[database]
type=mysql
host={hub.HOST}
user=seafile
db_name=seafile-db
[fileserver]
use_go_fileserver={str(go).lower()}
host={hub.HOST}
port=8082
""")
    (CONF / "seafdav.conf").write_text(f"""[WEBDAV]
enabled={str(dav).lower()}
host={hub.HOST}
port={DAV_PORT}
show_repo_id=true
""")


def http_ready():
    try:
        hub.request(hub.FILES + "/protocol-version")
        return True
    except URLError:
        return False


@contextmanager
def services(stage, *, go, migrate=False, dav=False):
    print(f"Starting {stage}", flush=True)
    service_config(go, dav)
    flags = ["-f", "-c", ROOT / "ccnet", "-F", CONF, "-d", DATA]
    command = ([BIN / "seafile-controller", *flags] if go else
               ["/opt/seafile/bin/seaf-server", *flags, "-p", RPC, "-l", "-"])
    paths = [SRC / "seafdav", SRC / "seafobj", SEAHUB, SEAHUB / "thirdpart", DEPS / "davdeps",
             DEPS / "dav-hubdeps", SRC / "seafile-server/python", SRC / "libsearpc"]
    # uv puts Python 3.12 first. The controller must launch DAV with the system 3.10 ABI.
    env = dict(os.environ, PATH="/usr/bin:" + os.environ["PATH"], PYTHONPATH=os.pathsep.join(map(str, paths)),
               ENABLE_GO_FILESERVER=str(go).lower())
    with hub.child(command, LOG / f"{stage}.log", env) as server:
        endpoint = RPC / "seafile.sock"
        await_condition(lambda: rpc_socket_ready(endpoint) and http_ready(), server)
        rpc = RecordingClient(str(endpoint))
        hub_env = dict(os.environ, PYTHONPATH=f"{SEAHUB}:{SEAHUB}/thirdpart:" + os.environ["PYTHONPATH"])
        python = DEPS / "seahub-python"
        if migrate:
            with (LOG / "migration.log").open("w") as output:
                subprocess.run([python, "manage.py", "migrate", "--run-syncdb", "--noinput"], check=True,
                               cwd=SEAHUB, env=hub_env, stdout=output, stderr=subprocess.STDOUT, timeout=120)
            check("create account", 0, expect(rpc, "add_emailuser", hub.OWNER, hub.PASSWORD, 0, 1))
        gunicorn = [python, "-m", "gunicorn", "--bind", f"{hub.HOST}:8000", "--workers", "1", "seahub.wsgi:application"]
        with hub.child(gunicorn, LOG / f"{stage}-seahub.log", hub_env, SEAHUB) as web:
            hub.ready(hub.HUB + "/api2/ping/", "pong", web)
            auth = hub.login()
            if dav:
                await_condition(lambda: dav_ready(DAV_PORT), server)
            yield rpc, auth, server.pid
            if server.poll() is not None or web.poll() is not None:
                raise ValueError(f"{stage} stopped unexpectedly")
        # The controller drains DAV, HTTP and core in order, longer than child()'s fallback timeout.
        server.terminate()
        server.wait(timeout=45)
    if server.returncode not in (0, -15) or rpc_socket_ready(endpoint) or http_ready():
        raise ValueError(f"{stage} did not shut down cleanly")


def query(db, sql, params=()):
    with db.cursor() as cursor:
        cursor.execute(sql, params)
        return cursor.fetchone()


def head(db, repo):
    return query(db, "SELECT commit_id FROM Branch WHERE repo_id=%s AND name='master'", (repo,))[0]


def drained(db, repo, files, go):
    wanted = (sum(map(len, files.values())), len(files), 1)
    sql = ("SELECT s.size, c.file_count, s.head_id=b.commit_id FROM RepoSize s "
           "JOIN RepoFileCount c USING(repo_id) JOIN Branch b USING(repo_id) "
           "WHERE s.repo_id=%s AND b.name='master'")
    await_condition(lambda: query(db, sql, (repo,)) == wanted)
    if go:
        await_condition(lambda: query(db, "SELECT COUNT(*) FROM GoFileWriteQueue") == (0,))


def create(rpc, name):
    return expect(rpc, "seafile_create_repo", name, "consumer acceptance", hub.OWNER, None, 2, None, None)


@contextmanager
def clients(repo, expected):
    devices = (hub.Device(ROOT, "left"), hub.Device(ROOT, "right"))
    os.environ["SEAFILE_DEBUG"] = "Notification"
    with hub.desktops(SimpleNamespace(client="/opt/desktop/bin/seaf-daemon"), devices) as desktops:
        for device, desktop in zip(devices, desktops, strict=True):
            device.clone(desktop, repo)
        hub.converge(devices, expected)
        await_condition(lambda: all(device.notification_connected() for device in devices))
        await_condition(lambda: all(f"Successfully subscribe repo {repo}" in
                                    (device.root / "config/logs/seafile.log").read_text() for device in devices))
        yield devices


def history(db, rpc, repo):
    commits = expect(rpc, "seafile_get_commit_list", repo, 0, 100)
    ids = [commit["id"] for commit in commits]
    check("RPC and MySQL head", head(db, repo), ids[0])
    check("share permission", "r", expect(rpc, "check_permission", repo, READER))
    return ids


def handoff(db):
    expected = {"from-c.bin": shake_256(b"seed").digest(12 * hub.MIB)}
    with services("C-initial", go=False, migrate=True) as (rpc, auth, _):
        repo = create(rpc, NAME)
        check("share", 0, expect(rpc, "seafile_add_share", repo, hub.OWNER, READER, "r"))
        hub.upload(repo, auth, "from-c.bin", expected["from-c.bin"])
        drained(db, repo, expected, False)
        initial = history(db, rpc, repo)
    with services("Go", go=True, dav=True) as (rpc, auth, _):
        check("Go opened C history", initial, history(db, rpc, repo))
        hub.web_download(repo, auth, "from-c.bin", expected["from-c.bin"])
        expected["from-go.bin"] = shake_256(b"go").digest(12 * hub.MIB)
        hub.upload(repo, auth, "from-go.bin", expected["from-go.bin"])
        name = "版本.txt"
        path = f"{quote(NAME)}-{repo[:6]}/{quote(name)}"
        for status, payload in [(201, b"new"), (204, b"replacement")]:
            check("WebDAV PUT", status, webdav(DAV_PORT, "PUT", path, payload)[0])
            if webdav(DAV_PORT, "GET", path) != (200, payload):
                raise ValueError("WebDAV GET status or content mismatch")
            expected[name] = payload
        print("Seahub and WebDAV passed", flush=True)
        with clients(repo, expected) as devices:
            for device in devices:
                name = f"{device.label}.txt"
                expected[name] = device.label.encode()
                (device.worktree / name).write_bytes(expected[name])
                hub.converge(devices, expected)
        print("Two desktop clients converged", flush=True)
        origin = create(rpc, "origin")
        check("mkdir", 0, expect(rpc, "seafile_mkdir_with_parents", origin, "/", "view", hub.OWNER))
        view = expect(rpc, "create_virtual_repo", origin, "/view", "view", "test", hub.OWNER, "")
        hub.upload(view, auth, "projected.txt", b"virtual")
        oid = expect(rpc, "seafile_get_file_id_by_path", view, "/projected.txt")
        if not oid:
            raise ValueError("Missing projected file")
        await_condition(lambda: expect(rpc, "seafile_get_file_id_by_path", origin, "/view/projected.txt") == oid)
        for library in (origin, view):
            drained(db, library, {"projected.txt": b"virtual"}, True)
        trash = create(rpc, "removed")
        check("move to trash", 0, expect(rpc, "seafile_destroy_repo", trash))
        drained(db, repo, expected, True)
        committed = history(db, rpc, repo)
        check("retained C commits", initial, committed[-len(initial):])
    with services("C-resumed", go=False) as (rpc, auth, _):
        check("C opened Go history", committed, history(db, rpc, repo))
        for name, payload in expected.items():
            hub.web_download(repo, auth, name, payload)
        check("trash owner", hub.OWNER, expect(rpc, "get_trash_repo_owner", trash))
        check("restore", 0, expect(rpc, "restore_repo_from_trash", trash))
        check("restored owner", hub.OWNER, expect(rpc, "seafile_get_repo_owner", trash))
        check("virtual file", oid, expect(rpc, "seafile_get_file_id_by_path", view, "/projected.txt"))
        check("origin file", oid, expect(rpc, "seafile_get_file_id_by_path", origin, "/view/projected.txt"))
        hub.upload(repo, auth, "resumed.txt", b"resumed")
        hub.web_download(repo, auth, "resumed.txt", b"resumed")
        drained(db, repo, {**expected, "resumed.txt": b"resumed"}, False)
        check("C appended to Go history", committed, history(db, rpc, repo)[1:])
    print("PASS MySQL C -> Go -> C", flush=True)


def benchmark(db, go):
    # Match the SQLite v9 request sizes. MySQL uses separate observations, not SQLite thresholds.
    rows = []
    with services("Go" if go else "C", go=go, migrate=True) as (rpc, auth, pid):
        pids = [pid]
        if go:
            pids += [int((ROOT / f"pids/{name}.pid").read_text()) for name in ("fileserver", "seaf-server")]
        web, sync = create(rpc, "web"), create(rpc, "sync")
        expected = {}
        with clients(sync, expected) as devices:
            for cycle in range(6):
                name = f"web-{cycle}.bin"
                data = shake_256(name.encode()).digest(24 * hub.MIB)
                up = hub.upload(web, auth, name, data)
                down = hub.web_download(web, auth, name, data)
                before = head(db, sync)
                started = perf_counter()
                for i in range(64):
                    name = f"sync-{cycle}-{i}.bin"
                    expected[name] = shake_256(name.encode()).digest(4096)
                    (devices[i % 2].worktree / name).write_bytes(expected[name])
                hub.converge(devices, expected)
                elapsed = perf_counter() - started
                if head(db, sync) == before:
                    raise ValueError("Sync head did not advance")
                drained(db, sync, expected, go)
                if cycle:
                    rows.append({"upload_ms": up * 1000, "download_ms": down * 1000,
                                 "upload_MiB_s": 24 / up, "download_MiB_s": 24 / down,
                                 "sync_ms": elapsed * 1000, "rss_MiB": sum(hub.rss_mib(p) for p in pids)})
    # With five observations the nearest-rank p95 is the sample maximum.
    summary = {}
    for key in rows[0]:
        samples = [round(row[key], 2) for row in rows]
        summary[key] = {"p50": median(samples), "p95": max(samples), "samples": samples}
    print(json.dumps({"backend": "Go" if go else "C", "metrics": summary}), flush=True)


def main(mode):
    configure()
    service_config(mode == "bench-go", False)
    redis_command = ["redis-server", "--bind", hub.HOST, "--save", "", "--appendonly", "no"]
    with (
        MySQLdb.connect(host=hub.HOST, user="seafile", passwd=os.environ["SEAFILE_MYSQL_DB_PASSWORD"],
                        db="seafile-db", autocommit=True) as db,
        hub.child(redis_command, LOG / "redis.log") as redis,
        hub.child([BIN / "notification-server", "-c", CONF, "-l", "-"], LOG / "notify.log") as notification,
    ):
        await_condition(lambda: subprocess.run(["redis-cli", "ping"], capture_output=True).stdout == b"PONG\n", redis)
        await_condition(hub.ping_notification, notification)
        if mode == "handoff":
            handoff(db)
        else:
            benchmark(db, mode == "bench-go")


if __name__ == "__main__":
    main(sys.argv[1])
