// Package consumer owns the worker loop: long poll SQS, claim the job,
// transcode, upload, complete, delete. Everything external is an interface so
// the control flow is testable without AWS.
package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/sakkshm/prism/internal/job"
)

// Message is the part of an SQS message the pipeline uses.
type Message struct {
	ReceiptHandle string
	Body          string
	ReceiveCount  int
}

// Queue is the SQS surface the loop needs.
type Queue interface {
	Receive(ctx context.Context, max int) ([]Message, error)
	Delete(ctx context.Context, receiptHandle string) error
	ExtendVisibility(ctx context.Context, receiptHandle string, seconds int32) error
}

// Claim outcomes. Claim also returns the current item when returning
// ErrAlreadyClaimed so the caller can tell a finished job from a running one.
var (
	ErrAlreadyClaimed = job.ErrAlreadyClaimed
	ErrNotFound       = job.ErrNotFound
)

type JobStore interface {
	Claim(ctx context.Context, jobID, owner string) (job.Job, error)
	// Touch refreshes claimed_at so a long transcode keeps its claim.
	Touch(ctx context.Context, jobID string) error
	Complete(ctx context.Context, jobID string, res job.Result) error
	Fail(ctx context.Context, jobID, reason string) error
	// Release returns a retryable failure to PENDING for the next delivery.
	Release(ctx context.Context, jobID string) error
}

// Blob is the S3 surface. UploadDir uploads dir recursively under prefix.
type Blob interface {
	Download(ctx context.Context, bucket, key, path string) error
	UploadDir(ctx context.Context, bucket, prefix, dir string) error
}

type Processor interface {
	Process(ctx context.Context, input, outDir string) (job.Result, error)
}

// Telemetry records one finished job. Optional; a nil Telemetry is skipped.
type Telemetry interface {
	Job(ctx context.Context, jobID string, res job.Result) error
}

// ProcessorFunc adapts transcoder.Process to Processor.
type ProcessorFunc func(ctx context.Context, input, outDir string) (job.Result, error)

func (f ProcessorFunc) Process(ctx context.Context, input, outDir string) (job.Result, error) {
	return f(ctx, input, outDir)
}

// Consumer is the long-poll loop. Zero values mean "use the default".
type Consumer struct {
	Queue      Queue
	Store      JobStore
	Blob       Blob
	Processor  Processor
	Telemetry  Telemetry
	RawBucket  string
	OutBucket  string
	Owner      string
	WorkDir    string
	Heartbeat  time.Duration // default 20s
	MaxReceive int           // default 3, must match the queue redrive policy
	Log        *slog.Logger
}

// Run polls until ctx is cancelled. Per-message failures are logged and the
// message is left alone so SQS redelivers it.
func (c *Consumer) Run(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return nil
		}

		msgs, err := c.Queue.Receive(ctx, 10)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			c.log().Error("receive failed", "err", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
			continue
		}

		for _, m := range msgs {
			if err := c.Handle(ctx, m); err != nil {
				c.log().Error("message failed, leaving for redelivery",
					"err", err, "receive_count", m.ReceiveCount)
			}
		}
	}
}

// Handle processes one message. It returns an error without deleting the
// message when the work should be retried or dead-lettered.
func (c *Consumer) Handle(ctx context.Context, m Message) error {
	key, err := keyFromBody(m.Body)
	if err != nil {
		return fmt.Errorf("bad message body: %w", err)
	}
	id, ok := job.ParseRawKey(key)
	if !ok {
		return fmt.Errorf("key %q is not under %s", key, job.RawPrefix)
	}

	j, err := c.Store.Claim(ctx, id, c.Owner)
	switch {
	case errors.Is(err, ErrAlreadyClaimed):
		if j.Status == job.StatusFailed {
			// Out of attempts. Leave it so SQS moves it to the DLQ.
			return fmt.Errorf("job %s already failed", id)
		}
		c.log().Info("duplicate delivery, dropping", "job_id", id)
		return c.Queue.Delete(ctx, m.ReceiptHandle)
	case errors.Is(err, ErrNotFound):
		c.log().Warn("no job record, dropping", "job_id", id)
		return c.Queue.Delete(ctx, m.ReceiptHandle)
	case err != nil:
		return fmt.Errorf("claim %s: %w", id, err)
	}

	stop := c.heartbeat(ctx, j.ID, m.ReceiptHandle)
	defer stop()

	if err := c.process(ctx, j, key); err != nil {
		if m.ReceiveCount >= c.maxReceive() {
			c.log().Error("giving up", "job_id", id, "receive_count", m.ReceiveCount, "err", err)
			if ferr := c.Store.Fail(ctx, id, err.Error()); ferr != nil {
				c.log().Error("mark failed", "job_id", id, "err", ferr)
			}
		} else if rerr := c.Store.Release(ctx, id); rerr != nil {
			c.log().Error("release claim", "job_id", id, "err", rerr)
		}
		return err
	}

	return c.Queue.Delete(ctx, m.ReceiptHandle)
}

func (c *Consumer) process(ctx context.Context, j job.Job, key string) error {
	dir := filepath.Join(c.workDir(), j.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	input := filepath.Join(dir, "input"+filepath.Ext(j.Filename))
	if err := c.Blob.Download(ctx, c.RawBucket, key, input); err != nil {
		return fmt.Errorf("download %s: %w", key, err)
	}

	outDir := filepath.Join(dir, "out")
	res, err := c.Processor.Process(ctx, input, outDir)
	if err != nil {
		return fmt.Errorf("transcode: %w", err)
	}

	if err := c.Blob.UploadDir(ctx, c.OutBucket, job.OutputPrefix+j.ID, outDir); err != nil {
		return fmt.Errorf("upload outputs: %w", err)
	}
	if err := c.Store.Complete(ctx, j.ID, res); err != nil {
		return fmt.Errorf("complete: %w", err)
	}
	// Telemetry is best effort: a lost metric must never fail a finished job.
	if c.Telemetry != nil {
		if err := c.Telemetry.Job(ctx, j.ID, res); err != nil {
			c.log().Warn("telemetry failed", "job_id", j.ID, "err", err)
		}
	}
	return nil
}

// heartbeat extends the message visibility and refreshes the job claim until
// the returned stop func is called. Without it a multi-minute transcode would
// be redelivered and double-processed.
func (c *Consumer) heartbeat(ctx context.Context, jobID, receiptHandle string) (stop func()) {
	interval := c.Heartbeat
	if interval <= 0 {
		interval = 20 * time.Second
	}
	extend := int32(interval.Seconds() * 3)

	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				ectx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := c.Store.Touch(ectx, jobID); err != nil {
					c.log().Warn("claim touch failed", "err", err, "job_id", jobID)
				}
				if err := c.Queue.ExtendVisibility(ectx, receiptHandle, extend); err != nil {
					c.log().Warn("visibility extend failed", "err", err)
				}
				cancel()
			}
		}
	}()

	return func() {
		close(done)
		<-finished
	}
}

func (c *Consumer) workDir() string {
	if c.WorkDir != "" {
		return c.WorkDir
	}
	return os.TempDir()
}

func (c *Consumer) maxReceive() int {
	if c.MaxReceive > 0 {
		return c.MaxReceive
	}
	return 3
}

func (c *Consumer) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

type s3Event struct {
	Records []struct {
		S3 struct {
			Object struct {
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
	} `json:"Records"`
}

// keyFromBody pulls the object key out of an S3 event notification. S3 sends
// one record per message and url-encodes the key, with '+' for spaces.
func keyFromBody(body string) (string, error) {
	var ev s3Event
	if err := json.Unmarshal([]byte(body), &ev); err != nil {
		return "", err
	}
	if len(ev.Records) == 0 {
		return "", errors.New("no records")
	}
	key, err := url.QueryUnescape(ev.Records[0].S3.Object.Key)
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", errors.New("empty object key")
	}
	return key, nil
}
