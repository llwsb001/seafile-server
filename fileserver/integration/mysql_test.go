package integration

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/haiwen/seafile-server/fileserver/commitmgr"
	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
	"github.com/haiwen/seafile-server/fileserver/internal/seafserver"
	"github.com/haiwen/seafile-server/fileserver/option"
	"github.com/haiwen/seafile-server/fileserver/repomgr"
	"github.com/haiwen/seafile-server/fileserver/searpc"
)

const bin = "/instance/version/seafile/bin/"
const data = "/instance/seafile-data"
const conf = "/instance/conf"
const socket = "/instance/version/runtime/seafile.sock"

func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(bin+name, append([]string{"-F", conf, "-d", data, "-c", "/instance/ccnet"}, args...)...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd
}

func waitFor(t *testing.T, description string, ready func() bool) {
	t.Helper()
	until := time.Now().Add(12 * time.Second)
	for time.Now().Before(until) {
		if ready() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func start(t *testing.T) (*searpc.Client, func()) {
	t.Helper()
	cmd := command("seafile-controller", "-f")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Error(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(stop)
	waitFor(t, "fileserver", func() bool {
		rsp, err := http.Get("http://127.0.0.1:8082/protocol-version")
		if err != nil {
			return false
		}
		defer rsp.Body.Close()
		return rsp.StatusCode == 200
	})
	return searpc.Init(socket, seafserver.RPCService, 0), stop
}

// TestMySQLInstallation only runs inside the disposable database container created by ci/test-go-mysql.sh.
func TestMySQLInstallation(t *testing.T) {
	if os.Getenv("SEAFILE_GO_MYSQL_TEST") != "1" {
		t.Skip("run bash ci/test-go-mysql.sh")
	}
	t.Setenv("JWT_PRIVATE_KEY", "isolated-integration-test")
	t.Setenv("SEAFILE_LOG_TO_STDOUT", "true")
	for _, dir := range []string{conf, "/instance/ccnet", data + "/tmpfiles", data + "/storage", "/instance/staged-import"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := `[database]
type=mysql
user=seafile
host=127.0.0.1
db_name=seafile-db
[quota]
default=1GB
[fileserver]
use_go_fileserver=true
host=127.0.0.1
port=8082
`
	if err := os.WriteFile(filepath.Join(conf, "seafile.conf"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	opt, err := option.ReadDBOption(conf)
	if err != nil {
		t.Fatal(err)
	}
	db, err := dbutil.OpenMySQL(ctx, opt, opt.SeafileDbName, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := command("seafile-controller", "-t").Run(); err != nil {
		t.Fatal(err)
	}
	invalid := command("seafile-controller", "-t")
	invalid.Env = append(os.Environ(), "SEAFILE_MYSQL_DB_CCNET_DB_NAME=seafile-db")
	if err := invalid.Run(); err == nil {
		t.Fatal("preflight accepted missing identity schema")
	}
	var tables int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='GoFileWriteQueue'").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("preflight created queue: %d %v", tables, err)
	}
	baseline := os.Getenv("SEAFILE_MYSQL_C_BINARY")
	var legacyID string
	if baseline != "" {
		legacyID = legacyRoundtrip(t, baseline, "", "", "")
	}
	startNotifications(t)
	client, stop := start(t)
	call := func(method string, args ...any) any {
		t.Helper()
		value, err := client.Call(method, args...)
		if err != nil || value == float64(-1) {
			t.Fatalf("%s failed: %v, %v", method, value, err)
		}
		return value
	}
	list := func(method string, args ...any) {
		t.Helper()
		if items, ok := call(method, args...).([]any); !ok || len(items) == 0 {
			t.Fatalf("%s returned no rows", method)
		}
	}
	if legacyID != "" {
		cFile := call("seafile_get_file_id_by_path", legacyID, "/before.txt")
		if cFile == nil {
			t.Fatal("missing C file")
		}
		token := call("seafile_web_get_access_token", legacyID, cFile, "download", "legacy@example.test", 0).(string)
		rsp, err := http.Get("http://127.0.0.1:8082/files/" + token + "/before.txt")
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(rsp.Body)
		rsp.Body.Close()
		if err != nil || rsp.StatusCode != 200 || string(contents) != "data from C" {
			t.Fatalf("C file contents: %v, HTTP %d", err, rsp.StatusCode)
		}
		if call("check_permission", legacyID, "reader@example.test") != "r" {
			t.Fatal("C share missing")
		}
		call("seafile_post_empty_file", legacyID, "/", "after.txt", "legacy@example.test")
	}
	// The upstream Go integration tests use fixed /root paths.
	if err := os.MkdirAll("/root/conf", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(data, "/root/conf/seafile-data"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(socket), "/root/runtime"); err != nil {
		t.Fatal(err)
	}
	for _, suite := range []string{"searpc", "repomgr"} {
		output, err := exec.Command(bin+suite+".test", "-test.v").CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", suite, err, output)
		}
		t.Logf("%s: %s", suite, output)
	}
	const owner = "owner@example.test"
	const member = "member@example.test"
	const guest = "guest@example.test"
	call("add_emailuser", owner, "test-only", 0, 1)
	call("add_emailuser", member, "test-only", 0, 1)
	call("validate_emailuser", owner, "test-only")
	group := call("create_group", "部门", member, "", -1)
	list("get_groups", member, 1)
	list("get_ancestor_groups", group)
	list("get_descendants_groups", group)
	list("get_members_with_prefix", group, "mem")
	if call("check_group_staff", group, member, 1) != float64(1) {
		t.Fatal("group staff lost")
	}
	org := call("create_org", "Example", "example", guest)
	call("create_org_group", org, "org group", guest, -1)
	list("get_org_groups", org, -1, -1)
	call("remove_org", org)
	repo := call("seafile_create_repo", "项目", "", owner, nil, 2).(string)
	encrypted := call("seafile_create_repo", "加密", "", owner, "secret", 2).(string)
	call("seafile_set_passwd", encrypted, owner, "secret")
	issueDeviceToken := func(user string) string {
		t.Helper()
		value := call("seafile_generate_repo_token", encrypted, user).(string)
		if _, err := db.Exec("INSERT INTO RepoTokenPeerInfo(token,peer_id) VALUES (?,?)", value, strings.Repeat("a", 40)); err != nil {
			t.Fatal(err)
		}
		return value
	}
	checkRevoked := func(token string) {
		t.Helper()
		var count int
		if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM RepoUserToken WHERE token=?) + (SELECT COUNT(*) FROM RepoTokenPeerInfo WHERE token=?)", token, token).Scan(&count); err != nil || count != 0 {
			t.Fatalf("retained device records: %d, %v", count, err)
		}
	}
	previous := issueDeviceToken(owner)
	unpaired := call("seafile_generate_repo_token", encrypted, owner).(string)
	call("seafile_upgrade_repo_pwd_hash_algorithm", encrypted, owner, "secret", "pbkdf2_sha256", "")
	checkRevoked(previous)
	checkRevoked(unpaired)
	call("seafile_set_passwd", encrypted, owner, "secret")
	list("seafile_list_owned_repos", owner, 0, -1, -1)
	list("seafile_search_repos_by_name", "项目")
	if call("check_permission", repo, guest) != nil {
		t.Fatal("unexpected access")
	}
	call("seafile_group_share_repo", repo, group, owner, "r")
	if call("check_permission", repo, member) != "r" {
		t.Fatal("group access missing")
	}
	list("get_group_repos_by_user", member)
	call("seafile_add_share", repo, owner, guest, "rw")
	list("seafile_list_share_repos", owner, "from_email", -1, -1)
	if call("check_permission", repo, guest) != "rw" {
		t.Fatal("user access missing")
	}
	testUploadPaths(t, db, client, repo)
	if got := call("get_user_quota", owner); got != float64(option.GB) {
		t.Fatalf("default RPC quota: %v", got)
	}
	syncToken := call("seafile_generate_repo_token", repo, owner).(string)
	req, err := http.NewRequest("GET", "http://127.0.0.1:8082/repo/"+repo+"/quota-check?delta=1000000000", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Seafile-Repo-Token", syncToken)
	check, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	check.Body.Close()
	if check.StatusCode != 443 {
		t.Fatalf("expected default quota rejection, HTTP %d", check.StatusCode)
	}
	call("seafile_delete_repo_token", repo, syncToken, owner)
	call("set_user_quota", owner, 10485760)
	if call("get_user_quota", owner) != float64(10485760) {
		t.Fatal("quota mismatch")
	}
	upload := call("seafile_web_get_access_token", repo, "{\"parent_dir\":\"/\"}", "upload", owner, 0).(string)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("parent_dir", "/"); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "roundtrip.txt")
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("MySQL Seafile\n"), 4096)
	if _, err := part.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post("http://127.0.0.1:8082/upload-api/"+upload, form.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	file := call("seafile_get_file_id_by_path", repo, "/roundtrip.txt")
	download := call("seafile_web_get_access_token", repo, file, "download", owner, 0).(string)
	resp, err = http.Get("http://127.0.0.1:8082/files/" + download + "/roundtrip.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || !bytes.Equal(got, payload) {
		t.Fatalf("download: %v, HTTP %d, %d bytes", err, resp.StatusCode, len(got))
	}
	if err := command("seafserv-gc", "-D", repo).Run(); err == nil {
		t.Fatal("maintenance overlapped live writers")
	}
	call("seafile_post_dir", repo, "/", "docs", owner)
	call("seafile_post_empty_file", repo, "/docs", "记录.txt", owner)
	view := call("create_virtual_repo", repo, "/docs", "docs", "", owner, "")
	if call("seafile_get_file_id_by_path", view, "/记录.txt") == nil {
		t.Fatal("virtual view empty")
	}
	if os.Getenv("SEAFILE_TEST_FUSE") == "1" {
		if legacyID != "" {
			call("add_emailuser", "legacy@example.test", "test-only", 0, 1)
		}
		testFuseMount(t, owner, repo, legacyID, payload)
	}
	token := call("seafile_generate_repo_token", repo, owner)
	list("seafile_list_repo_tokens", repo)
	call("seafile_delete_repo_token", repo, token, owner)
	call("set_repo_history_limit", repo, 7)
	call("clean_up_repo_history", repo, 7)
	call("seafile_repo_set_access_property", repo, "private")
	if result, err := client.Call("update_emailuser_id", owner, member); err == nil && result != float64(-1) {
		t.Fatal("duplicate account rename succeeded")
	}
	if call("seafile_get_repo_owner", repo) != owner {
		t.Fatal("failed cross-schema rename leaked")
	}
	call("update_emailuser_id", owner, "new@example.test")
	if call("seafile_get_repo_owner", repo) != "new@example.test" {
		t.Fatal("cross-schema rename missing")
	}
	waitFor(t, "queue", func() bool {
		jobs, err := seafserver.PendingFileWrites(ctx, db)
		return err == nil && len(jobs) == 0
	})
	stop()
	if _, err := db.Exec("INSERT INTO GoFileWriteQueue(repo_id,head_id) SELECT repo_id,commit_id FROM Branch WHERE repo_id=? AND name='master'", repo); err != nil {
		t.Fatal(err)
	}
	client, stop = start(t)
	waitFor(t, "recovered jobs", func() bool {
		jobs, err := seafserver.PendingFileWrites(ctx, db)
		return err == nil && len(jobs) == 0
	})
	if call("seafile_get_file_id_by_path", repo, "/docs/记录.txt") == nil {
		t.Fatal("file missing after restart")
	}
	previous = issueDeviceToken("new@example.test")
	call("seafile_destroy_repo", encrypted)
	call("restore_repo_from_trash", encrypted)
	checkRevoked(previous)
	if call("seafile_get_repo", encrypted) == nil {
		t.Fatal("missing restored repository")
	}
	stop()
	unused := filepath.Join(data, "storage", "blocks", repo, "aa", strings.Repeat("b", 38))
	if err := os.MkdirAll(filepath.Dir(unused), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unused, []byte("orphan"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, check := range []*exec.Cmd{command("seaf-fsck", repo), command("seafserv-gc", "-D", repo)} {
		if err := check.Run(); err != nil {
			t.Fatalf("%s: %v", check.Path, err)
		}
	}
	if _, err := os.Stat(unused); err != nil {
		t.Fatalf("dry run removed block: %v", err)
	}
	for _, check := range []*exec.Cmd{command("seafserv-gc", repo), command("seafserv-gc", "-r"), command("seaf-fsck", repo)} {
		if err := check.Run(); err != nil {
			t.Fatalf("%s: %v", check.Path, err)
		}
	}
	if _, err := os.Stat(unused); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("GC did not remove orphan: %v", err)
	}
	if legacyID != "" {
		legacyRoundtrip(t, baseline, legacyID, repo, file.(string))
	}
	testConcurrentPublish(t, db)
	if _, err := os.Stat(data + "/seafile.db"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected SQLite database")
	}
}

func testFuseMount(t *testing.T, owner, repo, legacy string, payload []byte) {
	t.Helper()
	mount := t.TempDir()
	if err := command("seaf-fuse", "-o", "ro", "-l", "-", mount).Run(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := syscall.Unmount(mount, 0); err != nil {
			t.Error(err)
		}
	}()
	children, err := os.ReadDir(filepath.Join(mount, owner))
	if err != nil || len(children) != 1 || children[0].Name() != repo+"_项目" {
		t.Fatalf("unexpected library listing: %v, %v", children, err)
	}
	root := filepath.Join(mount, owner, repo+"_项目")
	check := func(path string, want []byte) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("mounted read %s: %d bytes, %v", path, len(got), err)
		}
	}
	check(filepath.Join(root, "roundtrip.txt"), payload)
	check(filepath.Join(root, "docs", "记录.txt"), nil)
	if legacy != "" {
		check(filepath.Join(mount, "legacy@example.test", legacy+"_legacy", "before.txt"), []byte("data from C"))
	}
	if err := os.WriteFile(filepath.Join(root, "new"), nil, 0600); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("expected a read-only mount, got %v", err)
	}
	t.Log("seaf-fuse: verified MySQL library listing, mounted reads and write rejection")
}

func startNotifications(t *testing.T) {
	t.Helper()
	cmd := exec.Command(bin+"notification-server", "-c", conf)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() })
	waitFor(t, "notification server", func() bool {
		rsp, err := http.Get("http://127.0.0.1:8083/ping")
		if err != nil {
			return false
		}
		defer rsp.Body.Close()
		return rsp.StatusCode == 200
	})
	t.Setenv("ENABLE_NOTIFICATION_SERVER", "true")
	t.Setenv("INNER_NOTIFICATION_SERVER_URL", "http://127.0.0.1:8083")
}

// Use a separate Unix socket so a stale listener cannot satisfy the handoff check.
func legacyRoundtrip(t *testing.T, binary, repo, goRepo, goFile string) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(binary, "-c", "/instance/ccnet", "-d", data, "-F", conf, "-p", dir, "-f", "-l", "-")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "ENABLE_NOTIFICATION_SERVER=false", "ENABLE_GO_FILESERVER=true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Signal(syscall.SIGTERM); _ = cmd.Wait() }()
	path := filepath.Join(dir, "seafile.sock")
	waitFor(t, "C core", func() bool {
		c, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			return false
		}
		c.Close()
		return true
	})
	rpc := searpc.Init(path, seafserver.RPCService, 0)
	const owner = "legacy@example.test"
	file := "before.txt"
	if repo == "" {
		id, err := rpc.Call("seafile_create_repo", "legacy", "", owner, nil, 2, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		repo = id.(string)
		if err := os.WriteFile("/instance/staged-import/legacy", []byte("data from C"), 0600); err != nil {
			t.Fatal(err)
		}
		if val, err := rpc.Call("seafile_post_file", repo, "/instance/staged-import/legacy", "/", file, owner); err != nil || val != float64(0) {
			t.Fatalf("C import: %v %v", val, err)
		}
		if val, err := rpc.Call("seafile_add_share", repo, owner, "reader@example.test", "r"); err != nil || val != float64(0) {
			t.Fatalf("C share: %v %v", val, err)
		}
		t.Logf("C wrote %s", file)
		return repo
	} else {
		if got, err := rpc.Call("seafile_get_file_id_by_path", goRepo, "/roundtrip.txt"); err != nil || got != goFile {
			t.Fatalf("Go upload in C: %v %v", got, err)
		}
		if got, err := rpc.Call("check_permission", goRepo, "guest@example.test"); err != nil || got != "rw" {
			t.Fatalf("Go share in C: %v %v", got, err)
		}
		id, err := rpc.Call("seafile_get_file_id_by_path", repo, "/after.txt")
		if err != nil || id == nil {
			t.Fatalf("C did not read Go file: %v", err)
		}
		file = "resumed.txt"
	}
	if val, err := rpc.Call("seafile_post_empty_file", repo, "/", file, owner); err != nil || val != float64(0) {
		t.Fatalf("C write: %v %v", val, err)
	}
	t.Logf("C wrote %s", file)
	return repo
}

func testUploadPaths(t *testing.T, db *sql.DB, rpc *searpc.Client, repo string) {
	t.Helper()
	repomgr.Init(db)
	option.DBOpTimeout = 5 * time.Second
	temp := filepath.Join(t.TempDir(), "chunk")
	if err := os.WriteFile(temp, []byte("part"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := repomgr.AddUploadTmpFile(repo, "Report", temp); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path   string
		offset float64
		temp   string
	}{
		{"/report", 0, ""}, {"Report", 4, temp}, {"/Report", 4, temp},
	} {
		got, err := rpc.Call("seafile_get_upload_tmp_file_offset", repo, tc.path, 0)
		if err != nil || got != tc.offset {
			t.Fatalf("offset %s: %v %v", tc.path, got, err)
		}
		if path, err := repomgr.GetUploadTmpFile(repo, tc.path); err != nil || path != tc.temp {
			t.Fatalf("partial file %s: %s %v", tc.path, path, err)
		}
	}
	if err := repomgr.DelUploadTmpFile(repo, "report"); err != nil {
		t.Fatal(err)
	}
	if path, err := repomgr.GetUploadTmpFile(repo, "Report"); err != nil || path != temp {
		t.Fatalf("lost other partial file: %s %v", path, err)
	}
	if err := repomgr.DelUploadTmpFile(repo, "Report"); err != nil {
		t.Fatal(err)
	}
}

func testConcurrentPublish(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	const id = "6696cb36-a2bb-403a-b2cb-079fa3c179ac"
	initial := strings.Repeat("1", 40)
	if _, err := db.Exec("INSERT INTO Branch(name,repo_id,commit_id) VALUES('master',?,?)", id, initial); err != nil {
		t.Fatal(err)
	}
	changed := make(chan error, 2)
	barrier := make(chan struct{})
	for _, digit := range []string{"2", "3"} {
		go func() {
			<-barrier
			next := &commitmgr.Commit{RepoID: id, CommitID: strings.Repeat(digit, 40), RepoName: digit}
			_, err := seafserver.PublishBranch(ctx, db, initial, next, id, nil)
			changed <- err
		}()
	}
	close(barrier)
	first, second := <-changed, <-changed
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, seafserver.ErrSQLiteBranchChanged) {
		t.Fatalf("head CAS: %v, %v", first, second)
	}
	var head, name string
	if err := db.QueryRow("SELECT b.commit_id,i.name FROM Branch b JOIN RepoInfo i USING(repo_id) WHERE b.repo_id=?", id).Scan(&head, &name); err != nil || head != strings.Repeat(name, 40) {
		t.Fatalf("metadata/head mismatch: %s %s %v", head, name, err)
	}
	// A metadata failure after the branch UPDATE must roll back both writes.
	invalid := &commitmgr.Commit{RepoID: id, CommitID: initial, RepoName: strings.Repeat("x", 256)}
	if _, err := seafserver.PublishBranch(ctx, db, head, invalid, id, nil); err == nil {
		t.Fatal("unexpected metadata success")
	}
	var persisted string
	if err := db.QueryRow("SELECT commit_id FROM Branch WHERE repo_id=?", id).Scan(&persisted); err != nil || persisted != head {
		t.Fatalf("rollback: %s, %v", persisted, err)
	}
	stale := "old-generation"
	_, err := seafserver.PublishBranch(ctx, db, head, &commitmgr.Commit{RepoID: id, CommitID: initial}, id, &stale)
	if !errors.Is(err, seafserver.ErrGCChanged) {
		t.Fatalf("stale upload: %v", err)
	}
}
