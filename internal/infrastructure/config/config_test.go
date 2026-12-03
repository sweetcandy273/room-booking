package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // zones must resolve without OS tzdata
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestLoadFrom_Defaults(t *testing.T) {
	cfg, err := LoadFrom(env(map[string]string{"DB_DSN": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.DBDriver != "postgres" || cfg.DBMaxOpenConns != 25 || cfg.DBMaxIdleConns != 25 ||
		cfg.DBConnMaxLife != 30*time.Minute || cfg.ShutdownTimeout != 10*time.Second || cfg.LogLevel != slog.LevelInfo {
		t.Errorf("defaults wrong: %+v", cfg)
	}
	if cfg.RequestTimeout != 5*time.Second {
		t.Errorf("request timeout default = %v, want 5s", cfg.RequestTimeout)
	}
	if cfg.DefaultTZName != "Asia/Bangkok" || cfg.DefaultTZ == nil || cfg.DefaultTZ.String() != "Asia/Bangkok" { // OQ-1, AC-6.7
		t.Errorf("default tz = %q / %v", cfg.DefaultTZName, cfg.DefaultTZ)
	}
}

func TestLoadFrom_Overrides(t *testing.T) {
	cfg, err := LoadFrom(env(map[string]string{
		"DB_DSN": "dsn", "DB_DRIVER": "mysql", "HTTP_ADDR": ":9000", "DB_MAX_OPEN_CONNS": "40", "DB_MAX_IDLE_CONNS": "10",
		"DB_CONN_MAX_LIFETIME": "5m", "SHUTDOWN_TIMEOUT": "3s", "DEFAULT_TZ": "UTC", "LOG_LEVEL": "debug", "REQUEST_TIMEOUT": "1500ms",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBDriver != "mysql" || cfg.HTTPAddr != ":9000" || cfg.DBMaxOpenConns != 40 || cfg.DBMaxIdleConns != 10 ||
		cfg.DBConnMaxLife != 5*time.Minute || cfg.ShutdownTimeout != 3*time.Second || cfg.DefaultTZName != "UTC" ||
		cfg.LogLevel != slog.LevelDebug || cfg.DBDSN != "dsn" || cfg.RequestTimeout != 1500*time.Millisecond {
		t.Errorf("overrides wrong: %+v", cfg)
	}
}

func TestLoadFrom_Invalid(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr []string
	}{
		{"missing dsn", map[string]string{}, []string{"DB_DSN is required"}},
		{"blank dsn", map[string]string{"DB_DSN": "  "}, []string{"DB_DSN is required"}},
		{"bad driver", map[string]string{"DB_DSN": "x", "DB_DRIVER": "sqlite"}, []string{"DB_DRIVER"}},
		{"bad tz", map[string]string{"DB_DSN": "x", "DEFAULT_TZ": "Foo/Bar"}, []string{"DEFAULT_TZ"}},
		{"tz Local", map[string]string{"DB_DSN": "x", "DEFAULT_TZ": "Local"}, []string{"DEFAULT_TZ"}},
		{"pool not number", map[string]string{"DB_DSN": "x", "DB_MAX_OPEN_CONNS": "many"}, []string{"DB_MAX_OPEN_CONNS"}},
		{"pool zero", map[string]string{"DB_DSN": "x", "DB_MAX_IDLE_CONNS": "0"}, []string{"DB_MAX_IDLE_CONNS"}},
		{"bad duration", map[string]string{"DB_DSN": "x", "SHUTDOWN_TIMEOUT": "soon"}, []string{"SHUTDOWN_TIMEOUT"}},
		{"negative lifetime", map[string]string{"DB_DSN": "x", "DB_CONN_MAX_LIFETIME": "-1s"}, []string{"DB_CONN_MAX_LIFETIME"}},
		{"bad request timeout", map[string]string{"DB_DSN": "x", "REQUEST_TIMEOUT": "soon"}, []string{"REQUEST_TIMEOUT"}},
		{"zero request timeout", map[string]string{"DB_DSN": "x", "REQUEST_TIMEOUT": "0s"}, []string{"REQUEST_TIMEOUT"}},
		{"bad log level", map[string]string{"DB_DSN": "x", "LOG_LEVEL": "loud"}, []string{"LOG_LEVEL"}},
		{"all problems reported together", map[string]string{"DB_DRIVER": "x", "DEFAULT_TZ": "Foo/Bar"}, []string{"DB_DRIVER", "DB_DSN", "DEFAULT_TZ"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFrom(env(tc.env))
			if err == nil {
				t.Fatal("want error")
			}
			for _, w := range tc.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
			if strings.Contains(err.Error(), "dsn-secret") {
				t.Error("error must not leak the DSN")
			}
		})
	}
}

func TestLoad_ReadsProcessEnv(t *testing.T) {
	t.Setenv("DB_DSN", "from-env")
	t.Setenv("DEFAULT_TZ", "")
	cfg, err := Load()
	if err != nil || cfg.DBDSN != "from-env" || cfg.DefaultTZName != "Asia/Bangkok" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}
