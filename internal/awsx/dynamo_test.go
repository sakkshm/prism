package awsx

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/sakkshm/prism/internal/job"
)

func TestJobRoundTrip(t *testing.T) {
	want := job.Job{
		ID:            "abc",
		Filename:      "my clip.mp4",
		SizeBytes:     2048,
		Status:        job.StatusCompleted,
		RawKey:        "uploads/abc/my clip.mp4",
		CreatedAtUnix: 1_700_000_000,
		ExpiresAtUnix: 1_700_600_000,
		ClaimedAtUnix: 1_700_000_100,
		Owner:         "task-1",
		Attempts:      1,
		DurationSec:   8.4,
		Width:         1280,
		Height:        720,
		Renditions:    []string{"720p", "480p"},
		TranscodeMs:   2500,
		ErrorCount:    2,
	}

	item, err := attributevalue.MarshalMap(want)
	if err != nil {
		t.Fatalf("MarshalMap: %v", err)
	}
	got, err := itemToJob(item)
	if err != nil {
		t.Fatalf("itemToJob: %v", err)
	}
	if got.ID != want.ID || got.Status != want.Status || got.Owner != want.Owner {
		t.Errorf("got %+v", got)
	}
	if got.DurationSec != want.DurationSec || got.Width != want.Width || got.TranscodeMs != want.TranscodeMs {
		t.Errorf("result fields lost: %+v", got)
	}
	if len(got.Renditions) != 2 || got.Renditions[0] != "720p" {
		t.Errorf("renditions = %v", got.Renditions)
	}
	if got.ExpiresAtUnix != want.ExpiresAtUnix {
		t.Errorf("ttl = %d", got.ExpiresAtUnix)
	}
}

func TestClaimInput(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	in := claimInput("jobs", "abc", "task-1", now)

	if got, want := *in.ConditionExpression,
		"attribute_exists(job_id) AND (#status = :pending OR (#status = :processing AND claimed_at < :stale))"; got != want {
		t.Errorf("condition = %q", got)
	}
	for _, frag := range []string{"SET #status = :processing", "claimed_at = :now", "#owner = :owner", "ADD attempts :one"} {
		if !contains(*in.UpdateExpression, frag) {
			t.Errorf("update expression %q is missing %q", *in.UpdateExpression, frag)
		}
	}
	if in.ReturnValues != types.ReturnValueAllNew {
		t.Errorf("return values = %q", in.ReturnValues)
	}
	if got := in.ExpressionAttributeNames["#status"]; got != "status" {
		t.Errorf("#status = %q", got)
	}

	values := in.ExpressionAttributeValues
	if v, ok := values[":pending"].(*types.AttributeValueMemberS); !ok || v.Value != "PENDING" {
		t.Errorf(":pending = %v", values[":pending"])
	}
	if v, ok := values[":processing"].(*types.AttributeValueMemberS); !ok || v.Value != "PROCESSING" {
		t.Errorf(":processing = %v", values[":processing"])
	}
	if v, ok := values[":now"].(*types.AttributeValueMemberN); !ok || v.Value != "1700000000" {
		t.Errorf(":now = %v", values[":now"])
	}
	if v, ok := values[":stale"].(*types.AttributeValueMemberN); !ok || v.Value != "1699999910" {
		t.Errorf(":stale = %v, want now-90s", values[":stale"])
	}
	if v, ok := values[":owner"].(*types.AttributeValueMemberS); !ok || v.Value != "task-1" {
		t.Errorf(":owner = %v", values[":owner"])
	}

	key := in.Key["job_id"].(*types.AttributeValueMemberS)
	if key.Value != "abc" {
		t.Errorf("key = %q", key.Value)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("short", 10); got != "short" {
		t.Errorf("got %q", got)
	}
	if got := truncate("abcdef", 3); got != "abc" {
		t.Errorf("got %q", got)
	}
	// Cut in the middle of a multi-byte rune must back off, not split it.
	if got := truncate("a\u00e9b", 2); got != "a" {
		t.Errorf("got %q", got)
	}
}

func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
