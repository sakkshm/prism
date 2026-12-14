package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sakkshm/prism/internal/job"
)

// --- fakes ------------------------------------------------------------------

type fakeStore struct {
	jobs      map[string]job.Job
	listed    []job.Job
	created   []job.Job
	createErr error
	getErr    error
	listErr   error
}

func (f *fakeStore) Create(_ context.Context, j job.Job) error {
	if f.createErr != nil {
		return f.createErr
	}
	if f.jobs == nil {
		f.jobs = map[string]job.Job{}
	}
	f.jobs[j.ID] = j
	f.created = append(f.created, j)
	return nil
}

func (f *fakeStore) Get(_ context.Context, id string) (job.Job, error) {
	if f.getErr != nil {
		return job.Job{}, f.getErr
	}
	j, ok := f.jobs[id]
	if !ok {
		return job.Job{}, ErrNotFound
	}
	return j, nil
}

func (f *fakeStore) List(_ context.Context, _ int) ([]job.Job, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listed, nil
}

type presignCall struct {
	bucket, key, contentType string
	ttl                      time.Duration
}

type fakePresigner struct {
	url  string
	err  error
	call *presignCall
}

func (f *fakePresigner) PresignPut(_ context.Context, bucket, key, contentType string, ttl time.Duration) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.call = &presignCall{bucket: bucket, key: key, contentType: contentType, ttl: ttl}
	if f.url == "" {
		return "https://s3.example/" + key, nil
	}
	return f.url, nil
}

type fakeBlob struct {
	objects    map[string]string
	err        error
	openKey    string
	openBucket string
}

func (f *fakeBlob) Open(_ context.Context, bucket, key string) (io.ReadCloser, int64, error) {
	f.openBucket, f.openKey = bucket, key
	if f.err != nil {
		return nil, 0, f.err
	}
	body, ok := f.objects[key]
	if !ok {
		return nil, 0, errors.New("no such key")
	}
	return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
}

type fakeMetrics struct {
	snap Snapshot
	err  error
}

func (f *fakeMetrics) Snapshot(_ context.Context) (Snapshot, error) {
	return f.snap, f.err
}

// --- harness ----------------------------------------------------------------

type harness struct {
	h       *Handler
	store   *fakeStore
	presign *fakePresigner
	blob    *fakeBlob
	metrics *fakeMetrics
}

func newHarness(t *testing.T, mutate func(*Config)) *harness {
	t.Helper()

	fs := &fakeStore{}
	fp := &fakePresigner{}
	fb := &fakeBlob{objects: map[string]string{}}
	fm := &fakeMetrics{}

	cfg := Config{
		RawBucket:       "raw-bucket",
		ProcessedBucket: "processed-bucket",
		MaxUploadBytes:  1 << 20,
		UploadTTL:       10 * time.Minute,
		JobTTL:          time.Hour,
		Revision:        "rev-1",
		Now:             func() time.Time { return time.Unix(1_700_000_000, 0) },
		NewID:           func() string { return "job123" },
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if mutate != nil {
		mutate(&cfg)
	}

	h, err := New(cfg, fs, fp, fb, fm)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &harness{h: h, store: fs, presign: fp, blob: fb, metrics: fm}
}

func (x *harness) do(method, target, body string) *httptest.ResponseRecorder {
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	rec := httptest.NewRecorder()
	x.h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

// --- create -----------------------------------------------------------------

func TestCreateJob(t *testing.T) {
	x := newHarness(t, nil)

	rec := x.do(http.MethodPost, "/v1/jobs", `{"filename":"clip.mp4","size_bytes":2048}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}

	got := decode[createJobResponse](t, rec)
	if got.JobID != "job123" {
		t.Errorf("job id = %q", got.JobID)
	}
	if got.Key != "uploads/job123/clip.mp4" {
		t.Errorf("key = %q", got.Key)
	}
	if got.ContentType != "video/mp4" {
		t.Errorf("content type = %q", got.ContentType)
	}
	if got.ExpiresIn != 600 {
		t.Errorf("expires in = %d", got.ExpiresIn)
	}

	if x.presign.call == nil {
		t.Fatal("presign was not called")
	}
	if x.presign.call.bucket != "raw-bucket" || x.presign.call.key != got.Key {
		t.Errorf("presigned %s/%s", x.presign.call.bucket, x.presign.call.key)
	}
	if x.presign.call.contentType != "video/mp4" {
		t.Errorf("presigned content type = %q", x.presign.call.contentType)
	}
	if x.presign.call.ttl != 10*time.Minute {
		t.Errorf("presigned ttl = %s", x.presign.call.ttl)
	}

	if len(x.store.created) != 1 {
		t.Fatalf("created %d records", len(x.store.created))
	}
	stored := x.store.created[0]
	if stored.Status != job.StatusPending {
		t.Errorf("stored status = %q", stored.Status)
	}
	if stored.RawKey != got.Key {
		t.Errorf("stored raw key = %q", stored.RawKey)
	}
	if stored.ExpiresAtUnix != 1_700_003_600 {
		t.Errorf("stored ttl = %d", stored.ExpiresAtUnix)
	}
}

func TestCreateJobUsesBaseName(t *testing.T) {
	x := newHarness(t, nil)

	rec := x.do(http.MethodPost, "/v1/jobs", `{"filename":"../../etc/clip.MOV","size_bytes":10}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	got := decode[createJobResponse](t, rec)
	if got.Key != "uploads/job123/clip.MOV" {
		t.Errorf("key = %q", got.Key)
	}
	if got.ContentType != "video/quicktime" {
		t.Errorf("content type = %q", got.ContentType)
	}
}

func TestCreateJobRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"not json", `nope`},
		{"unknown field", `{"filename":"clip.mp4","size_bytes":10,"exec":true}`},
		{"missing filename", `{"size_bytes":10}`},
		{"bad extension", `{"filename":"clip.txt","size_bytes":10}`},
		{"zero size", `{"filename":"clip.mp4","size_bytes":0}`},
		{"negative size", `{"filename":"clip.mp4","size_bytes":-1}`},
		{"over limit", `{"filename":"clip.mp4","size_bytes":2097153}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newHarness(t, nil)
			rec := x.do(http.MethodPost, "/v1/jobs", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body)
			}
			if x.presign.call != nil {
				t.Error("presigned despite bad request")
			}
			if len(x.store.created) != 0 {
				t.Error("wrote a job despite bad request")
			}
		})
	}
}

func TestCreateJobPresignFailureWritesNothing(t *testing.T) {
	x := newHarness(t, nil)
	x.presign.err = errors.New("sts expired")

	rec := x.do(http.MethodPost, "/v1/jobs", `{"filename":"clip.mp4","size_bytes":10}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if len(x.store.created) != 0 {
		t.Error("store wrote a job after a failed presign")
	}
}

func TestCreateJobStoreFailure(t *testing.T) {
	x := newHarness(t, nil)
	x.store.createErr = errors.New("throttled")

	rec := x.do(http.MethodPost, "/v1/jobs", `{"filename":"clip.mp4","size_bytes":10}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// --- list -------------------------------------------------------------------

func TestListJobsNewestFirst(t *testing.T) {
	x := newHarness(t, nil)
	x.store.listed = []job.Job{
		{ID: "a", Filename: "a.mp4", CreatedAtUnix: 100},
		{ID: "c", Filename: "c.mp4", CreatedAtUnix: 300},
		{ID: "b", Filename: "b.mp4", CreatedAtUnix: 200},
	}

	rec := x.do(http.MethodGet, "/v1/jobs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	got := decode[struct {
		Jobs []jobView `json:"jobs"`
	}](t, rec)
	if len(got.Jobs) != 3 {
		t.Fatalf("got %d jobs", len(got.Jobs))
	}
	for i, want := range []string{"c", "b", "a"} {
		if got.Jobs[i].ID != want {
			t.Errorf("position %d = %q, want %q", i, got.Jobs[i].ID, want)
		}
	}
}

func TestListJobsRejectsBadLimit(t *testing.T) {
	x := newHarness(t, nil)

	for _, q := range []string{"?limit=0", "?limit=-3", "?limit=abc"} {
		rec := x.do(http.MethodGet, "/v1/jobs"+q, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", q, rec.Code)
		}
	}
}

func TestListJobsStoreFailure(t *testing.T) {
	x := newHarness(t, nil)
	x.store.listErr = errors.New("scan failed")

	rec := x.do(http.MethodGet, "/v1/jobs", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// --- get --------------------------------------------------------------------

func TestGetCompletedJobHasMedia(t *testing.T) {
	x := newHarness(t, nil)
	x.store.jobs = map[string]job.Job{
		"abc": {
			ID: "abc", Filename: "clip.mp4", Status: job.StatusCompleted,
			CreatedAtUnix: 100, DurationSec: 8.4, Width: 1280, Height: 720,
			Renditions: []string{"720p", "480p"}, TranscodeMs: 2500,
		},
	}

	rec := x.do(http.MethodGet, "/v1/jobs/abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	got := decode[jobView](t, rec)
	if got.ID != "abc" || got.Status != "COMPLETED" {
		t.Errorf("got %+v", got)
	}
	if got.Media == nil {
		t.Fatal("completed job has no media")
	}
	if got.Media.Master != "/v1/jobs/abc/media/master.m3u8" {
		t.Errorf("master = %q", got.Media.Master)
	}
	if got.Media.Poster != "/v1/jobs/abc/media/thumb_poster.webp" {
		t.Errorf("poster = %q", got.Media.Poster)
	}
	if got.Media.Storyboard != "/v1/jobs/abc/media/storyboard.webp" {
		t.Errorf("storyboard = %q", got.Media.Storyboard)
	}
}

func TestPendingJobHasNoMedia(t *testing.T) {
	x := newHarness(t, nil)
	x.store.jobs = map[string]job.Job{"abc": {ID: "abc", Status: job.StatusPending}}

	rec := x.do(http.MethodGet, "/v1/jobs/abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := decode[jobView](t, rec); got.Media != nil {
		t.Errorf("pending job has media: %+v", got.Media)
	}
}

func TestGetJobNotFound(t *testing.T) {
	x := newHarness(t, nil)

	rec := x.do(http.MethodGet, "/v1/jobs/missing", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetJobStoreError(t *testing.T) {
	x := newHarness(t, nil)
	x.store.getErr = errors.New("throttled")

	rec := x.do(http.MethodGet, "/v1/jobs/abc", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// --- media ------------------------------------------------------------------

func TestMediaProxiesFromProcessedBucket(t *testing.T) {
	x := newHarness(t, nil)
	x.blob.objects["outputs/abc/stream_720p/seg000.ts"] = "segment-bytes"

	rec := x.do(http.MethodGet, "/v1/jobs/abc/media/stream_720p/seg000.ts", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "video/mp2t" {
		t.Errorf("content type = %q", got)
	}
	if got := rec.Header().Get("Content-Length"); got != "13" {
		t.Errorf("content length = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=3600" {
		t.Errorf("cache control = %q", got)
	}
	if x.blob.openBucket != "processed-bucket" {
		t.Errorf("read from %q", x.blob.openBucket)
	}
	if x.blob.openKey != "outputs/abc/stream_720p/seg000.ts" {
		t.Errorf("read key = %q", x.blob.openKey)
	}
	if rec.Body.String() != "segment-bytes" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestPlaylistIsNotCached(t *testing.T) {
	x := newHarness(t, nil)
	x.blob.objects["outputs/abc/master.m3u8"] = "#EXTM3U\n"

	rec := x.do(http.MethodGet, "/v1/jobs/abc/media/master.m3u8", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/vnd.apple.mpegurl" {
		t.Errorf("content type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("cache control = %q", got)
	}
}

func TestMediaMissingOutputIs404(t *testing.T) {
	x := newHarness(t, nil)

	rec := x.do(http.MethodGet, "/v1/jobs/abc/media/master.m3u8", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestMediaRejectsBadPaths(t *testing.T) {
	bad := []string{
		"/v1/jobs/abc/media/notes.txt",
		"/v1/jobs/abc/media/noext",
		"/v1/jobs/abc/media/%2e%2e%2fsecret.webp",
		"/v1/jobs/abc/media/sub%2f%2e%2e%2f%2e%2e%2fetc.webp",
		"/v1/jobs/abc/media/..%2f..%2fraw%2fclip.mp4",
	}
	for _, target := range bad {
		x := newHarness(t, nil)
		rec := x.do(http.MethodGet, target, "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", target, rec.Code)
		}
		if x.blob.openKey != "" {
			t.Errorf("%s reached S3: %q", target, x.blob.openKey)
		}
	}
}

func TestJobPageServesHTML(t *testing.T) {
	x := newHarness(t, nil)

	rec := x.do(http.MethodGet, "/jobs/job-123", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("cache control = %q, want no-cache so polls never serve a stale page", cc)
	}
	body := rec.Body.String()
	for _, want := range []string{"prism job", "job.js", "renditions"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
}

func TestMediaRejectsInvalidJobID(t *testing.T) {
	x := newHarness(t, nil)

	rec := x.do(http.MethodGet, "/v1/jobs/..%2f..%2fetc/media/master.m3u8", "")
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 4xx", rec.Code)
	}
	if x.blob.openKey != "" {
		t.Errorf("reached S3: %q", x.blob.openKey)
	}
}

// allowedMediaPath is the trust boundary; test it directly too.
func TestAllowedMediaPath(t *testing.T) {
	cases := []struct {
		clean, raw string
		ok         bool
	}{
		{"master.m3u8", "master.m3u8", true},
		{"stream_720p/seg000.ts", "stream_720p/seg000.ts", true},
		{"thumb_sm.webp", "thumb_sm.webp", true},
		{"notes.txt", "notes.txt", false},
		{"../master.m3u8", "../master.m3u8", false},
		{"a/../../master.m3u8", "a/../../master.m3u8", false},
		{"/master.m3u8", "/master.m3u8", false},
		{"master.m3u8", "", false},
		{"master.m3u8", "MASTER.M3U8", false},
	}
	for _, tc := range cases {
		if got := allowedMediaPath(tc.clean, tc.raw); got != tc.ok {
			t.Errorf("allowedMediaPath(%q, %q) = %v, want %v", tc.clean, tc.raw, got, tc.ok)
		}
	}
}

// --- metrics and health -----------------------------------------------------

func TestMetricsSnapshot(t *testing.T) {
	x := newHarness(t, nil)
	x.metrics.snap = Snapshot{QueueVisible: 4, QueueInFlight: 2, DLQVisible: 1, WorkersRunning: 3}

	rec := x.do(http.MethodGet, "/v1/metrics", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}

	var got struct {
		QueueVisible   int64  `json:"queue_visible"`
		QueueInFlight  int64  `json:"queue_in_flight"`
		DLQVisible     int64  `json:"dlq_visible"`
		WorkersRunning int64  `json:"workers_running"`
		Revision       string `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.QueueVisible != 4 || got.QueueInFlight != 2 || got.DLQVisible != 1 || got.WorkersRunning != 3 {
		t.Errorf("snapshot = %+v", got)
	}
	if got.Revision != "rev-1" {
		t.Errorf("revision = %q", got.Revision)
	}
}

func TestMetricsFailureIs502(t *testing.T) {
	x := newHarness(t, nil)
	x.metrics.err = errors.New("cloudwatch down")

	rec := x.do(http.MethodGet, "/v1/metrics", "")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

func TestHealth(t *testing.T) {
	x := newHarness(t, nil)
	rec := x.do(http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
	}
}

func TestHealthSimulatedCrash(t *testing.T) {
	x := newHarness(t, func(c *Config) { c.SimulateCrash = true })
	rec := x.do(http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestNewRequiresBucketsAndClients(t *testing.T) {
	cfg := Config{RawBucket: "raw", ProcessedBucket: "p"}
	if _, err := New(cfg, &fakeStore{}, &fakePresigner{}, &fakeBlob{}, &fakeMetrics{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := New(Config{ProcessedBucket: "p"}, &fakeStore{}, &fakePresigner{}, &fakeBlob{}, &fakeMetrics{}); err == nil {
		t.Error("accepted a missing raw bucket")
	}
	if _, err := New(cfg, nil, &fakePresigner{}, &fakeBlob{}, &fakeMetrics{}); err == nil {
		t.Error("accepted a nil store")
	}
}

// --- console ----------------------------------------------------------------

func TestConsoleIsEmbedded(t *testing.T) {
	x := newHarness(t, nil)

	for _, target := range []string{"/", "/app.js", "/style.css", "/hls.light.min.js"} {
		rec := x.do(http.MethodGet, target, "")
		if rec.Code != http.StatusOK {
			t.Errorf("%s status = %d", target, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("%s served an empty body", target)
		}
	}

	rec := x.do(http.MethodGet, "/", "")
	if !strings.Contains(rec.Body.String(), "prism console") {
		t.Error("index.html does not look like the console")
	}
}
