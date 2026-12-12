package dbutil

import (
	"context"
	"strings"
	"testing"

	"github.com/haiwen/seafile-server/fileserver/option"
)

func TestRejectInvalidOptionsBeforeDial(t *testing.T) {
	for _, tc := range []struct {
		db      string
		options option.DBOption
		want    string
	}{
		{"bad.name", option.DBOption{Port: 3306}, "name"},
		{"core", option.DBOption{Port: 65536}, "port"},
		{"core", option.DBOption{Port: 3306, Charset: "utf8mb4;"}, "character set"},
		{"core", option.DBOption{Port: 3306, UseTLS: true}, "ca_path"},
	} {
		tc.options.Password = "private-test-value"
		db, err := OpenMySQL(context.Background(), &tc.options, tc.db, true)
		if db != nil {
			db.Close()
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), tc.options.Password) {
			t.Fatalf("expected %s error without credentials, got %v", tc.want, err)
		}
	}
}
