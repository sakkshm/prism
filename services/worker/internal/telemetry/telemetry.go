// Package telemetry emits CloudWatch Embedded Metric Format lines. One JSON
// object on stdout is enough: CloudWatch Logs reads the _aws block and turns it
// into custom metrics, so emitting costs no extra IAM permission or API call.
package telemetry

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

// Namespace groups the worker's custom metrics in CloudWatch.
const Namespace = "Prism"

// Recorder writes EMF lines. A nil Recorder is a no-op.
type Recorder struct {
	mu  sync.Mutex
	w   io.Writer
	env string
}

func New(w io.Writer, env string) *Recorder {
	return &Recorder{w: w, env: env}
}

// Metrics is one finished job. DLQMessages is the depth observed after the job.
type Metrics struct {
	DurationMs     int64
	CompressionPct float64
	DLQMessages    int64
}

// Job writes one EMF line. CloudWatch keeps the line as a log event too, which
// is why job_id is a field and not a dimension.
func (r *Recorder) Job(jobID string, m Metrics) error {
	if r == nil || r.w == nil {
		return nil
	}

	line := map[string]any{
		"_aws": map[string]any{
			"Timestamp": time.Now().UnixMilli(),
			"CloudWatchMetrics": []any{map[string]any{
				"Namespace":  Namespace,
				"Dimensions": [][]string{{"Environment"}},
				"Metrics": []any{
					map[string]string{"Name": "VideosTranscoded", "Unit": "Count"},
					map[string]string{"Name": "TranscodeDurationMs", "Unit": "Milliseconds"},
					map[string]string{"Name": "OutputCompressionPct", "Unit": "Percent"},
					map[string]string{"Name": "DLQMessages", "Unit": "Count"},
				},
			}},
		},
		"Environment":          r.env,
		"JobId":                jobID,
		"VideosTranscoded":     1,
		"TranscodeDurationMs":  m.DurationMs,
		"OutputCompressionPct": m.CompressionPct,
		"DLQMessages":          m.DLQMessages,
	}

	b, err := json.Marshal(line)
	if err != nil {
		return fmt.Errorf("marshal emf: %w", err)
	}
	b = append(b, '\n')

	r.mu.Lock()
	defer r.mu.Unlock()
	_, err = r.w.Write(b)
	return err
}
