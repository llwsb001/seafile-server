package seafserver

import (
	"database/sql"
	"math"
	"strings"

	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
)

// Fixed fragments in the group and share read templates. Data is always bound
// separately. The MySQL schema gives membership and share rows an explicit id.
var mysqlReadFragments = strings.NewReplacer(
	"rowid", "id",
	"json_each(?)", "JSON_TABLE(?, '$[*]' COLUMNS(value BIGINT PATH '$')) AS members",
	"json_each('[' || s.path || ']') part", "JSON_TABLE(CONCAT('[', s.path, ']'), '$[*]' COLUMNS(value BIGINT PATH '$')) AS part",
	"json_each('[' || structure.path || ']')", "JSON_TABLE(CONCAT('[', structure.path, ']'), '$[*]' COLUMNS(value BIGINT PATH '$')) AS parts",
	" AS INTEGER)", " AS SIGNED)",
)

func readSQL(db *sql.DB, query string) string {
	if dbutil.MySQL(db) {
		return mysqlReadFragments.Replace(query)
	}
	return query
}

// Negative limits mean all remaining rows in SQLite. MySQL requires a nonnegative LIMIT.
func pageLimit(limit int) int {
	if limit < 0 {
		return math.MaxInt
	}
	return limit
}
