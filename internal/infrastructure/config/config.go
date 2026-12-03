// Package config loads settings from environment variables (standard library only).
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the application configuration.
type Config struct {
	HTTPAddr        string
	DBDriver        string // "postgres" or "mysql"
	DBDSN           string // secret: only from the environment
	DBMaxOpenConns  int
	DBMaxIdleConns  int
	DBConnMaxLife   time.Duration
	DefaultTZName   string
	DefaultTZ       *time.Location
	ShutdownTimeout time.Duration
	RequestTimeout  time.Duration // deadline of every /api/v1 request
	LogLevel        slog.Level
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads configuration through lookup (os.LookupEnv in production).
// All problems are reported together.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return def
	}
	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	cfg := Config{
		HTTPAddr: get("HTTP_ADDR", ":8080"),
		DBDriver: get("DB_DRIVER", "postgres"),
		DBDSN:    get("DB_DSN", ""),
	}
	if cfg.DBDriver != "postgres" && cfg.DBDriver != "mysql" {
		bad("DB_DRIVER must be %q or %q, got %q", "postgres", "mysql", cfg.DBDriver)
	}
	if cfg.DBDSN == "" {
		bad("DB_DSN is required")
	}

	posInt := func(key, def string) int {
		n, err := strconv.Atoi(get(key, def))
		if err != nil || n <= 0 {
			bad("%s must be a positive integer", key)
			return 0
		}
		return n
	}
	dur := func(key, def string) time.Duration {
		d, err := time.ParseDuration(get(key, def))
		if err != nil || d <= 0 {
			bad("%s must be a positive duration (e.g. 30m)", key)
			return 0
		}
		return d
	}
	cfg.DBMaxOpenConns = posInt("DB_MAX_OPEN_CONNS", "25")
	cfg.DBMaxIdleConns = posInt("DB_MAX_IDLE_CONNS", "25")
	cfg.DBConnMaxLife = dur("DB_CONN_MAX_LIFETIME", "30m")
	cfg.ShutdownTimeout = dur("SHUTDOWN_TIMEOUT", "10s")
	cfg.RequestTimeout = dur("REQUEST_TIMEOUT", "5s")

	cfg.DefaultTZName = get("DEFAULT_TZ", "Asia/Bangkok")
	if cfg.DefaultTZName == "Local" {
		bad("DEFAULT_TZ must be an IANA zone name, not %q", "Local")
	} else if loc, err := time.LoadLocation(cfg.DefaultTZName); err != nil {
		bad("DEFAULT_TZ %q is not a valid IANA time zone", cfg.DefaultTZName)
	} else {
		cfg.DefaultTZ = loc
	}

	if err := cfg.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		bad("LOG_LEVEL must be debug, info, warn or error")
	}

	if len(problems) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %s", strings.Join(problems, "; "))
	}
	return cfg, nil
}
