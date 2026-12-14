// Package awsx holds the AWS SDK adapters shared by the API and the worker.
// Everything external is behind the small interfaces those packages define.
package awsx

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
)

// LoadConfig reads region and credentials the same way every AWS tool does.
// AWS_ENDPOINT_URL is honoured by the SDK, which is what makes a local S3/SQS
// stand-in usable without changing code.
func LoadConfig(ctx context.Context) (aws.Config, error) {
	return awsconfig.LoadDefaultConfig(ctx)
}

// RequireEnv returns one error naming every empty required variable.
func RequireEnv(names ...string) error {
	var missing []string
	for _, name := range names {
		if os.Getenv(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required env: %s", strings.Join(missing, ", "))
	}
	return nil
}
