// Command loadtest drives concurrent uploads through the prism API, follows
// each job to its final state and reports the peak queue depth and worker
// count seen while it ran. It talks only to the public API, so it works the
// same against a local server and the ALB.
//
//	go run ./scripts/loadtest -api http://prism-dev-alb-123.ap-south-1.elb.amazonaws.com -n 15
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type createResponse struct {
	JobID       string `json:"job_id"`
	UploadURL   string `json:"upload_url"`
	ContentType string `json:"content_type"`
}

type jobView struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	TranscodeMs int64  `json:"transcode_ms"`
	Error       string `json:"error"`
}

type metrics struct {
	QueueVisible   int64 `json:"queue_visible"`
	QueueInFlight  int64 `json:"queue_in_flight"`
	DLQVisible     int64 `json:"dlq_visible"`
	WorkersRunning int64 `json:"workers_running"`
}

// peaks keeps the highest value each metric reached during the run.
type peaks struct {
	queue   atomic.Int64
	workers atomic.Int64
	dlq     atomic.Int64
}

func raise(v *atomic.Int64, n int64) {
	for {
		old := v.Load()
		if n <= old || v.CompareAndSwap(old, n) {
			return
		}
	}
}

type result struct {
	id          string
	status      string
	transcodeMs int64
	elapsed     time.Duration
	err         error
}

func main() {
	api := flag.String("api", "http://localhost:8080", "base URL of the prism API")
	n := flag.Int("n", 15, "number of videos to upload")
	concurrency := flag.Int("concurrency", 4, "uploads running at the same time")
	file := flag.String("file", "", "use this video instead of generating one with ffmpeg")
	seconds := flag.Int("seconds", 8, "length of the generated test clip")
	timeout := flag.Duration("timeout", 10*time.Minute, "give up on a job after this long")
	flag.Parse()

	if *n <= 0 || *concurrency <= 0 {
		log.Fatal("-n and -concurrency must be positive")
	}
	if *concurrency > *n {
		*concurrency = *n
	}

	base := strings.TrimRight(*api, "/")
	client := &http.Client{Timeout: 2 * time.Minute}

	body, err := loadVideo(*file, *seconds)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("clip: %d bytes, %d uploads, %d at a time, api %s", len(body), *n, *concurrency, base)

	samplerCtx, stopSampler := context.WithCancel(context.Background())
	var peak peaks
	go sample(samplerCtx, client, base, &peak)

	var wg sync.WaitGroup
	sem := make(chan struct{}, *concurrency)
	results := make(chan result, *n)
	start := time.Now()

	for i := 0; i < *n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results <- uploadOne(client, base, body, *timeout)
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	var (
		done      int
		failed    int
		latencies []int64
		firstErr  error
	)
	for r := range results {
		done++
		if r.err != nil {
			failed++
			if firstErr == nil {
				firstErr = r.err
			}
			log.Printf("[%d/%d] %s failed: %v", done, *n, r.id, r.err)
			continue
		}
		if r.status == "COMPLETED" {
			latencies = append(latencies, r.transcodeMs)
		}
		log.Printf("[%d/%d] %s %s in %s", done, *n, r.id, r.status, r.elapsed.Round(time.Second))
	}
	stopSampler()
	elapsed := time.Since(start)

	completed := done - failed
	log.Printf("done in %s: %d completed, %d failed", elapsed.Round(time.Second), completed, failed)
	log.Printf("peak queue_visible=%d workers_running=%d dlq_visible=%d",
		peak.queue.Load(), peak.workers.Load(), peak.dlq.Load())
	if len(latencies) > 0 {
		log.Printf("transcode_ms: avg=%d p95=%d max=%d",
			average(latencies), p95(latencies), maxOf(latencies))
	}

	if failed > 0 {
		log.Printf("first error: %v", firstErr)
		os.Exit(1)
	}
}

func loadVideo(file string, seconds int) ([]byte, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		return data, nil
	}
	return generateClip(seconds)
}

// generateClip makes a real H.264/AAC mp4 with ffmpeg, the same encoder the
// worker uses, so the job exercises the full transcode path.
func generateClip(seconds int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "prism-loadtest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	path := filepath.Join(dir, "clip.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=1280x720:rate=30:duration=%d", seconds),
		"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:duration=%d", seconds),
		"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", path)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg failed (install ffmpeg or pass -file): %w", err)
	}
	return os.ReadFile(path)
}

// uploadOne creates the job, PUTs the bytes straight to S3 through the
// presigned URL and polls until the job leaves PENDING/PROCESSING.
func uploadOne(client *http.Client, base string, body []byte, timeout time.Duration) result {
	res := result{status: "PENDING"}
	start := time.Now()

	var created createResponse
	err := doJSON(client, http.MethodPost, base+"/v1/jobs",
		map[string]any{"filename": "loadtest.mp4", "size_bytes": len(body)}, &created)
	if err != nil {
		res.err = fmt.Errorf("create job: %w", err)
		return res
	}
	res.id = created.JobID

	put, err := http.NewRequest(http.MethodPut, created.UploadURL, bytes.NewReader(body))
	if err != nil {
		res.err = fmt.Errorf("put %s: %w", created.JobID, err)
		return res
	}
	put.Header.Set("Content-Type", created.ContentType)
	resp, err := client.Do(put)
	if err != nil {
		res.err = fmt.Errorf("put %s: %w", created.JobID, err)
		return res
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		res.err = fmt.Errorf("put %s: %s", created.JobID, resp.Status)
		return res
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var job jobView
		if err := doJSON(client, http.MethodGet, base+"/v1/jobs/"+created.JobID, nil, &job); err != nil {
			res.err = fmt.Errorf("poll %s: %w", created.JobID, err)
			return res
		}
		res.status = job.Status
		res.transcodeMs = job.TranscodeMs
		switch job.Status {
		case "COMPLETED":
			res.elapsed = time.Since(start)
			return res
		case "FAILED":
			res.err = fmt.Errorf("job %s failed: %s", created.JobID, job.Error)
			return res
		}
		time.Sleep(2 * time.Second)
	}

	res.err = fmt.Errorf("job %s still %s after %s", created.JobID, res.status, timeout)
	return res
}

func doJSON(client *http.Client, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// sample polls /v1/metrics until the run is over. One second is enough to see
// a burst, and the API caches nothing, so the cost is three calls per second.
func sample(ctx context.Context, client *http.Client, base string, p *peaks) {
	sampleOnce(client, base, p)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sampleOnce(client, base, p)
		}
	}
}

func sampleOnce(client *http.Client, base string, p *peaks) {
	var m metrics
	if err := doJSON(client, http.MethodGet, base+"/v1/metrics", nil, &m); err != nil {
		return
	}
	raise(&p.queue, m.QueueVisible)
	raise(&p.workers, m.WorkersRunning)
	raise(&p.dlq, m.DLQVisible)
}

func p95(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(math.Ceil(0.95*float64(len(s)))) - 1
	if i < 0 {
		i = 0
	}
	return s[i]
}

func average(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	var sum int64
	for _, n := range v {
		sum += n
	}
	return sum / int64(len(v))
}

func maxOf(v []int64) int64 {
	var m int64
	for _, n := range v {
		m = max(m, n)
	}
	return m
}
