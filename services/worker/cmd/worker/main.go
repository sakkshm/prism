// Command worker is the data plane. It consumes S3 event messages from SQS and
// transcodes the referenced video. With -local it runs one file with no AWS.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"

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

	log.Fatal("no mode selected: use -local <file> -out <dir>")
}

func runLocal(input, out string) error {
	res, err := transcoder.Process(context.Background(), input, out)
	if err != nil {
		return err
	}

	compression := 0.0
	if res.InputBytes > 0 {
		compression = 100 * (1 - float64(res.OutputBytes)/float64(res.InputBytes))
	}

	fmt.Printf("source     %s\n", input)
	fmt.Printf("media      %.2fs %dx%d\n", res.DurationSec, res.Width, res.Height)
	fmt.Printf("output     %s (%d bytes, %.1f%% smaller, %dms)\n",
		out, res.OutputBytes, compression, res.TranscodeMs)
	fmt.Printf("play       cd %s && python3 -m http.server 8080\n", out)
	fmt.Printf("           open http://localhost:8080/master.m3u8\n")
	return nil
}
