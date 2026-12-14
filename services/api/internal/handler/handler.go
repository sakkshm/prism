// Package handler is the prism control plane. Routes are wired with the stdlib
// mux; every AWS dependency is an interface so the handlers test without it.
package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/sakkshm/prism/internal/job"
	"github.com/sakkshm/prism/services/api/internal/web"
)

// ErrNotFound is what Store.Get returns for an unknown job id.
var ErrNotFound = job.ErrNotFound

// Store is the subset of the job table the API needs.
type Store interface {
	Create(ctx context.Context, j job.Job) error
	Get(ctx context.Context, id string) (job.Job, error)
	List(ctx context.Context, limit int) ([]job.Job, error)
}

// Presigner mints the browser upload URL. The API never touches raw bytes.
type Presigner interface {
	PresignPut(ctx context.Context, bucket, key, contentType string, ttl time.Duration) (string, error)
}

// Blob serves rendered outputs, so HLS segment requests never need a signed URL
// of their own.
type Blob interface {
	Open(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error)
}

// Metrics reads live queue and task counts for the console strip.
type Metrics interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

// Snapshot is the JSON shape the UI polls.
type Snapshot struct {
	QueueVisible   int64 `json:"queue_visible"`
	QueueInFlight  int64 `json:"queue_in_flight"`
	DLQVisible     int64 `json:"dlq_visible"`
	WorkersRunning int64 `json:"workers_running"`
}

// Config is everything the handlers need that is not a client.
type Config struct {
	RawBucket       string
	ProcessedBucket string
	MaxUploadBytes  int64
	UploadTTL       time.Duration
	JobTTL          time.Duration
	Revision        string
	SimulateCrash   bool
	Now             func() time.Time
	NewID           func() string
	Log             *slog.Logger
}

type Handler struct {
	cfg     Config
	store   Store
	presign Presigner
	blob    Blob
	metrics Metrics
	mux     *http.ServeMux
}

// New validates config, applies defaults and builds the router.
func New(cfg Config, store Store, presign Presigner, blob Blob, metrics Metrics) (*Handler, error) {
	if cfg.RawBucket == "" || cfg.ProcessedBucket == "" {
		return nil, errors.New("handler: raw and processed bucket names are required")
	}
	if store == nil || presign == nil || blob == nil || metrics == nil {
		return nil, errors.New("handler: store, presigner, blob and metrics are required")
	}
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = 512 << 20
	}
	if cfg.UploadTTL <= 0 {
		cfg.UploadTTL = 15 * time.Minute
	}
	if cfg.JobTTL <= 0 {
		cfg.JobTTL = 7 * 24 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewID == nil {
		cfg.NewID = randomID
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}

	h := &Handler{cfg: cfg, store: store, presign: presign, blob: blob, metrics: metrics}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/jobs", h.createJob)
	mux.HandleFunc("GET /v1/jobs", h.listJobs)
	mux.HandleFunc("GET /v1/jobs/{id}", h.getJob)
	mux.HandleFunc("GET /v1/jobs/{id}/media/{path...}", h.media)
	mux.HandleFunc("GET /v1/metrics", h.snapshot)
	mux.HandleFunc("GET /healthz", h.health)
	mux.Handle("GET /jobs/{id}", web.JobPage())
	mux.Handle("GET /", web.Handler())
	h.mux = mux

	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	if h.cfg.SimulateCrash {
		// Used by the CodeDeploy rollback drill: unhealthy target, alarm, revert.
		h.cfg.Log.Warn("health check failed on purpose", "revision", h.cfg.Revision)
		http.Error(w, "simulated crash", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok\n"))
}

func (h *Handler) snapshot(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	s, err := h.metrics.Snapshot(ctx)
	if err != nil {
		h.cfg.Log.Warn("metrics unavailable", "err", err)
		writeError(w, http.StatusBadGateway, "metrics unavailable")
		return
	}
	writeJSON(w, http.StatusOK, snapshotResponse{Snapshot: s, Revision: h.cfg.Revision})
}

type snapshotResponse struct {
	Snapshot
	Revision string `json:"revision"`
}

func randomID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
