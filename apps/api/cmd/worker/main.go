// Command worker runs the asynq jobs: slip pipeline, matching, replies, group joins.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/hibiken/asynq"

	"github.com/iYok2000/gybyte/apps/api/internal/app"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer a.Close()

	if err := a.Store.EnsureBucket(ctx); err != nil {
		a.Log.Error("object storage bucket", "err", err)
		os.Exit(1)
	}

	srv := asynq.NewServerFromRedisClient(a.Redis, asynq.Config{
		Concurrency: a.Cfg.WorkerConcurrency,
		Queues:      map[string]int{tasks.Queue: 1},
		Logger:      asynqLogger{a},
	})
	mux := asynq.NewServeMux()
	a.Worker().Register(mux)

	if err := srv.Start(mux); err != nil {
		a.Log.Error("worker start", "err", err)
		os.Exit(1)
	}
	a.Log.Info("worker started", "concurrency", a.Cfg.WorkerConcurrency)
	<-ctx.Done()
	srv.Shutdown()
}

type asynqLogger struct{ a *app.App }

func (l asynqLogger) Debug(args ...any) { l.a.Log.Debug(fmt.Sprint(args...)) }
func (l asynqLogger) Info(args ...any)  { l.a.Log.Info(fmt.Sprint(args...)) }
func (l asynqLogger) Warn(args ...any)  { l.a.Log.Warn(fmt.Sprint(args...)) }
func (l asynqLogger) Error(args ...any) { l.a.Log.Error(fmt.Sprint(args...)) }
func (l asynqLogger) Fatal(args ...any) { l.a.Log.Error(fmt.Sprint(args...)); os.Exit(1) }
