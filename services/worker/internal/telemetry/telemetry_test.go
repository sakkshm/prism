package telemetry

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestJobWritesEMF(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, "dev")

	if err := r.Job("job-1", Metrics{DurationMs: 2500, CompressionPct: 42.5, DLQMessages: 2}); err != nil {
		t.Fatalf("Job: %v", err)
	}

	line := strings.TrimSuffix(buf.String(), "\n")
	if strings.Contains(line, "\n") {
		t.Fatalf("EMF must be one line, got %q", line)
	}

	var doc map[string]any
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		t.Fatalf("not JSON: %v", err)
	}

	awsBlock := doc["_aws"].(map[string]any)
	if _, ok := awsBlock["Timestamp"].(float64); !ok {
		t.Errorf("_aws.Timestamp missing: %v", awsBlock["Timestamp"])
	}
	dims := awsBlock["CloudWatchMetrics"].([]any)[0].(map[string]any)
	if dims["Namespace"] != Namespace {
		t.Errorf("namespace = %v", dims["Namespace"])
	}
	if got := dims["Dimensions"].([]any)[0].([]any)[0]; got != "Environment" {
		t.Errorf("dimension = %v", got)
	}

	names := map[string]string{}
	for _, m := range dims["Metrics"].([]any) {
		metric := m.(map[string]any)
		names[metric["Name"].(string)] = metric["Unit"].(string)
		if _, ok := doc[metric["Name"].(string)]; !ok {
			t.Errorf("metric %v has no value field", metric["Name"])
		}
	}
	want := map[string]string{
		"VideosTranscoded":     "Count",
		"TranscodeDurationMs":  "Milliseconds",
		"OutputCompressionPct": "Percent",
		"DLQMessages":          "Count",
	}
	for name, unit := range want {
		if names[name] != unit {
			t.Errorf("metric %s unit = %q, want %q", name, names[name], unit)
		}
	}

	if doc["Environment"] != "dev" || doc["JobId"] != "job-1" {
		t.Errorf("dimension values = %v / %v", doc["Environment"], doc["JobId"])
	}
	if doc["TranscodeDurationMs"].(float64) != 2500 || doc["OutputCompressionPct"].(float64) != 42.5 {
		t.Errorf("metric values = %v / %v", doc["TranscodeDurationMs"], doc["OutputCompressionPct"])
	}
	if doc["DLQMessages"].(float64) != 2 {
		t.Errorf("DLQMessages = %v", doc["DLQMessages"])
	}
}

func TestNilRecorderIsNoop(t *testing.T) {
	var r *Recorder
	if err := r.Job("x", Metrics{}); err != nil {
		t.Errorf("nil recorder returned %v", err)
	}
}
