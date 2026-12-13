// Package app wires dependencies for the API and worker binaries.
package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/iYok2000/gybyte/apps/api/internal/auth"
	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/dashboard"
	"github.com/iYok2000/gybyte/apps/api/internal/line"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/platform"
	"github.com/iYok2000/gybyte/apps/api/internal/quota"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
	"github.com/iYok2000/gybyte/apps/api/internal/slip"
	"github.com/iYok2000/gybyte/apps/api/internal/storage"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
	"github.com/iYok2000/gybyte/apps/api/internal/webhook"
	"github.com/iYok2000/gybyte/apps/api/internal/worker"
)

type App struct {
	Cfg       *config.Config
	Log       *slog.Logger
	DB        *pgxpool.Pool
	Redis     *redis.Client
	Cipher    *secure.Cipher
	Hasher    secure.Hasher
	Tenants   *tenant.Repo
	Quota     *quota.Guard
	Store     *storage.S3
	Contexts  *matching.ContextStore
	Reconcile *reconcile.Service
	Asynq     *asynq.Client
	Queue     *tasks.Enqueuer
	HTTP      *http.Client
}

func New(ctx context.Context) (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	log := platform.NewLogger(cfg.Env)
	db, err := platform.NewPostgres(ctx, cfg)
	if err != nil {
		return nil, err
	}
	rdb, err := platform.NewRedis(ctx, cfg)
	if err != nil {
		db.Close()
		return nil, err
	}
	cipher, err := secure.NewCipher(cfg.DataEncryptionKey)
	if err != nil {
		return nil, err
	}
	store, err := storage.NewS3(cfg.S3Endpoint, cfg.S3Region, cfg.S3Bucket, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3UseSSL)
	if err != nil {
		return nil, err
	}
	ac := asynq.NewClientFromRedisClient(rdb)
	return &App{
		Cfg: cfg, Log: log, DB: db, Redis: rdb, Cipher: cipher, Hasher: secure.NewHasher(cfg.PIIHashKey),
		Tenants:   tenant.NewRepo(db, cfg, cipher),
		Quota:     quota.NewGuard(db, cfg),
		Store:     store,
		Contexts:  matching.NewContextStore(rdb, cfg.TextContextTTL),
		Reconcile: reconcile.NewService(cfg, cipher),
		Asynq:     ac,
		Queue:     tasks.NewEnqueuer(ac),
		HTTP:      &http.Client{Timeout: cfg.HTTPClientTimeout},
	}, nil
}

func (a *App) Close() {
	_ = a.Asynq.Close()
	_ = a.Redis.Close()
	a.DB.Close()
}

// Router builds the Gin engine for cmd/api.
func (a *App) Router() *gin.Engine {
	if a.Cfg.Env != "development" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery(), requestLog(a.Log))
	_ = r.SetTrustedProxies(nil)

	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

	v1 := r.Group("/api/v1")
	// LINE webhook: authenticated by x-line-signature, not by cookie or Origin.
	wh := webhook.NewHandler(a.DB, a.Tenants, a.Queue, a.Contexts, a.Log, a.Cfg.WebhookMaxBytes)
	v1.POST("/webhooks/line", wh.Handle)

	authSvc := auth.NewService(a.DB, a.Redis, a.Cfg)
	browser := v1.Group("", auth.OriginGuard(a.Cfg.AllowedOrigins), noStore())
	authSvc.Routes(browser)

	dash := dashboard.NewHandler(a.DB, a.Cfg, a.Tenants, a.Quota, a.Store, a.Cipher, a.Reconcile, a.Log)
	dash.Routes(browser.Group("", authSvc.Require()))
	return r
}

// Worker builds the processor for cmd/worker.
func (a *App) Worker() *worker.Processor {
	return worker.New(worker.Deps{
		DB: a.DB, Cfg: a.Cfg, Tenants: a.Tenants,
		Line:      line.NewClient(a.HTTP, a.Cfg.LineAPIBase, a.Cfg.LineDataAPIBase, a.Redis, a.Cfg.LineTokenTTL, a.Cfg.ContentMaxBytes),
		Scanner:   slip.GozxingScanner{},
		Verifier:  slip.NewEasySlip(a.HTTP, a.Cfg.EasySlipBaseURL, a.Cfg.EasySlipAPIKey),
		Store:     a.Store,
		Quota:     a.Quota,
		Contexts:  a.Contexts,
		Queue:     a.Queue,
		Cipher:    a.Cipher,
		Hasher:    a.Hasher,
		Reconcile: a.Reconcile,
		Log:       a.Log,
	})
}

func noStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

// requestLog logs method, path and status only: no query strings or bodies (PII).
func requestLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		log.Info("http", "method", c.Request.Method, "path", c.FullPath(), "status", c.Writer.Status(),
			"ms", time.Since(start).Milliseconds())
	}
}
