#!/usr/bin/env -S uv run --no-project
"""在无网络、无主机挂载的容器内回放 SQLite v0 库。

镜像取自 seafile-compat-tests 的 ci/SQLiteFileserver.Dockerfile，构建目标 baseline。
用 SEAFILE_V0_C_IMAGE 指定镜像，再执行 uv run --no-project ci/test-go-v0.py。
"""

from contextlib import closing, contextmanager, ExitStack
from hashlib import sha1, shake_256
import http.client
import json
import os
from pathlib import Path
import secrets
import socket
import sqlite3
import struct
import subprocess
import sys
from tempfile import TemporaryDirectory
import time


C_REVISION = "fa46d4c43a9a23ff2f70acf92c14e6cb28955664"
C_SERVER = "/opt/seafile/bin/seaf-server"
C_SOURCE = Path("/opt/seafile-src/seafile-server")
OWNER = "owner@example.test"
ZERO = "0" * 40
REFERENCE, RPC, WEB, ROUNDTRIP = (f"0abbbe55-c591-46ff-9d59-b79035a6aed{i}" for i in range(4))
DB = Path("data/seafile.db")
STAGING = Path("staged-import")
MIB = 1 << 20


def run_in_docker():
    source = Path(__file__).resolve()
    os.chdir(source.parents[1])
    image = os.getenv("SEAFILE_V0_C_IMAGE", "seafile-mysql-compat:fa46d4c")
    arch = subprocess.check_output(["docker", "image", "inspect", "--format", "{{.Architecture}}", image],
                                   text=True).strip()
    print(f"C image={image}, linux/{arch}", flush=True)
    with TemporaryDirectory() as directory:
        stage = Path(directory)
        for target, package in (("core", "./cmd/seafserver"), ("http", ".")):
            subprocess.run(["go", "-C", "fileserver", "build", "-mod=readonly", "-o", stage / target, package],
                           env=os.environ | dict(GOOS="linux", GOARCH=arch, CGO_ENABLED="0"), check=True)
        cid = subprocess.check_output(["docker", "run", "-d", "--rm", "--network", "none",
                                       image, "sleep", "240"], text=True).strip()
        try:
            subprocess.run(["docker", "cp", stage, cid + ":/v0"], check=True)
            subprocess.run(["docker", "cp", source, cid + ":/v0/test.py"], check=True)
            subprocess.run(["docker", "exec", cid, "python3", "-u", "/v0/test.py", "--container"],
                           check=True, timeout=180)
        finally:
            subprocess.run(["docker", "stop", "-t", "1", cid], stdout=subprocess.DEVNULL)


def object_path(kind, repo, oid):
    return Path("data/storage") / kind / repo / oid[:2] / oid[2:]


def commit(repo, root, description, timestamp, parent=None):
    # 与兼容仓库 v8 的空根生成方式一致。时间和描述用于区分手工生成的两个提交。
    payload = b"\0".join([root.encode(), ZERO.encode(), OWNER.encode(), description.encode(), b""])
    oid = sha1(payload + struct.pack(">Q", timestamp)).hexdigest()
    return dict(commit_id=oid, repo_id=repo, repo_name="v0", repo_desc="v0 handover", version=0,
                root_id=root, creator=ZERO, creator_name=OWNER, description=description,
                ctime=timestamp, parent_id=parent, second_parent_id=None)


def prepare():
    schemas = {"seafile": DB, "config": Path("ccnet/misc/config.db"),
               "groupmgr": Path("ccnet/GroupMgr/groupmgr.db"), "user": Path("ccnet/PeerMgr/usermgr.db"),
               "org": Path("ccnet/OrgMgr/orgmgr.db")}
    for name, path in schemas.items():
        path.parent.mkdir(parents=True)
        with closing(sqlite3.connect(path)) as db:
            db.executescript((C_SOURCE / "scripts/sql/sqlite" / f"{name}.sql").read_text())
    with closing(sqlite3.connect(DB)) as db, db:
        for repo in (REFERENCE, RPC, WEB, ROUNDTRIP):
            initial = commit(repo, ZERO, "v0 fixture", 1700000000)
            oid = initial["commit_id"]
            path = object_path("commits", repo, oid)
            path.parent.mkdir(parents=True)
            path.write_text(json.dumps(initial))
            db.execute("INSERT INTO Repo VALUES (?)", (repo,))
            db.execute("INSERT INTO RepoOwner VALUES (?, ?)", (repo, OWNER))
            db.execute("INSERT INTO RepoHead VALUES (?, 'master')", (repo,))
            db.execute("INSERT INTO Branch VALUES ('master', ?, ?)", (repo, oid))
            db.execute("INSERT INTO RepoInfo(repo_id, name, update_time, version, is_encrypted, last_modifier)"
                       " VALUES (?, 'v0', ?, 0, 0, ?)", (repo, initial["ctime"], OWNER))
    Path("data/library-template").mkdir()
    STAGING.mkdir(mode=0o700)
    (STAGING / "seed.txt").write_bytes(b"written by C\n")
    (STAGING / "payload.bin").write_bytes(shake_256(b"seafile-v0").digest(26 * MIB + 17))


def head(repo):
    with closing(sqlite3.connect(DB)) as db:
        oid, version = db.execute("SELECT commit_id, version FROM Branch JOIN RepoInfo USING(repo_id)"
                                  " WHERE Branch.name = 'master' AND repo_id = ?",
                                  (repo,)).fetchone()
    value = json.loads(object_path("commits", repo, oid).read_bytes())
    assert value["repo_id"] == repo and value["commit_id"] == oid
    assert version == value.get("version", 0) == 0, (repo, version, value.get("version"))
    return value


@contextmanager
def process(args):
    child = subprocess.Popen(args, env=os.environ | {"JWT_PRIVATE_KEY": secrets.token_hex(32)})
    try:
        yield child
    finally:
        child.terminate()
        try:
            child.wait(timeout=5)
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()


def wait_for(child, address):
    for _ in range(200):
        if child.poll() is not None:
            raise RuntimeError(f"{child.args[0]} 启动失败，退出码 {child.returncode}")
        with socket.socket(socket.AF_UNIX if isinstance(address, str) else socket.AF_INET) as probe:
            if probe.connect_ex(address) == 0:
                return
        time.sleep(0.05)
    raise TimeoutError(f"{child.args[0]} 未就绪")


@contextmanager
def server(go=False):
    from seafile.rpcclient import SeafServerThreadedRpcClient

    print("Starting", "Go" if go else "C")
    Path("seafile.conf").write_text("[database]\ntype = sqlite\n[fileserver]\nport = 8082\n"
                                    f"use_go_fileserver = {str(go).lower()}\nfixed_block_size = 1\n")
    with ExitStack() as stack:
        pipe = stack.enter_context(TemporaryDirectory())
        common = ["-F", os.getcwd(), "-c", Path("ccnet").resolve(), "-d", Path("data").resolve(), "-p", pipe]
        cmd = ["/v0/core", "--enable-management-rpcs"] if go else [C_SERVER, "-l", "-"]
        core = stack.enter_context(process([*cmd, "-f", *common]))
        endpoint = f"{pipe}/seafile.sock"
        wait_for(core, endpoint)
        files = stack.enter_context(process(["/v0/http", *common, "-l", "-"])) if go else core
        wait_for(files, ("127.0.0.1", 8082))
        yield SeafServerThreadedRpcClient(endpoint)


def http_call(method, path, body=None, headers=None):
    with closing(http.client.HTTPConnection("127.0.0.1", 8082, timeout=30)) as conn:
        conn.request(method, path, body=body, headers=headers or {})
        response = conn.getresponse()
        content = response.read()
        assert response.status == 200, (method, response.status, content[:80])
        return content


def download(api, repo, name, parent="/docs/"):
    oid = api.get_file_id_by_path(repo, parent + name)
    token = api.web_get_access_token(repo, oid, "download", OWNER, 0)
    assert http_call("GET", f"/files/{token}/{name}") == (STAGING / name).read_bytes(), name


def multipart(path, fields, name=None):
    body = b"".join(f'--v0\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode()
                    for key, value in fields.items())
    if name:
        body += (f'--v0\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\n'
                 'Content-Type: application/octet-stream\r\n\r\n').encode() + (STAGING / name).read_bytes() + b'\r\n'
    return http_call("POST", path, body + b"--v0--\r\n", {"Content-Type": "multipart/form-data; boundary=v0"})


def upload(api, repo, name, relative=""):
    token = api.web_get_access_token(repo, '{"parent_dir":"/docs"}', "upload", OWNER, 0)
    fields = {"parent_dir": "/docs"}
    if relative:
        fields["relative_path"] = relative
    raw = multipart(f"/upload-api/{token}?ret-json=1", fields, name)
    path = str(Path("/docs") / relative / name)
    assert json.loads(raw)[0]["id"] == api.get_file_id_by_path(repo, path)


def block_update(api):
    # 客户端提交已有块，按给定列表写入，保留重复块。
    seed = (STAGING / "seed.txt").read_bytes()
    digest = sha1(seed).digest()
    copied = (STAGING / "payload.bin").stat().st_size + len(seed)
    # 先等复制任务出队，防止它顺带刷新后续 HTTP 提交的统计。
    wait_for_stats({ROUNDTRIP: (head(ROUNDTRIP)["commit_id"], copied, 2)})
    for count, op in ((2, "upload-blks-api"), (3, "update-blks-api")):
        token = api.web_get_access_token(ROUNDTRIP, '{"parent_dir":"/"}', op, OWNER, 0)
        fields = ({"parent_dir": "/", "file_name": "parts.bin"} if count == 2 else {"target_file": "/parts.bin"})
        size = len(seed) * count
        fields.update(file_size=size, blockids=json.dumps([digest.hex()] * count))
        raw = multipart(f"/{op}/{token}?commitonly=1", fields)
        oid = sha1(digest * count).hexdigest()
        assert raw.decode().strip('"') == api.get_file_id_by_path(ROUNDTRIP, "/parts.bin") == oid
        assert object_path("fs", ROUNDTRIP, oid).read_bytes() == struct.pack(">IQ", 1, size) + digest * count
        wait_for_stats({ROUNDTRIP: (head(ROUNDTRIP)["commit_id"], copied + size, 3)})
    (STAGING / "parts.bin").write_bytes(seed * 3)


def post(api, repo, name):
    path = str((STAGING / name).resolve())
    assert api.post_file(repo, path, "/docs", name, OWNER) == 0


def inspect_tree(api, repo):
    root = head(repo)["root_id"]
    docs = api.get_dir_id_by_path(repo, "/docs")
    file_id = api.get_file_id_by_path(repo, "/docs/payload.bin")
    raw = object_path("fs", repo, file_id).read_bytes()
    content = (STAGING / "payload.bin").read_bytes()
    assert struct.unpack(">IQ", raw[:12]) == (1, len(content))
    assert sha1(raw[12:]).hexdigest() == file_id
    lengths = []
    offset = 0
    for start in range(12, len(raw), 20):
        digest = raw[start:start + 20]
        block = object_path("blocks", repo, digest.hex()).read_bytes()
        assert sha1(block).digest() == digest and block == content[offset:offset + len(block)]
        lengths.append(len(block))
        offset += len(block)
    label = {REFERENCE: "C", RPC: "RPC", WEB: "HTTP", ROUNDTRIP: "v0->v1->v0"}[repo]
    print(f"{label} file={file_id} root={root} blocks={lengths}")
    # 锁定基线向量依次命中 Rabin、最大块长和尾块，排除退回固定分块的情况。
    assert offset == len(content) and lengths == [7984875, 10485760, 8792358]
    return [(oid, object_path("fs", repo, oid).read_bytes()) for oid in (root, docs, file_id)]


def merge(api, base, empty, expected):
    # 从同一个 C 基线分叉。远端删除 seed，本地新增 payload，两个修改都在 docs 下。
    local = head(WEB)["commit_id"]
    remote = commit(WEB, empty, "Deleted seed", int(time.time()), base)
    oid = remote["commit_id"]
    headers = {"Seafile-Repo-Token": api.generate_repo_token(WEB, OWNER)}
    url = f"/repo/{WEB}/commit/"
    http_call("PUT", url + oid, json.dumps(remote), headers)
    http_call("PUT", url + "HEAD?head=" + oid, headers=headers)
    merged = head(WEB)
    assert (merged["parent_id"], merged["second_parent_id"]) == (local, oid)
    assert inspect_tree(api, WEB) == expected


def overwrite(api, file_id):
    from pysearpc import SearpcError

    # SQLite 在分支更新后拒绝 RepoInfo 更新，回滚后仍须能按原 head 覆盖。
    api.copy_file(RPC, "/docs", '["seed.txt"]', RPC, "/", '["copy.bin"]', OWNER, 0, 1)
    before = head(RPC)["commit_id"]
    args = RPC, str((STAGING / "payload.bin").resolve()), "/", "copy.bin", OWNER, before
    with closing(sqlite3.connect(DB)) as db:
        print("Injecting SQLite failure: v0 rollback")
        db.execute("CREATE TRIGGER reject_info BEFORE UPDATE ON RepoInfo "
                   "BEGIN SELECT RAISE(ABORT, 'v0 rollback'); END")
        try:
            api.put_file(*args)
        except SearpcError:
            pass
        else:
            raise AssertionError("分支写入失败时 RPC 未报错")
        db.execute("DROP TRIGGER reject_info")
    assert head(RPC)["commit_id"] == before
    assert api.put_file(*args) == file_id
    assert head(RPC)["parent_id"] == before


def wait_for_stats(expected):
    with closing(sqlite3.connect(DB)) as db:
        for _ in range(100):
            rows = db.execute("SELECT repo_id, s.head_id, s.size, file_count "
                              "FROM RepoSize s JOIN RepoFileCount USING(repo_id) JOIN Branch b USING(repo_id) "
                              "WHERE b.name='master' AND s.head_id=b.commit_id "
                              "AND NOT EXISTS (SELECT 1 FROM GoFileWriteQueue q WHERE q.repo_id=s.repo_id)")
            actual = {repo: (tip, size, count) for repo, tip, size, count in rows if repo in expected}
            if actual == expected:
                print("RepoSize / RepoFileCount", {repo[-4:]: values[1:] for repo, values in actual.items()})
                return
            time.sleep(0.05)
    raise AssertionError((expected, actual))


def replay():
    if not __debug__:
        raise RuntimeError("验收需要开启 Python 断言")
    sys.path.insert(0, str(C_SOURCE / "python"))
    assert f"SQLITE_C_REVISION='{C_REVISION}'" in Path("/opt/ci/sqlite-fileserver.lock").read_text(), "C 基线版本不符"
    print("SQLite C baseline", C_REVISION)
    os.umask(0o077)
    prepare()
    with server() as api:
        # C、Go RPC 和 Go HTTP 用不同库，避免复用对方留下的块或对象。
        for repo in (REFERENCE, RPC, WEB):
            assert api.post_dir(repo, "/", "docs", OWNER) == 0
        empty = head(WEB)["root_id"]
        post(api, REFERENCE, "payload.bin")
        only_payload = inspect_tree(api, REFERENCE)
        for repo in (REFERENCE, RPC, WEB):
            post(api, repo, "seed.txt")
        expected = inspect_tree(api, REFERENCE)
        base = {repo: head(repo)["commit_id"] for repo in (RPC, WEB)}
        payload_id = api.get_file_id_by_path(REFERENCE, "/docs/payload.bin")
        upload(api, REFERENCE, "seed.txt", "new/sub")
        nested = inspect_tree(api, REFERENCE)
    with server(go=True) as api:
        for repo in (RPC, WEB):
            download(api, repo, "seed.txt")
        post(api, RPC, "payload.bin")
        upload(api, WEB, "payload.bin")
        for repo in (RPC, WEB):
            assert head(repo)["parent_id"] == base[repo]
            assert inspect_tree(api, repo) == expected
        modern = api.create_repo("v1", "", OWNER, None, 2, None, None)
        assert api.get_repo(modern).version == 1
        for origin, destination in ((RPC, modern), (modern, ROUNDTRIP)):
            api.copy_file(origin, "/", '["docs"]', destination, "/", '["docs"]', OWNER, 0, 1)
        assert inspect_tree(api, ROUNDTRIP) == expected
        block_update(api)
        merge(api, base[WEB], empty, only_payload)
        upload(api, RPC, "seed.txt", "new/sub")
        assert inspect_tree(api, RPC) == nested
        overwrite(api, payload_id)
        tips = {repo: head(repo)["commit_id"] for repo in (RPC, WEB, ROUNDTRIP)}
        seed = (STAGING / "seed.txt").stat().st_size
        payload = (STAGING / "payload.bin").stat().st_size
        wait_for_stats({RPC: (tips[RPC], 2 * payload + 2 * seed, 4),
                        WEB: (tips[WEB], payload, 1),
                        ROUNDTRIP: (tips[ROUNDTRIP], payload + 4 * seed, 3)})
    with server() as api:
        for repo, initial in base.items():
            assert [e.obj_name for e in api.list_dir_by_path(repo, initial, "/docs")] == ["seed.txt"]
        download(api, modern, "payload.bin")
        download(api, ROUNDTRIP, "parts.bin", "/")
        download(api, RPC, "seed.txt", "/docs/new/sub/")
        for repo, tip in tips.items():
            entries = api.list_dir_by_path(repo, tip, "/docs")
            names = {"payload.bin"} if repo == WEB else {"payload.bin", "seed.txt"}
            if repo == RPC:
                names.add("new")
            assert {entry.obj_name for entry in entries} == names
            download(api, repo, "payload.bin")
            assert api.post_empty_file(repo, "/", "after.txt", OWNER) == 0
            assert api.get_file_id_by_path(repo, "/after.txt") == ZERO
        assert api.get_file_id_by_path(RPC, "/copy.bin") == payload_id
    # C 的统计线程也会写 SQLite。停服后再读分支，避免与其争用数据库锁。
    for repo, tip in tips.items():
        assert head(repo)["parent_id"] == tip
    print("PASS C -> Go -> C: RPC, HTTP, blocks, rollback, copy, recursive merge, stats, history")


if __name__ == "__main__":
    if sys.argv[1:] == ["--container"]:
        with TemporaryDirectory() as tmp:
            os.chdir(tmp)
            replay()
    else:
        run_in_docker()
