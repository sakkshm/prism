package handler

import (
	"errors"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/sakkshm/prism/internal/job"
)

type createJobRequest struct {
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
}

type createJobResponse struct {
	JobID       string `json:"job_id"`
	Key         string `json:"key"`
	UploadURL   string `json:"upload_url"`
	ContentType string `json:"content_type"`
	ExpiresIn   int    `json:"expires_in"`
}

type mediaView struct {
	Master     string `json:"master"`
	Poster     string `json:"poster"`
	Small      string `json:"small"`
	Storyboard string `json:"storyboard"`
}

type jobView struct {
	ID          string     `json:"id"`
	Filename    string     `json:"filename"`
	Status      string     `json:"status"`
	CreatedAt   int64      `json:"created_at"`
	SizeBytes   int64      `json:"size_bytes,omitempty"`
	DurationSec float64    `json:"duration_sec,omitempty"`
	Width       int        `json:"width,omitempty"`
	Height      int        `json:"height,omitempty"`
	Renditions  []string   `json:"renditions,omitempty"`
	TranscodeMs int64      `json:"transcode_ms,omitempty"`
	Error       string     `json:"error,omitempty"`
	Media       *mediaView `json:"media,omitempty"`
}

func (h *Handler) createJob(w http.ResponseWriter, r *http.Request) {
	var req createJobRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, `expected {"filename":"clip.mp4","size_bytes":123}`)
		return
	}

	name := filepath.Base(strings.TrimSpace(req.Filename))
	switch {
	case name == "" || name == "." || name == "/":
		writeError(w, http.StatusBadRequest, "filename is required")
		return
	case !job.ValidFilename(name):
		writeError(w, http.StatusBadRequest, "filename must end in .mp4, .mov, .webm or .mkv")
		return
	case req.SizeBytes <= 0:
		writeError(w, http.StatusBadRequest, "size_bytes must be positive")
		return
	case req.SizeBytes > h.cfg.MaxUploadBytes:
		writeError(w, http.StatusBadRequest, "file is larger than the "+strconv.FormatInt(h.cfg.MaxUploadBytes>>20, 10)+" MB limit")
		return
	}

	now := h.cfg.Now()
	id := h.cfg.NewID()
	key := job.RawKey(id, name)
	contentType := job.ContentType(name)

	// Presign before writing the record: a failed presign must not leave a job
	// that no browser can ever upload to.
	uploadURL, err := h.presign.PresignPut(r.Context(), h.cfg.RawBucket, key, contentType, h.cfg.UploadTTL)
	if err != nil {
		h.cfg.Log.Error("presign failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not create upload url")
		return
	}

	record := job.Job{
		ID:            id,
		Filename:      name,
		SizeBytes:     req.SizeBytes,
		Status:        job.StatusPending,
		RawKey:        key,
		CreatedAtUnix: now.Unix(),
		ExpiresAtUnix: now.Add(h.cfg.JobTTL).Unix(),
	}
	if err := h.store.Create(r.Context(), record); err != nil {
		h.cfg.Log.Error("create job failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not create job")
		return
	}

	writeJSON(w, http.StatusCreated, createJobResponse{
		JobID:       id,
		Key:         key,
		UploadURL:   uploadURL,
		ContentType: contentType,
		ExpiresIn:   int(h.cfg.UploadTTL.Seconds()),
	})
}

func (h *Handler) listJobs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = min(n, 100)
	}

	jobs, err := h.store.List(r.Context(), limit)
	if err != nil {
		h.cfg.Log.Error("list jobs failed", "err", err)
		writeError(w, http.StatusInternalServerError, "could not list jobs")
		return
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].CreatedAtUnix > jobs[j].CreatedAtUnix })

	views := make([]jobView, 0, len(jobs))
	for _, j := range jobs {
		views = append(views, viewOf(j))
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": views})
}

func (h *Handler) getJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(id) {
		writeError(w, http.StatusBadRequest, "invalid job id")
		return
	}

	j, err := h.store.Get(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "job not found")
		return
	case err != nil:
		h.cfg.Log.Error("get job failed", "err", err, "job_id", id)
		writeError(w, http.StatusInternalServerError, "could not read job")
		return
	}
	writeJSON(w, http.StatusOK, viewOf(j))
}

// media streams a rendered file straight from S3. No DynamoDB read per segment:
// the object key is built from the unguessable job id.
func (h *Handler) media(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(id) {
		writeError(w, http.StatusBadRequest, "invalid job id")
		return
	}

	raw := r.PathValue("path")
	clean := path.Clean(raw)
	if !allowedMediaPath(clean, raw) {
		writeError(w, http.StatusBadRequest, "invalid media path")
		return
	}

	rc, size, err := h.blob.Open(r.Context(), h.cfg.ProcessedBucket, job.OutputKey(id, clean))
	if err != nil {
		// Missing output is expected while a job is still processing; anything
		// else is a deploy problem worth seeing in the log.
		h.cfg.Log.Debug("media read failed", "err", err, "job_id", id, "path", clean)
		writeError(w, http.StatusNotFound, "media not found")
		return
	}
	defer rc.Close()

	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.Header().Set("Content-Type", job.ContentType(clean))
	w.Header().Set("Cache-Control", cacheControl(clean))
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil {
		h.cfg.Log.Warn("media copy interrupted", "err", err)
	}
}

func viewOf(j job.Job) jobView {
	v := jobView{
		ID:          j.ID,
		Filename:    j.Filename,
		Status:      string(j.Status),
		CreatedAt:   j.CreatedAtUnix,
		SizeBytes:   j.SizeBytes,
		DurationSec: j.DurationSec,
		Width:       j.Width,
		Height:      j.Height,
		Renditions:  j.Renditions,
		TranscodeMs: j.TranscodeMs,
		Error:       j.Error,
	}
	if j.Status == job.StatusCompleted {
		base := "/v1/jobs/" + j.ID + "/media/"
		v.Media = &mediaView{
			Master:     base + "master.m3u8",
			Poster:     base + "thumb_poster.webp",
			Small:      base + "thumb_sm.webp",
			Storyboard: base + "storyboard.webp",
		}
	}
	return v
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// allowedMediaPath keeps the proxy inside one job's prefix: cleaned paths only,
// no parent traversal, only types the transcoder writes.
func allowedMediaPath(clean, raw string) bool {
	if raw == "" || clean != raw || strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
		return false
	}
	switch strings.ToLower(path.Ext(clean)) {
	case ".m3u8", ".ts", ".webp":
		return true
	}
	return false
}

func cacheControl(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".m3u8") {
		return "no-cache"
	}
	return "public, max-age=3600"
}
