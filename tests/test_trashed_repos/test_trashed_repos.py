from contextlib import closing
from pathlib import Path
import sqlite3

import pytest
from pysearpc import SearpcError
from seaserv.service import SEAFILE_DATA_DIR
from tests.config import USER
from seaserv import seafile_api as api

def test_trashed_repos(repo):

    #test get_trash_repo_list
    t_start = -1
    t_limit = -1
    t_trash_repos_tmp = api.get_trash_repo_list(t_start, t_limit)
    api.remove_repo(repo.id)
    t_trash_repos = api.get_trash_repo_list(t_start, t_limit)
    assert len(t_trash_repos) == len(t_trash_repos_tmp) + 1
    t_trash_repos_tmp = t_trash_repos

    #test get_trash_repo_owner
    t_owner = api.get_trash_repo_owner(repo.id)
    assert t_owner == USER

    #test restore_repo_from_trash
    t_repo_get = api.get_repo(repo.id)
    assert t_repo_get == None
    api.restore_repo_from_trash(repo.id)
    t_repo_get = api.get_repo(repo.id)
    assert t_repo_get and t_repo_get.repo_id == repo.id

    #test del_repo_from_trash
    api.del_repo_from_trash(repo.id)
    t_trash_repos = api.get_trash_repo_list(t_start, t_limit)
    assert len(t_trash_repos) == len(t_trash_repos_tmp) - 1

    #test get_trash_repos_by_owner
    t_trash_repos_by_owner_tmp = api.get_trash_repos_by_owner(USER)
    api.remove_repo(repo.id)
    t_trash_repos_by_owner = api.get_trash_repos_by_owner(USER)
    assert len(t_trash_repos_by_owner) == len(t_trash_repos_by_owner_tmp) + 1

    #test empty_repo_trash
    api.empty_repo_trash()
    t_trash_repos = api.get_trash_repo_list(t_start, t_limit)
    assert len(t_trash_repos) == 0

    #test empty_repo_trash_by_owner
    t_repo_id = api.create_repo('test_trashed_repos', '', USER, passwd=None)
    api.remove_repo(t_repo_id)
    t_trash_repos_by_owner = api.get_trash_repos_by_owner(USER)
    assert len(t_trash_repos_by_owner) != 0
    api.empty_repo_trash_by_owner(USER)
    t_trash_repos_by_owner = api.get_trash_repos_by_owner(USER)
    assert len(t_trash_repos_by_owner) == 0

@pytest.mark.parametrize(("trigger", "operation", "restored"), [
    ("BEFORE DELETE ON RepoTrash", api.del_repo_from_trash, False),
    ("BEFORE INSERT ON Repo", api.restore_repo_from_trash, True),
    ("BEFORE INSERT ON Branch", api.restore_repo_from_trash, True),
])
def test_sqlite_trash_mutation_rolls_back(repo, trigger, operation, restored):
    path = Path(SEAFILE_DATA_DIR) / "seafile.db"
    if not path.is_file():
        pytest.skip("requires the SQLite core database")

    api.remove_repo(repo.id)
    with closing(sqlite3.connect(path)) as db:
        db.execute(f"CREATE TRIGGER fail_trash_change {trigger} WHEN "
                   f"{'OLD' if 'DELETE' in trigger else 'NEW'}.repo_id = '{repo.id}' "
                   "BEGIN SELECT RAISE(ABORT, 'injected trash failure'); END")
        try:
            with pytest.raises(SearpcError):
                operation(repo.id)
            for table, expected in (("RepoTrash", 1), ("GarbageRepos", 0), ("Repo", 0)):
                assert db.execute(f"SELECT count(*) FROM {table} WHERE repo_id = ?", (repo.id,)).fetchone() == (expected,)
        finally:
            db.execute("DROP TRIGGER fail_trash_change")

        operation(repo.id)
        assert db.execute("SELECT count(*) FROM RepoTrash WHERE repo_id = ?", (repo.id,)).fetchone() == (0,)
        assert db.execute("SELECT count(*) FROM Repo WHERE repo_id = ?", (repo.id,)).fetchone() == (int(restored),)
