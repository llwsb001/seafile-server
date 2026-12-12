package option

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"gopkg.in/ini.v1"
)

// InfiniteQuota indicates that the quota is unlimited.
const InfiniteQuota = -2

// Storage unit.
const (
	KB = 1000
	MB = 1000000
	GB = 1000000000
	TB = 1000000000000
)

var (
	// fileserver options
	Host                   string
	Port                   uint32
	MaxUploadSize          uint64
	FsIdListRequestTimeout int64
	// Block size for indexing uploaded files
	FixedBlockSize uint64
	// Maximum number of goroutines to index uploaded files
	MaxIndexingThreads uint32
	WebTokenExpireTime uint32
	// File mode for temp files
	ClusterSharedTempFileMode uint32
	WindowsEncoding           string
	SkipBlockHash             bool
	FsCacheLimit              int64
	fsCacheCounters           int64
	VerifyClientBlocks        bool
	MaxIndexingFiles          uint32

	// general options
	CloudMode bool

	// notification server
	EnableNotification bool
	NotificationURL    string

	// GROUP options
	GroupTableName string

	// quota options
	DefaultQuota int64

	// redis options
	HasRedisOptions bool
	RedisHost       string
	RedisPasswd     string
	RedisPort       uint32
	RedisExpiry     uint32
	RedisMaxConn    uint32
	RedisTimeout    time.Duration

	// Profile password
	ProfilePassword string
	EnableProfiling bool

	// Go log level
	LogLevel string

	// DB default timeout
	DBOpTimeout time.Duration

	// database
	DBType      string
	mysqlGoCore bool

	// seahub
	SeahubURL     string
	JWTPrivateKey string

	// metric
	NodeName string
)

type DBOption struct {
	User          string
	Password      string
	Host          string
	Port          int
	CcnetDbName   string
	SeafileDbName string
	CaPath        string
	UseTLS        bool
	SkipVerify    bool
	Charset       string
	DBEngine      string
}

func initDefaultOptions() {
	Host = "0.0.0.0"
	Port = 8082
	FixedBlockSize = 1 << 23
	MaxIndexingThreads = 1
	WebTokenExpireTime = 7200
	ClusterSharedTempFileMode = 0600
	DefaultQuota = InfiniteQuota
	FsCacheLimit = 4 << 30
	fsCacheCounters = 0
	VerifyClientBlocks = true
	FsIdListRequestTimeout = -1
	DBOpTimeout = 60 * time.Second
	RedisHost = "127.0.0.1"
	RedisPort = 6379
	RedisExpiry = 24 * 3600
	RedisMaxConn = 100
	RedisTimeout = 1 * time.Second
	MaxIndexingFiles = 10
}

func LoadFileServerOptions(centralDir string) {
	initDefaultOptions()

	seafileConfPath := filepath.Join(centralDir, "seafile.conf")

	opts := ini.LoadOptions{}
	opts.SpaceBeforeInlineComment = true
	config, err := ini.LoadSources(opts, seafileConfPath)
	if err != nil {
		log.Fatalf("Failed to load seafile.conf: %v", err)
	}
	CloudMode = false
	if section, err := config.GetSection("general"); err == nil {
		if key, err := section.GetKey("cloud_mode"); err == nil {
			CloudMode, _ = key.Bool()
		}
	}

	NotificationURL = NotificationURLFromEnv()
	EnableNotification = NotificationURL != ""

	if section, err := config.GetSection("httpserver"); err == nil {
		parseFileServerSection(section)
	}
	if section, err := config.GetSection("fileserver"); err == nil {
		parseFileServerSection(section)
	}

	if section, err := config.GetSection("quota"); err == nil {
		if key, err := section.GetKey("default"); err == nil {
			quotaStr := key.String()
			if configuredGoCore(config.Section("database").Key("type").String()) {
				DefaultQuota = ParseSQLiteDefaultQuota(quotaStr)
			} else {
				DefaultQuota = parseQuota(quotaStr)
			}
		}
	}

	loadCacheOptionFromEnv()

	GroupTableName = os.Getenv("SEAFILE_MYSQL_DB_GROUP_TABLE_NAME")
	if GroupTableName == "" {
		GroupTableName = "Group"
	}

	NodeName = os.Getenv("NODE_NAME")
	if NodeName == "" {
		NodeName = "default"
	}
}

const (
	minFSCacheCounters = 1 << 10
	maxFSCacheCounters = 10_000_000 // Previous fixed value.
)

// FSCacheCounters sizes the frequency sketch independently of cached objects.
// One counter per 2 KiB of effective cache cost budgets about 2 MiB for
// Ristretto's sketch and Bloom filter at the default 1 GiB cost limit.
func FSCacheCounters(maxCost int64) int64 {
	if fsCacheCounters != 0 {
		return fsCacheCounters
	}
	return min(max(maxCost/(2<<10), minFSCacheCounters), maxFSCacheCounters)
}

func parseFileServerSection(section *ini.Section) {
	if key, err := section.GetKey("host"); err == nil {
		Host = key.String()
	}
	if key, err := section.GetKey("port"); err == nil {
		port, err := key.Uint()
		if err == nil {
			Port = uint32(port)
		}
	}
	if key, err := section.GetKey("max_upload_size"); err == nil {
		size, err := key.Uint()
		if err == nil {
			MaxUploadSize = uint64(size) * 1000000
		}
	}
	if key, err := section.GetKey("max_indexing_threads"); err == nil {
		threads, err := key.Uint()
		if err == nil {
			MaxIndexingThreads = uint32(threads)
		}
	}
	if key, err := section.GetKey("fixed_block_size"); err == nil {
		blkSize, err := key.Uint64()
		if err == nil {
			FixedBlockSize = blkSize * (1 << 20)
		}
	}
	if key, err := section.GetKey("web_token_expire_time"); err == nil {
		expire, err := key.Uint()
		if err == nil {
			WebTokenExpireTime = uint32(expire)
		}
	}
	if key, err := section.GetKey("cluster_shared_temp_file_mode"); err == nil {
		fileMode, err := key.Uint()
		if err == nil {
			ClusterSharedTempFileMode = uint32(fileMode)
		}
	}
	if key, err := section.GetKey("enable_profiling"); err == nil {
		EnableProfiling, _ = key.Bool()
	}
	if EnableProfiling {
		if key, err := section.GetKey("profile_password"); err == nil {
			ProfilePassword = key.String()
		} else {
			log.Fatal("password of profiling must be specified.")
		}
	}
	if key, err := section.GetKey("go_log_level"); err == nil {
		LogLevel = key.String()
	}
	if key, err := section.GetKey("fs_cache_limit"); err == nil {
		fsCacheLimit, err := key.Int64()
		if err == nil {
			FsCacheLimit = fsCacheLimit * 1024 * 1024
		}
	}
	// The ratio of physical memory consumption and fs objects is about 4:1,
	// and this part of memory is generally not subject to GC. So the value is
	// divided by 4.
	FsCacheLimit = FsCacheLimit / 4
	if key, err := section.GetKey("fs_cache_counters"); err == nil {
		counters, err := key.Int64()
		if err != nil || counters < minFSCacheCounters || counters > maxFSCacheCounters {
			log.Warnf("fs_cache_counters must be between %d and %d, using automatic sizing", minFSCacheCounters, maxFSCacheCounters)
			fsCacheCounters = 0
		} else {
			fsCacheCounters = counters
		}
	}
	if key, err := section.GetKey("fs_id_list_request_timeout"); err == nil {
		fsIdListRequestTimeout, err := key.Int64()
		if err == nil {
			FsIdListRequestTimeout = fsIdListRequestTimeout
		}
	}
	if key, err := section.GetKey("verify_client_blocks_after_sync"); err == nil {
		VerifyClientBlocks, _ = key.Bool()
	}
	if key, err := section.GetKey("max_indexing_files"); err == nil {
		threads, err := key.Uint()
		if err == nil && threads > 0 {
			MaxIndexingFiles = uint32(threads)
		}
	}
}

func parseQuota(quotaStr string) int64 {
	var quota int64
	var multiplier int64 = GB
	if end := strings.Index(quotaStr, "kb"); end > 0 {
		multiplier = KB
		quotaInt, err := strconv.ParseInt(quotaStr[:end], 10, 0)
		if err != nil {
			return InfiniteQuota
		}
		quota = quotaInt * multiplier
	} else if end := strings.Index(quotaStr, "mb"); end > 0 {
		multiplier = MB
		quotaInt, err := strconv.ParseInt(quotaStr[:end], 10, 0)
		if err != nil {
			return InfiniteQuota
		}
		quota = quotaInt * multiplier
	} else if end := strings.Index(quotaStr, "gb"); end > 0 {
		multiplier = GB
		quotaInt, err := strconv.ParseInt(quotaStr[:end], 10, 0)
		if err != nil {
			return InfiniteQuota
		}
		quota = quotaInt * multiplier
	} else if end := strings.Index(quotaStr, "tb"); end > 0 {
		multiplier = TB
		quotaInt, err := strconv.ParseInt(quotaStr[:end], 10, 0)
		if err != nil {
			return InfiniteQuota
		}
		quota = quotaInt * multiplier
	} else {
		quotaInt, err := strconv.ParseInt(quotaStr, 10, 0)
		if err != nil {
			return InfiniteQuota
		}
		quota = quotaInt * multiplier
	}

	return quota
}

// ParseSQLiteDefaultQuota uses the units accepted by the C core for both databases.
func ParseSQLiteDefaultQuota(value string) int64 {
	digits := strings.TrimLeft(value, " \t\r\n\f\v")
	digitEnd := 0
	if len(digits) > 0 && (digits[0] == '-' || digits[0] == '+') {
		digitEnd++
	}
	digitStart := digitEnd
	for digitEnd < len(digits) && digits[digitEnd] >= '0' && digits[digitEnd] <= '9' {
		digitEnd++
	}
	quota, suffix := int64(0), value
	if digitEnd > digitStart {
		var err error
		quota, err = strconv.ParseInt(digits[:digitEnd], 10, 64)
		if err != nil || quota == math.MinInt64 || quota == math.MaxInt64 {
			return InfiniteQuota
		}
		suffix = digits[digitEnd:]
	}
	switch strings.ToLower(suffix) {
	case "k", "kb":
		return quota * KB
	case "m", "mb":
		return quota * MB
	case "", "g", "gb":
		return quota * GB
	case "t", "tb":
		return quota * TB
	default:
		return InfiniteQuota
	}
}

func loadCacheOptionFromEnv() {
	cacheProvider := os.Getenv("CACHE_PROVIDER")
	if cacheProvider != "redis" {
		return
	}

	HasRedisOptions = true

	redisHost := os.Getenv("REDIS_HOST")
	if redisHost != "" {
		RedisHost = redisHost
	}
	redisPort := os.Getenv("REDIS_PORT")
	if redisPort != "" {
		port, err := strconv.ParseUint(redisPort, 10, 32)
		if err == nil {
			RedisPort = uint32(port)
		}
	}
	redisPasswd := os.Getenv("REDIS_PASSWORD")
	if redisPasswd != "" {
		RedisPasswd = redisPasswd
	}
	redisMaxConn := os.Getenv("REDIS_MAX_CONNECTIONS")
	if redisMaxConn != "" {
		maxConn, err := strconv.ParseUint(redisMaxConn, 10, 32)
		if err == nil {
			RedisMaxConn = uint32(maxConn)
		}
	}
	redisExpiry := os.Getenv("REDIS_EXPIRY")
	if redisExpiry != "" {
		expiry, err := strconv.ParseUint(redisExpiry, 10, 32)
		if err == nil {
			RedisExpiry = uint32(expiry)
		}
	}
}

// NotificationURLFromEnv returns the internal endpoint when notification is enabled.
func NotificationURLFromEnv() string {
	if os.Getenv("ENABLE_NOTIFICATION_SERVER") == "true" {
		return os.Getenv("INNER_NOTIFICATION_SERVER_URL")
	}
	return ""
}

func LoadSeahubConfig() error {
	JWTPrivateKey = os.Getenv("JWT_PRIVATE_KEY")
	if JWTPrivateKey == "" {
		return fmt.Errorf("failed to read JWT_PRIVATE_KEY")
	}

	siteRoot := os.Getenv("SITE_ROOT")
	if siteRoot != "" {
		SeahubURL = fmt.Sprintf("http://127.0.0.1:8000%sapi/v2.1/internal", siteRoot)
	} else {
		SeahubURL = "http://127.0.0.1:8000/api/v2.1/internal"
	}

	return nil
}

// File options (including quota) are loaded before the database globals.
func configuredGoCore(engine string) bool {
	return strings.EqualFold(engine, "sqlite") ||
		((engine == "" || strings.EqualFold(engine, "mysql")) && os.Getenv("SEAFILE_GO_CORE") == "true")
}

// UsesGoCore selects the Go RPC, authorization and background work protocols.
// Legacy MySQL fileservers still default to a C core.
func UsesGoCore() bool { return DBType == "sqlite" || mysqlGoCore }

func LoadDBOption(centralDir string) (*DBOption, error) {
	opt, err := ReadDBOption(centralDir)
	if err == nil {
		DBType = opt.DBEngine
		mysqlGoCore = opt.DBEngine == "mysql" && configuredGoCore(opt.DBEngine)
	}
	return opt, err
}

// ReadDBOption resolves database configuration without changing fileserver globals.
func ReadDBOption(centralDir string) (*DBOption, error) {
	dbOpt, err := loadDBOptionFromFile(centralDir)
	if err != nil {
		return nil, err
	}
	if dbOpt.DBEngine == "sqlite" {
		return dbOpt, nil
	}
	if err := loadDBOptionFromEnv(dbOpt); err != nil {
		return nil, err
	}

	if dbOpt.Host == "" {
		return nil, fmt.Errorf("no database host in seafile.conf.")
	}
	if dbOpt.User == "" {
		return nil, fmt.Errorf("no database user in seafile.conf.")
	}
	if dbOpt.Password == "" {
		return nil, fmt.Errorf("no database password in seafile.conf.")
	}

	return dbOpt, nil
}

func loadDBOptionFromFile(centralDir string) (*DBOption, error) {
	dbOpt := new(DBOption)
	dbOpt.DBEngine = "mysql"
	dbOpt.Charset = "utf8mb4"

	seafileConfPath := filepath.Join(centralDir, "seafile.conf")
	opts := ini.LoadOptions{}
	opts.SpaceBeforeInlineComment = true
	config, err := ini.LoadSources(opts, seafileConfPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load seafile.conf: %v", err)
	}

	section, err := config.GetSection("database")
	if err != nil {
		return dbOpt, nil
	}

	dbEngine := "mysql"
	key, err := section.GetKey("type")
	if err == nil {
		dbEngine = key.String()
	}
	if strings.EqualFold(dbEngine, "sqlite") {
		dbOpt.DBEngine = "sqlite"
		return dbOpt, nil
	}
	if !strings.EqualFold(dbEngine, "mysql") {
		return nil, fmt.Errorf("unsupported database %s.", dbEngine)
	}
	dbOpt.DBEngine = "mysql"
	if key, err = section.GetKey("host"); err == nil {
		dbOpt.Host = key.String()
	}
	// user is required.
	if key, err = section.GetKey("user"); err == nil {
		dbOpt.User = key.String()
	}

	if key, err = section.GetKey("password"); err == nil {
		dbOpt.Password = key.String()
	}

	if key, err = section.GetKey("db_name"); err == nil {
		dbOpt.SeafileDbName = key.String()
	}
	port := 3306
	if key, err = section.GetKey("port"); err == nil {
		port, err = key.Int()
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid MySQL port")
		}
	}
	dbOpt.Port = port
	useTLS := false
	if key, err = section.GetKey("use_ssl"); err == nil {
		useTLS, err = key.Bool()
		if err != nil {
			return nil, fmt.Errorf("invalid MySQL use_ssl")
		}
	}
	dbOpt.UseTLS = useTLS
	skipVerify := false
	if key, err = section.GetKey("skip_verify"); err == nil {
		skipVerify, err = key.Bool()
		if err != nil {
			return nil, fmt.Errorf("invalid MySQL skip_verify")
		}
	}
	dbOpt.SkipVerify = skipVerify
	if key, err = section.GetKey("ca_path"); err == nil {
		dbOpt.CaPath = key.String()
	}
	if key, err = section.GetKey("connection_charset"); err == nil {
		dbOpt.Charset = key.String()
	}
	if dbOpt.Charset == "" {
		dbOpt.Charset = "utf8mb4"
	}

	return dbOpt, nil
}

func loadDBOptionFromEnv(dbOpt *DBOption) error {
	user := os.Getenv("SEAFILE_MYSQL_DB_USER")
	password := os.Getenv("SEAFILE_MYSQL_DB_PASSWORD")
	host := os.Getenv("SEAFILE_MYSQL_DB_HOST")
	portStr := os.Getenv("SEAFILE_MYSQL_DB_PORT")
	ccnetDbName := os.Getenv("SEAFILE_MYSQL_DB_CCNET_DB_NAME")
	seafileDbName := os.Getenv("SEAFILE_MYSQL_DB_SEAFILE_DB_NAME")

	if user != "" {
		dbOpt.User = user
	}
	if password != "" {
		dbOpt.Password = password
	}
	if host != "" {
		dbOpt.Host = host
	}
	if portStr != "" {
		port, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil || port == 0 {
			return fmt.Errorf("invalid SEAFILE_MYSQL_DB_PORT")
		}
		dbOpt.Port = int(port)
	}
	if dbOpt.Port == 0 {
		dbOpt.Port = 3306
	}
	if ccnetDbName != "" {
		dbOpt.CcnetDbName = ccnetDbName
	} else if dbOpt.CcnetDbName == "" {
		dbOpt.CcnetDbName = "ccnet_db"
		log.Infof("Failed to read SEAFILE_MYSQL_DB_CCNET_DB_NAME, use ccnet_db by default")
	}
	if seafileDbName != "" {
		dbOpt.SeafileDbName = seafileDbName
	} else if dbOpt.SeafileDbName == "" {
		dbOpt.SeafileDbName = "seafile_db"
		log.Infof("Failed to read SEAFILE_MYSQL_DB_SEAFILE_DB_NAME, use seafile_db by default")
	}
	return nil
}
