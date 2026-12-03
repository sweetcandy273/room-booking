// Package database opens a GORM connection for PostgreSQL or MySQL/MariaDB.
// This is the only place that imports database drivers.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Supported drivers.
const (
	DriverPostgres = "postgres"
	DriverMySQL    = "mysql"
)

// Config holds connection settings. The lock timeout is set in code per booking
// transaction, so lock_timeout / innodb_lock_wait_timeout in the DSN are optional
// (the MySQL value is overridden per booking and reset to the server default after).
// DSN examples:
//
//	postgres: host=localhost user=roombooking password=*** dbname=roombooking port=5432 sslmode=disable TimeZone=UTC lock_timeout=3000
//	mysql:    roombooking:***@tcp(localhost:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27
type Config struct {
	Driver          string
	DSN             string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	Logger          logger.Interface // nil = GORM default; production passes NewLogger
}

// SlowQueryThreshold is the duration above which a statement is logged as slow.
const SlowQueryThreshold = 200 * time.Millisecond

// NewLogger returns a GORM logger that writes through log (JSON in production):
// warnings, errors and slow statements only. Statements are logged with
// placeholders instead of bound values (ParameterizedQueries), so request data
// such as names never reaches the logs; ErrRecordNotFound is an expected
// outcome and is not logged. Unique and foreign key violations are expected
// client conflicts that the repositories translate into 409/404, so they are not
// logged as errors either (see quietExpected); any other failure still is.
func NewLogger(log *slog.Logger) logger.Interface {
	return quietExpected{logger.NewSlogLogger(log, logger.Config{
		LogLevel:                  logger.Warn,
		SlowThreshold:             SlowQueryThreshold,
		IgnoreRecordNotFoundError: true,
		ParameterizedQueries:      true,
		Colorful:                  false,
	})}
}

// quietExpected drops gorm.ErrDuplicatedKey and gorm.ErrForeignKeyViolated from
// the statement trace (the error is still returned to the caller untouched).
// The statement is still traced without the error, so a slow one is logged as a
// slow query. Only these two are filtered because the repositories turn them into
// domain errors; check or other constraint failures indicate a bug and stay ERROR.
type quietExpected struct{ logger.Interface }

func (q quietExpected) LogMode(level logger.LogLevel) logger.Interface {
	return quietExpected{q.Interface.LogMode(level)}
}

// ParamsFilter forwards the optional gorm extension interface; without it GORM
// would not see the wrapped logger's ParameterizedQueries setting and would log
// bound values.
func (q quietExpected) ParamsFilter(ctx context.Context, sql string, params ...any) (string, []any) {
	if pf, ok := q.Interface.(interface {
		ParamsFilter(ctx context.Context, sql string, params ...any) (string, []any)
	}); ok {
		return pf.ParamsFilter(ctx, sql, params...)
	}
	return sql, params
}

func (q quietExpected) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if errors.Is(err, gorm.ErrDuplicatedKey) || errors.Is(err, gorm.ErrForeignKeyViolated) {
		err = nil
	}
	q.Interface.Trace(ctx, begin, fc, err)
}

// OpenReadiness opens a second, dedicated pool of exactly one connection for the
// readiness probe, so /readyz can still reach the database when the main pool is
// exhausted by slow or lock-waiting requests (it would otherwise report "not
// ready" and make Kubernetes pull a healthy pod out of rotation).
func OpenReadiness(cfg Config) (*sql.DB, error) {
	cfg.MaxOpenConns, cfg.MaxIdleConns = 1, 1
	cfg.Logger = logger.Discard
	db, err := Open(cfg)
	if err != nil {
		return nil, err
	}
	return db.DB()
}

// Open connects, configures the pool and pings the database.
func Open(cfg Config) (*gorm.DB, error) {
	var dialector gorm.Dialector
	switch cfg.Driver {
	case DriverPostgres:
		dialector = postgres.Open(cfg.DSN)
	case DriverMySQL:
		dialector = mysql.Open(cfg.DSN)
	default:
		return nil, fmt.Errorf("unsupported db driver %q (want %q or %q)", cfg.Driver, DriverPostgres, DriverMySQL)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:                 cfg.Logger,
		SkipDefaultTransaction: true, // single statements do not need an implicit transaction
		// PrepareStmt stays off. GORM's statement cache prepares non-transactional
		// statements on the pool and makes every other statement wait on one
		// RWMutex while that happens; with all connections held by booking
		// transactions the pool-level prepare never gets a connection and the
		// whole pool stalls (F-2, see TestColdStart_*). pgx already caches
		// prepared statements per connection, so nothing is lost on PostgreSQL.
		PrepareStmt:    false,
		TranslateError: true, // map unique violations to gorm.ErrDuplicatedKey on both drivers
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", cfg.Driver, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get sql.DB: %w", err)
	}
	sqlDB.SetMaxOpenConns(orDefault(cfg.MaxOpenConns, 25))
	sqlDB.SetMaxIdleConns(orDefault(cfg.MaxIdleConns, 25))
	if cfg.ConnMaxLifetime == 0 {
		cfg.ConnMaxLifetime = 30 * time.Minute
	}
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("ping %s: %w", cfg.Driver, err)
	}
	return db, nil
}

func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}
