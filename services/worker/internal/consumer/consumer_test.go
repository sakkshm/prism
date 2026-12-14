package consumer

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sakkshm/prism/internal/job"
)

const testJobID = "job-1"

type fakeQueue struct {
	mu       sync.Mutex
	msgs     []Message
	deleted  []string
	extends  []int32
	extendCh chan struct{}
}

func (q *fakeQueue) Receive(ctx context.Context, _ int) ([]Message, error) {
	q.mu.Lock()
	if len(q.msgs) > 0 {
		m := q.msgs[0]
		q.msgs = q.msgs[1:]
		q.mu.Unlock()
		return []Message{m}, nil
	}
	q.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (q *fakeQueue) Delete(_ context.Context, handle string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.deleted = append(q.deleted, handle)
	return nil
}

func (q *fakeQueue) ExtendVisibility(_ context.Context, _ string, seconds int32) error {
	q.mu.Lock()
	q.extends = append(q.extends, seconds)
	ch := q.extendCh
	count := len(q.extends)
	q.mu.Unlock()
	if ch != nil && count <= cap(ch) {
		ch <- struct{}{}
	}
	return nil
}

func (q *fakeQueue) extendCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.extends)
}

type fakeStore struct {
	mu        sync.Mutex
	claimErr  error
	item      job.Job
	completed []job.Result
	failed    []string
	released  []string
	touches   int
}

func (s *fakeStore) Claim(_ context.Context, id, _ string) (job.Job, error) {
	j := s.item
	j.ID = id
	if s.claimErr != nil {
		return j, s.claimErr
	}
	j.Status = job.StatusProcessing
	return j, nil
}

func (s *fakeStore) Touch(_ context.Context, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touches++
	return nil
}

func (s *fakeStore) touchCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.touches
}

func (s *fakeStore) Complete(_ context.Context, _ string, res job.Result) error {
	s.completed = append(s.completed, res)
	return nil
}

func (s *fakeStore) Fail(_ context.Context, id, reason string) error {
	s.failed = append(s.failed, id+": "+reason)
	return nil
}

func (s *fakeStore) Release(_ context.Context, id string) error {
	s.released = append(s.released, id)
	return nil
}

type fakeBlob struct {
	downloads int
	uploads   []string
}

func (b *fakeBlob) Download(_ context.Context, _, _, path string) error {
	b.downloads++
	return os.WriteFile(path, []byte("fake video"), 0o644)
}

func (b *fakeBlob) UploadDir(_ context.Context, _, prefix, _ string) error {
	b.uploads = append(b.uploads, prefix)
	return nil
}

func newTestConsumer(t *testing.T) (*Consumer, *fakeQueue, *fakeStore, *fakeBlob) {
	t.Helper()
	q := &fakeQueue{}
	s := &fakeStore{item: job.Job{Filename: "my clip.mp4"}}
	b := &fakeBlob{}
	c := &Consumer{
		Queue:      q,
		Store:      s,
		Blob:       b,
		Processor:  ProcessorFunc(func(context.Context, string, string) (job.Result, error) { return job.Result{}, nil }),
		RawBucket:  "raw",
		OutBucket:  "out",
		Owner:      "task-1",
		WorkDir:    t.TempDir(),
		Heartbeat:  time.Hour,
		MaxReceive: 3,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return c, q, s, b
}

func s3Body(key string) string {
	// S3 url-encodes spaces as '+' and leaves slashes alone.
	return `{"Records":[{"s3":{"object":{"key":"` + strings.ReplaceAll(key, " ", "+") + `"}}}]}`
}

func uploadMessage(receiveCount int) Message {
	return Message{
		ReceiptHandle: "rh-1",
		Body:          s3Body("uploads/job-1/my clip.mp4"),
		ReceiveCount:  receiveCount,
	}
}

func TestHandleSuccess(t *testing.T) {
	c, q, s, b := newTestConsumer(t)
	c.Processor = ProcessorFunc(func(_ context.Context, in, out string) (job.Result, error) {
		if _, err := os.Stat(in); err != nil {
			t.Errorf("input not downloaded: %v", err)
		}
		if err := os.MkdirAll(out, 0o755); err != nil {
			t.Fatal(err)
		}
		return job.Result{DurationSec: 6, Width: 1280, Height: 720}, nil
	})

	if err := c.Handle(context.Background(), uploadMessage(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(q.deleted) != 1 || q.deleted[0] != "rh-1" {
		t.Errorf("deleted = %v, want [rh-1]", q.deleted)
	}
	if b.downloads != 1 {
		t.Errorf("downloads = %d, want 1", b.downloads)
	}
	if len(b.uploads) != 1 || b.uploads[0] != "outputs/job-1" {
		t.Errorf("uploads = %v, want [outputs/job-1]", b.uploads)
	}
	if len(s.completed) != 1 {
		t.Errorf("completed = %d, want 1", len(s.completed))
	}
	if len(s.failed) != 0 {
		t.Errorf("failed = %v, want none", s.failed)
	}
}

func TestHandleDuplicateIsDeleted(t *testing.T) {
	c, q, s, _ := newTestConsumer(t)
	s.claimErr = ErrAlreadyClaimed
	s.item.Status = job.StatusProcessing

	if err := c.Handle(context.Background(), uploadMessage(2)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(q.deleted) != 1 {
		t.Errorf("deleted = %v, want the duplicate to be dropped", q.deleted)
	}
	if len(s.completed) != 0 {
		t.Error("duplicate must not complete the job again")
	}
}

func TestHandleFailedJobLeavesForDLQ(t *testing.T) {
	c, q, s, _ := newTestConsumer(t)
	s.claimErr = ErrAlreadyClaimed
	s.item.Status = job.StatusFailed

	if err := c.Handle(context.Background(), uploadMessage(4)); err == nil {
		t.Fatal("Handle = nil, want an error so the message keeps flowing to the DLQ")
	}
	if len(q.deleted) != 0 {
		t.Errorf("deleted = %v, want none", q.deleted)
	}
}

func TestHandleUnknownJobIsDeleted(t *testing.T) {
	c, q, s, _ := newTestConsumer(t)
	s.claimErr = ErrNotFound

	if err := c.Handle(context.Background(), uploadMessage(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(q.deleted) != 1 {
		t.Errorf("deleted = %v, want 1", q.deleted)
	}
}

func TestHandleMarksFailedOnLastAttempt(t *testing.T) {
	c, q, s, _ := newTestConsumer(t)
	c.Processor = ProcessorFunc(func(context.Context, string, string) (job.Result, error) {
		return job.Result{}, os.ErrInvalid
	})

	if err := c.Handle(context.Background(), uploadMessage(3)); err == nil {
		t.Fatal("Handle = nil, want error")
	}
	if len(s.failed) != 1 {
		t.Fatalf("failed = %v, want the job marked FAILED", s.failed)
	}
	if len(q.deleted) != 0 {
		t.Error("last attempt must not delete, the message has to reach the DLQ")
	}
}

func TestHandleKeepsMessageBeforeLastAttempt(t *testing.T) {
	c, q, s, _ := newTestConsumer(t)
	c.Processor = ProcessorFunc(func(context.Context, string, string) (job.Result, error) {
		return job.Result{}, os.ErrInvalid
	})

	if err := c.Handle(context.Background(), uploadMessage(1)); err == nil {
		t.Fatal("Handle = nil, want error")
	}
	if len(s.failed) != 0 {
		t.Errorf("failed = %v, want none before the last attempt", s.failed)
	}
	if len(s.released) != 1 {
		t.Errorf("released = %v, want the claim returned for the next delivery", s.released)
	}
	if len(q.deleted) != 0 {
		t.Errorf("deleted = %v, want none", q.deleted)
	}
}

func TestHandleBadBodyIsNotDeleted(t *testing.T) {
	c, q, _, _ := newTestConsumer(t)
	for _, body := range []string{"", "{}", `{"Records":[]}`, "not json"} {
		if err := c.Handle(context.Background(), Message{Body: body}); err == nil {
			t.Errorf("body %q: Handle = nil, want error", body)
		}
	}
	if len(q.deleted) != 0 {
		t.Errorf("deleted = %v, want none", q.deleted)
	}
}

func TestHandleIgnoresKeyOutsideUploads(t *testing.T) {
	c, q, _, _ := newTestConsumer(t)
	m := Message{ReceiptHandle: "rh-1", Body: s3Body("elsewhere/job-1/x.mp4")}
	if err := c.Handle(context.Background(), m); err == nil {
		t.Fatal("Handle = nil, want error")
	}
	if len(q.deleted) != 0 {
		t.Errorf("deleted = %v, want none", q.deleted)
	}
}

func TestHeartbeatExtendsUntilStopped(t *testing.T) {
	c, q, s, _ := newTestConsumer(t)
	q.extendCh = make(chan struct{}, 8)
	c.Heartbeat = 5 * time.Millisecond

	started := make(chan struct{})
	release := make(chan struct{})
	c.Processor = ProcessorFunc(func(context.Context, string, string) (job.Result, error) {
		close(started)
		<-release
		return job.Result{}, nil
	})

	done := make(chan error, 1)
	go func() { done <- c.Handle(context.Background(), uploadMessage(1)) }()

	<-started
	for i := 0; i < 2; i++ {
		select {
		case <-q.extendCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("heartbeat fired only %d times", q.extendCount())
		}
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Handle: %v", err)
	}

	settled := q.extendCount()
	touched := s.touchCount()
	time.Sleep(30 * time.Millisecond)
	if now := q.extendCount(); now != settled {
		t.Errorf("heartbeat still running after Handle returned: %d -> %d", settled, now)
	}
	if touched < 2 {
		t.Errorf("claim touched %d times, want at least 2", touched)
	}
}

func TestRunReturnsOnCancel(t *testing.T) {
	c, _, _, _ := newTestConsumer(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()

	time.Sleep(10 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestKeyFromBody(t *testing.T) {
	got, err := keyFromBody(`{"Records":[{"s3":{"object":{"key":"uploads/job-1/my+clip.mp4"}}}]}`)
	if err != nil {
		t.Fatalf("keyFromBody: %v", err)
	}
	if want := "uploads/job-1/my clip.mp4"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}

	for _, body := range []string{
		"not json",
		`{}`,
		`{"Records":[]}`,
		`{"Records":[{"s3":{"object":{"key":""}}}]}`,
	} {
		if _, err := keyFromBody(body); err == nil {
			t.Errorf("body %q: want error", body)
		}
	}
}
