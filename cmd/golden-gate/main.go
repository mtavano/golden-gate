package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	// Embed the timezone database: the runtime image may not ship tzdata and
	// the dashboard needs TIME_ZONE (America/Santiago by default).
	_ "time/tzdata"

	"github.com/gorilla/mux"
	"github.com/kelseyhightower/envconfig"
	"github.com/mtavano/golden-gate/config"
	"github.com/mtavano/golden-gate/internal/auth"
	internalConfig "github.com/mtavano/golden-gate/internal/config"
	"github.com/mtavano/golden-gate/internal/dashboard"
	"github.com/mtavano/golden-gate/internal/middleware"
	"github.com/mtavano/golden-gate/internal/proxy"
	"github.com/mtavano/golden-gate/internal/service"
	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/migrations"
	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
)

func main() {
	var conf config.Config
	err := envconfig.Process("", &conf)
	check(err)

	logger, _ := zap.NewProduction()
	defer logger.Sync()

	for _, note := range conf.ApplyPlatformDefaults(os.LookupEnv) {
		logger.Info(note)
	}
	if config.OnRailway(os.LookupEnv) && os.Getenv("RAILWAY_VOLUME_MOUNT_PATH") == "" {
		logger.Warn("running on Railway without a volume: routes, password and request history are lost on every deploy; attach a volume at /data")
	}

	if err := os.MkdirAll(filepath.Dir(conf.DBPath), 0o755); err != nil {
		log.Fatalf("Error creating data directory: %v", err)
	}

	db, err := storage.NewSqlStore(conf.DBDriver, conf.DBPath)
	check(err)

	check(goose.SetDialect(conf.DBDriver))
	goose.SetBaseFS(migrations.EmbeddedFS)
	check(goose.Up(db.DB.DB, "."))

	cfgMgr, err := internalConfig.NewManager(conf.ConfigPath, logger)
	check(err)

	requestSvc := service.NewRequestSvc(db)

	dispatcher := proxy.NewDispatcher(requestSvc, conf.MaxBodyBytes, conf.UpstreamTimeout, logger)
	cfgMgr.Subscribe(dispatcher.Update)

	admin, err := auth.NewAdmin(db, conf.EditorUser, conf.EditorPass, conf.AdminPasswordReset, logger)
	check(err)

	sessions, err := auth.NewSessions(db, admin, conf.SessionTTL)
	check(err)

	dashboardHandler := dashboard.NewHandler(requestSvc, cfgMgr).
		SetLocation(conf.TimeZone).
		WithAdmin(admin).
		WithSessions(sessions)

	// Every dashboard page (read and edit) requires a login session: stored
	// bodies may hold secrets, so viewing them is privileged too. SameOrigin
	// blocks cross-site form posts.
	adminAuth := func(h http.Handler) http.Handler {
		return middleware.SameOrigin(sessions.Require(h))
	}

	r := mux.NewRouter()
	// Unauthenticated liveness probe for the platform healthcheck.
	r.HandleFunc("/healthz", healthHandler(db)).Methods(http.MethodGet, http.MethodHead)
	r.Handle("/dashboard/login", dashboardHandler.LoginGetHandler()).Methods(http.MethodGet)
	r.Handle("/dashboard/login", middleware.SameOrigin(dashboardHandler.LoginPostHandler())).Methods(http.MethodPost)
	r.Handle("/dashboard/logout", middleware.SameOrigin(dashboardHandler.LogoutHandler())).Methods(http.MethodPost)
	r.Handle("/dashboard", adminAuth(dashboardHandler)).Methods(http.MethodGet)
	r.Handle("/dashboard/config", adminAuth(dashboardHandler.EditorGetHandler())).Methods(http.MethodGet)
	r.Handle("/dashboard/config", adminAuth(dashboardHandler.EditorPostHandler())).Methods(http.MethodPost)
	r.Handle("/dashboard/config/routes", adminAuth(dashboardHandler.RouteSaveHandler())).Methods(http.MethodPost)
	r.Handle("/dashboard/config/routes/delete", adminAuth(dashboardHandler.RouteDeleteHandler())).Methods(http.MethodPost)
	r.Handle("/dashboard/account", adminAuth(dashboardHandler.AccountGetHandler())).Methods(http.MethodGet)
	r.Handle("/dashboard/account", adminAuth(dashboardHandler.AccountPostHandler())).Methods(http.MethodPost)
	r.Handle("/dashboard/services/{name}", adminAuth(dashboardHandler.ExploreHandler())).Methods(http.MethodGet)
	r.PathPrefix("/").Handler(middleware.TokenAuth(dispatcher, middleware.GatewayTokenHeader, conf.GatewayToken))

	if conf.GatewayToken == "" {
		logger.Warn("GATEWAY_TOKEN is empty: every proxied request will get 503")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	go func() {
		if err := cfgMgr.Watch(ctx); err != nil {
			logger.Error("config watcher exited", zap.Error(err))
		}
	}()

	srv := &http.Server{
		Addr:    fmt.Sprintf(":%d", conf.Port),
		Handler: r,
	}

	// On SIGTERM (every Railway deploy) stop accepting connections and let
	// in-flight requests finish before exiting.
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		logger.Info("shutting down")
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer shutdownCancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Warn("shutdown did not finish cleanly", zap.Error(err))
		}
	}()

	logger.Info("starting server",
		zap.String("addr", srv.Addr),
		zap.String("config", conf.ConfigPath),
		zap.String("db", conf.DBPath),
	)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Error starting server: %v", err)
	}
	<-shutdownDone
}

const shutdownTimeout = 20 * time.Second

// healthHandler answers 200 while the database is reachable.
func healthHandler(db *storage.SqlStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			http.Error(w, "db unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok"))
	}
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
