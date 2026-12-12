package option

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMySQLCoreSelection(t *testing.T) {
	before, flag := DBType, mysqlGoCore
	t.Cleanup(func() { DBType, mysqlGoCore = before, flag })
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "seafile.conf"), []byte("[database]\ntype=mysql\nport=3307\ndb_name=core\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEAFILE_MYSQL_DB_HOST", "localhost")
	t.Setenv("SEAFILE_MYSQL_DB_USER", "user")
	t.Setenv("SEAFILE_MYSQL_DB_PASSWORD", "fixture")
	t.Setenv("SEAFILE_MYSQL_DB_PORT", "")
	t.Setenv("SEAFILE_MYSQL_DB_SEAFILE_DB_NAME", "")
	t.Setenv("SEAFILE_GO_CORE", "")
	opt, err := LoadDBOption(dir)
	if err != nil || UsesGoCore() || opt.Port != 3307 || opt.SeafileDbName != "core" {
		t.Fatalf("legacy MySQL configuration: %v", err)
	}
	t.Setenv("SEAFILE_GO_CORE", "true")
	t.Setenv("SEAFILE_MYSQL_DB_PORT", "3308")
	t.Setenv("SEAFILE_MYSQL_DB_SEAFILE_DB_NAME", "override")
	opt, err = LoadDBOption(dir)
	if err != nil || !UsesGoCore() || opt.Port != 3308 || opt.SeafileDbName != "override" {
		t.Fatalf("Go MySQL configuration: %v", err)
	}
	t.Setenv("SEAFILE_MYSQL_DB_PORT", "65536")
	if _, err := ReadDBOption(dir); err == nil {
		t.Fatal("accepted invalid port")
	}
}
