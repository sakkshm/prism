// Package job holds the job record shared by the API, the worker and the store.
// It deliberately has no AWS SDK import so it stays cheap to test.
package job

import (
	"errors"
	"path"
	"path/filepath"
	"strings"
)

// Sentinels shared by the store and the services that read it.
var (
	ErrNotFound       = errors.New("job not found")
	ErrAlreadyClaimed = errors.New("job already claimed")
)

// Status is the job lifecycle state stored in DynamoDB.
type Status string

const (
	StatusPending    Status = "PENDING"
	StatusProcessing Status = "PROCESSING"
	StatusCompleted  Status = "COMPLETED"
	StatusFailed     Status = "FAILED"
)

const (
	// RawPrefix is where the browser PUTs and where S3 notifications are filtered.
	RawPrefix = "uploads/"
	// OutputPrefix is where the worker writes HLS segments and thumbnails.
	OutputPrefix = "outputs/"
)

// Job mirrors one DynamoDB item. Marshalling lives in internal/store so this
// package stays dependency free.
type Job struct {
	ID        string `dynamodbav:"job_id"`
	Filename  string `dynamodbav:"filename"`
	SizeBytes int64  `dynamodbav:"size_bytes"`
	Status    Status `dynamodbav:"status"`
	RawKey    string `dynamodbav:"raw_key"`

	CreatedAtUnix int64 `dynamodbav:"created_at"`
	ExpiresAtUnix int64 `dynamodbav:"expires_at"` // DynamoDB TTL

	ClaimedAtUnix int64  `dynamodbav:"claimed_at,omitempty"`
	Owner         string `dynamodbav:"owner,omitempty"`
	Attempts      int    `dynamodbav:"attempts,omitempty"`
	Error         string `dynamodbav:"error,omitempty"`

	DurationSec float64  `dynamodbav:"duration_sec,omitempty"`
	Width       int      `dynamodbav:"width,omitempty"`
	Height      int      `dynamodbav:"height,omitempty"`
	Renditions  []string `dynamodbav:"renditions,omitempty"`
	TranscodeMs int64    `dynamodbav:"transcode_ms,omitempty"`
	ErrorCount  int      `dynamodbav:"error_count,omitempty"`
}

// Result is what the transcoder produces and what the store writes back.
type Result struct {
	DurationSec float64
	Width       int
	Height      int
	Renditions  []string
	InputBytes  int64
	OutputBytes int64
	TranscodeMs int64
}

// CompressionPct is how much smaller the rendering is than the upload.
func (r Result) CompressionPct() float64 {
	if r.InputBytes <= 0 {
		return 0
	}
	return 100 * (1 - float64(r.OutputBytes)/float64(r.InputBytes))
}

// ValidFilename reports whether the extension is one the pipeline accepts.
func ValidFilename(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4", ".mov", ".webm", ".mkv":
		return true
	}
	return false
}

// ContentType maps an output file name to the type stored alongside it in S3.
func ContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".mp4":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".m3u8":
		return "application/vnd.apple.mpegurl"
	case ".ts":
		return "video/mp2t"
	case ".webp":
		return "image/webp"
	}
	return "application/octet-stream"
}

// RawKey is the S3 key for an uploaded file.
func RawKey(id, filename string) string {
	return RawPrefix + id + "/" + filepath.Base(filename)
}

// ParseRawKey pulls the job id out of an S3 notification key. The worker gets
// keys back URL-encoded, so callers unescape before calling this.
func ParseRawKey(key string) (id string, ok bool) {
	rest, found := strings.CutPrefix(key, RawPrefix)
	if !found {
		return "", false
	}
	id, _, found = strings.Cut(rest, "/")
	if !found || id == "" {
		return "", false
	}
	return id, true
}

// OutputKey is the S3 key for a produced file under outputs/{id}/.
func OutputKey(id, name string) string {
	return OutputPrefix + id + "/" + strings.TrimPrefix(name, "/")
}
