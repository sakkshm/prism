// Command worker is the data plane. It consumes S3 event messages from SQS and
// transcodes the referenced video. With -local it runs one file with no AWS.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/sakkshm/prism/internal/awsx"
	"github.com/sakkshm/prism/internal/job"
	"github.com/sakkshm/prism/services/worker/internal/consumer"
	"github.com/sakkshm/prism/services/worker/internal/telemetry"
	"github.com/sakkshm/prism/services/worker/internal/transcoder"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("worker: ")

	local := flag.String("local", "", "transcode this local file and exit (no AWS)")
	out := flag.String("out", "", "output directory for -local")
	flag.Parse()

	if *local != "" {
		if *out == "" {
			log.Fatal("-out is required with -local")
		}
		if err := runLocal(*local, *out); err != nil {
			log.Fatal(err)
		}
		return
	}

	if err := runAWS(); err != nil {
		log.Fatal(err)
	}
}

func runAWS() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := awsx.RequireEnv("RAW_BUCKET", "PROCESSED_BUCKET", "JOBS_TABLE", "QUEUE_URL", "DLQ_URL"); err != nil {
		return err
	}

	cfg, err := awsx.LoadConfig(ctx)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	owner, _ := os.Hostname()

	env := os.Getenv("ENV")
	if env == "" {
		env = "dev"
	}
	dlq := awsx.NewSQS(sqs.NewFromConfig(cfg), os.Getenv("DLQ_URL"))

	c := &consumer.Consumer{
		Queue:     queueAdapter{q: awsx.NewSQS(sqs.NewFromConfig(cfg), os.Getenv("QUEUE_URL"))},
		Store:     awsx.NewDynamo(dynamodb.NewFromConfig(cfg), os.Getenv("JOBS_TABLE")),
		Blob:      awsx.NewS3(cfg),
		Processor: consumer.ProcessorFunc(transcoder.Process),
		Telemetry: &workerTelemetry{rec: telemetry.New(os.Stdout, env), dlq: dlq},
		RawBucket: os.Getenv("RAW_BUCKET"),
		OutBucket: os.Getenv("PROCESSED_BUCKET"),
		Owner:     owner,
		Log:       logger,
	}

	logger.Info("worker started", "owner", owner, "env", env)
	return c.Run(ctx)
}

// workerTelemetry stamps each EMF line with the current DLQ depth.
type workerTelemetry struct {
	rec *telemetry.Recorder
	dlq *awsx.SQS
}

func (t *workerTelemetry) Job(ctx context.Context, jobID string, res job.Result) error {
	m := telemetry.Metrics{
		DurationMs:     res.TranscodeMs,
		CompressionPct: res.CompressionPct(),
	}
	if depth, _, err := t.dlq.Depth(ctx); err == nil {
		m.DLQMessages = depth
	}
	return t.rec.Job(jobID, m)
}

// queueAdapter maps the shared SQS client onto the consumer's Queue port.
type queueAdapter struct{ q *awsx.SQS }

func (a queueAdapter) Receive(ctx context.Context, max int) ([]consumer.Message, error) {
	msgs, err := a.q.Receive(ctx, max)
	if err != nil {
		return nil, err
	}
	out := make([]consumer.Message, len(msgs))
	for i, m := range msgs {
		out[i] = consumer.Message{ReceiptHandle: m.ReceiptHandle, Body: m.Body, ReceiveCount: m.ReceiveCount}
	}
	return out, nil
}

func (a queueAdapter) Delete(ctx context.Context, receiptHandle string) error {
	return a.q.Delete(ctx, receiptHandle)
}

func (a queueAdapter) ExtendVisibility(ctx context.Context, receiptHandle string, seconds int32) error {
	return a.q.ExtendVisibility(ctx, receiptHandle, seconds)
}

func runLocal(input, out string) error {
	res, err := transcoder.Process(context.Background(), input, out)
	if err != nil {
		return err
	}

	compression := res.CompressionPct()

	fmt.Printf("source     %s\n", input)
	fmt.Printf("media      %.2fs %dx%d\n", res.DurationSec, res.Width, res.Height)
	fmt.Printf("output     %s (%d bytes, %.1f%% smaller, %dms)\n",
		out, res.OutputBytes, compression, res.TranscodeMs)
	fmt.Printf("play       cd %s && python3 -m http.server 8080\n", out)
	fmt.Printf("           open http://localhost:8080/master.m3u8\n")
	return nil
}
