package seafserver

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/haiwen/seafile-server/fileserver/internal/dbutil"
	"github.com/haiwen/seafile-server/fileserver/option"
)

// Stores owns the pools for the lifetime of one core. SQLite attaches separate
// local files, while MySQL uses one ccnet schema and one repository schema.
type Stores struct {
	Core                   *sql.DB
	Identity               *Identity
	path, ccnetDir, schema string
	pools                  []*sql.DB
}

func OpenStores(ctx context.Context, engine, confDir, dataDir, ccnetDir string) (*Stores, error) {
	s := &Stores{path: filepath.Join(dataDir, "seafile.db"), ccnetDir: ccnetDir}
	var err error
	switch strings.ToLower(engine) {
	case "sqlite":
		s.Core, err = OpenSQLiteReadOnly(ctx, s.path)
		if err == nil && ccnetDir != "" {
			s.Identity, err = OpenIdentityReadOnly(ctx, ccnetDir)
		}
	case "mysql":
		opt, e := option.ReadDBOption(confDir)
		if e != nil {
			return nil, e
		}
		if opt.DBEngine != "mysql" {
			return nil, errors.New("database configuration changed during startup")
		}
		s.Core, err = dbutil.OpenMySQL(ctx, opt, opt.SeafileDbName, true)
		if err == nil {
			var ccnet *sql.DB
			ccnet, err = dbutil.OpenMySQL(ctx, opt, opt.CcnetDbName, true)
			if err == nil {
				s.schema = "`" + opt.SeafileDbName + "`."
				s.Identity = &Identity{users: ccnet, groups: ccnet, orgs: ccnet}
				err = dbutil.Verify(ctx, s.Core, ccnet)
			}
		}
	default:
		return nil, errors.New("the Go server requires database type sqlite or mysql")
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Stores) Close() {
	if s.Core != nil {
		s.Core.Close()
	}
	if s.Identity != nil {
		s.Identity.Close()
	}
	for _, pool := range s.pools {
		pool.Close()
	}
}

func (s *Stores) Writer(ctx context.Context) (*sql.DB, error) {
	if s.schema != "" {
		if err := EnsureFileWriteQueue(ctx, s.Core); err != nil {
			return nil, err
		}
		return s.Core, nil
	}
	db, err := OpenSQLiteReadWrite(s.path)
	if err == nil {
		s.pools = append(s.pools, db)
	}
	return db, err
}

func (s *Stores) Shares() (*ShareWriter, error) {
	if s.schema != "" {
		return &ShareWriter{db: s.Core}, nil
	}
	w, err := OpenShareWriter(s.path)
	if err == nil {
		s.pools = append(s.pools, w.db)
	}
	return w, err
}

func (s *Stores) Organizations() (*Organizations, error) {
	if s.schema != "" {
		return &Organizations{identity: s.Identity, orgs: s.Identity.orgs}, nil
	}
	o, err := OpenOrganizations(s.ccnetDir, s.Identity)
	if err == nil {
		s.pools = append(s.pools, o.orgs)
	}
	return o, err
}

func (s *Stores) Groups(writer *sql.DB) (*GroupManagement, error) {
	if s.schema != "" {
		return &GroupManagement{groups: s.Identity.groups, shares: writer}, nil
	}
	g, err := OpenGroupManagement(s.ccnetDir, writer)
	if err == nil {
		s.pools = append(s.pools, g.groups)
	}
	return g, err
}

func (s *Stores) Accounts() (*Accounts, error) {
	if s.schema != "" {
		return &Accounts{db: s.Identity.users, coreSchema: s.schema}, nil
	}
	a, err := OpenAccounts(s.ccnetDir, s.path)
	if err == nil {
		s.pools = append(s.pools, a.db)
	}
	return a, err
}
