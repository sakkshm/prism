// Command server is the prism control plane: JSON API, media proxy and the
// embedded console.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/sakkshm/prism/internal/awsx"
	"github.com/sakkshm/prism/services/api/internal/handler"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, log); err != nil {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	if err := awsx.RequireEnv(
		"RAW_BUCKET", "PROCESSED_BUCKET", "JOBS_TABLE",
		"QUEUE_URL", "DLQ_URL", "WORKER_CLUSTER", "WORKER_SERVICE",
	); err != nil {
		return err
	}

	cfg, err := awsx.LoadConfig(ctx)
	if err != nil {
		return err
	}

	revision := os.Getenv("REVISION")
	if revision == "" {
		revision = "dev"
	}

	blob := awsx.NewS3(cfg)
	telemetry := &telemetry{
		queue:   awsx.NewSQS(sqs.NewFromConfig(cfg), os.Getenv("QUEUE_URL")),
		dlq:     awsx.NewSQS(sqs.NewFromConfig(cfg), os.Getenv("DLQ_URL")),
		ecs:     ecs.NewFromConfig(cfg),
		cluster: os.Getenv("WORKER_CLUSTER"),
		service: os.Getenv("WORKER_SERVICE"),
	}

	h, err := handler.New(handler.Config{
		RawBucket:       os.Getenv("RAW_BUCKET"),
		ProcessedBucket: os.Getenv("PROCESSED_BUCKET"),
		Revision:        revision,
		SimulateCrash:   os.Getenv("SIMULATE_CRASH") != "",
		Log:             log,
	},
		awsx.NewDynamo(dynamodb.NewFromConfig(cfg), os.Getenv("JOBS_TABLE")),
		blob, blob, telemetry,
	)
	if err != nil {
		return err
	}

	addr := ":8080"
	if port := os.Getenv("PORT"); port != "" {
		if _, err := strconv.Atoi(port); err != nil {
			return err
		}
		addr = ":" + port
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("listening", "addr", addr, "revision", revision)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutCtx)
	}
}

// telemetry is the handler's Metrics port: queue depths and worker task count.
type telemetry struct {
	queue   *awsx.SQS
	dlq     *awsx.SQS
	ecs     *ecs.Client
	cluster string
	service string
}

func (t *telemetry) Snapshot(ctx context.Context) (handler.Snapshot, error) {
	visible, inFlight, err := t.queue.Depth(ctx)
	if err != nil {
		return handler.Snapshot{}, err
	}
	dlqVisible, _, err := t.dlq.Depth(ctx)
	if err != nil {
		return handler.Snapshot{}, err
	}
	out, err := t.ecs.DescribeServices(ctx, &ecs.DescribeServicesInput{
		Cluster:  aws.String(t.cluster),
		Services: []string{t.service},
	})
	if err != nil {
		return handler.Snapshot{}, err
	}

	var running int64
	for _, svc := range out.Services {
		running += int64(svc.RunningCount)
	}

	return handler.Snapshot{
		QueueVisible:   visible,
		QueueInFlight:  inFlight,
		DLQVisible:     dlqVisible,
		WorkersRunning: running,
	}, nil
}
