// Command api is the composition root: it is the only place that knows every
// concrete type and wires them together (config -> db -> repo -> use case -> handler -> server).
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "time/tzdata" // embed the IANA zone database so `tz` works in minimal images

	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"

	apphttp "example.com/roombooking/internal/adapter/http"
	"example.com/roombooking/internal/adapter/repository/gormrepo"
	"example.com/roombooking/internal/adapter/web"
	"example.com/roombooking/internal/infrastructure/config"
	"example.com/roombooking/internal/infrastructure/database"
	"example.com/roombooking/internal/infrastructure/server"
	"example.com/roombooking/internal/usecase/booking"
	"example.com/roombooking/internal/usecase/room"
)

func main() {
	level := slog.LevelInfo
	if cfg, err := config.Load(); err == nil {
		level = cfg.LogLevel
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	db, err := database.Open(database.Config{
		Driver:          cfg.DBDriver,
		DSN:             cfg.DBDSN,
		MaxOpenConns:    cfg.DBMaxOpenConns,
		MaxIdleConns:    cfg.DBMaxIdleConns,
		ConnMaxLifetime: cfg.DBConnMaxLife,
		Logger:          database.NewLogger(log),
	})
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer func() {
		if err := sqlDB.Close(); err != nil {
			log.Error("close database", "err", err)
		}
	}()

	// Readiness has its own single-connection pool so it is not starved by the main pool.
	readyDB, err := database.OpenReadiness(database.Config{Driver: cfg.DBDriver, DSN: cfg.DBDSN})
	if err != nil {
		return err
	}
	defer func() {
		if err := readyDB.Close(); err != nil {
			log.Error("close readiness database", "err", err)
		}
	}()

	app := buildApp(log, db, readyDB, cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr, "db", cfg.DBDriver)
		errCh <- app.Listen(cfg.HTTPAddr)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := app.ShutdownWithContext(shutdownCtx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// buildApp wires repositories, use cases and handlers onto already opened
// databases: db is the main pool, readyDB the separate pool used only by /readyz.
// It performs no I/O, so tests can call it with any *gorm.DB.
func buildApp(log *slog.Logger, db *gorm.DB, readyDB *sql.DB, cfg config.Config) *fiber.App {
	now := func() time.Time { return time.Now().UTC() }

	roomUC := room.NewService(gormrepo.NewRoomRepo(db), now)
	bookingUC := booking.NewService(gormrepo.NewBookingRepo(db), now, cfg.DefaultTZ)

	ready := func(ctx context.Context) error { return readyDB.PingContext(ctx) }
	return server.New(log, server.Options{RequestTimeout: cfg.RequestTimeout, RootRoutes: []server.Registrar{web.NewHandler()}}, ready,
		apphttp.NewRoomHandler(roomUC),
		apphttp.NewBookingHandler(bookingUC),
	)
}
