package awsx

import (
	"context"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"time"
	"unicode/utf8"

	"github.com/sakkshm/prism/internal/job"
)

// staleAfter is how long a claim may go untouched before another delivery may
// take the job. The worker touches its claim with every 20s heartbeat, so this
// only bites when a task dies mid-transcode.
const staleAfter = 90 * time.Second

// Dynamo is the job table: the API's Store and the worker's JobStore.
type Dynamo struct {
	client *dynamodb.Client
	table  string
}

func NewDynamo(client *dynamodb.Client, table string) *Dynamo {
	return &Dynamo{client: client, table: table}
}

func (d *Dynamo) Create(ctx context.Context, j job.Job) error {
	item, err := attributevalue.MarshalMap(j)
	if err != nil {
		return fmt.Errorf("marshal job: %w", err)
	}
	_, err = d.client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           aws.String(d.table),
		Item:                item,
		ConditionExpression: aws.String("attribute_not_exists(job_id)"),
	})
	return err
}

func (d *Dynamo) Get(ctx context.Context, id string) (job.Job, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.table),
		Key:            jobKey(id),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return job.Job{}, err
	}
	if len(out.Item) == 0 {
		return job.Job{}, job.ErrNotFound
	}
	return itemToJob(out.Item)
}

func (d *Dynamo) List(ctx context.Context, limit int) ([]job.Job, error) {
	out, err := d.client.Scan(ctx, &dynamodb.ScanInput{
		TableName: aws.String(d.table),
		Limit:     aws.Int32(int32(min(limit, 100))),
	})
	if err != nil {
		return nil, err
	}
	jobs := make([]job.Job, 0, len(out.Items))
	for _, item := range out.Items {
		j, err := itemToJob(item)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// Claim atomically moves a pending (or stale-processing) job to PROCESSING.
// On a lost race it returns the current item with job.ErrAlreadyClaimed.
func (d *Dynamo) Claim(ctx context.Context, id, owner string) (job.Job, error) {
	out, err := d.client.UpdateItem(ctx, claimInput(d.table, id, owner, time.Now()))
	if err != nil {
		var cond *types.ConditionalCheckFailedException
		if errors.As(err, &cond) {
			j, gerr := d.Get(ctx, id)
			if gerr != nil {
				return job.Job{}, gerr
			}
			return j, job.ErrAlreadyClaimed
		}
		return job.Job{}, err
	}
	return itemToJob(out.Attributes)
}

// claimInput is separate so the expression can be unit tested.
func claimInput(table, id, owner string, now time.Time) *dynamodb.UpdateItemInput {
	unix := now.Unix()
	return &dynamodb.UpdateItemInput{
		TableName: aws.String(table),
		Key:       jobKey(id),
		UpdateExpression: aws.String(
			"SET #status = :processing, claimed_at = :now, #owner = :owner ADD attempts :one"),
		ConditionExpression: aws.String(
			"attribute_exists(job_id) AND (#status = :pending OR (#status = :processing AND claimed_at < :stale))"),
		ExpressionAttributeNames: map[string]string{
			"#status": "status",
			"#owner":  "owner",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pending":    attr(string(job.StatusPending)),
			":processing": attr(string(job.StatusProcessing)),
			":now":        attr(unix),
			":stale":      attr(unix - int64(staleAfter.Seconds())),
			":owner":      attr(owner),
			":one":        attr(1),
		},
		ReturnValues: types.ReturnValueAllNew,
	}
}

func (d *Dynamo) Touch(ctx context.Context, id string) error {
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(d.table),
		Key:                 jobKey(id),
		UpdateExpression:    aws.String("SET claimed_at = :now"),
		ConditionExpression: aws.String("#status = :processing"),
		ExpressionAttributeNames: map[string]string{
			"#status": "status",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":now":        attr(time.Now().Unix()),
			":processing": attr(string(job.StatusProcessing)),
		},
	})
	return err
}

func (d *Dynamo) Complete(ctx context.Context, id string, res job.Result) error {
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(d.table),
		Key:       jobKey(id),
		UpdateExpression: aws.String(
			"SET #status = :completed, duration_sec = :duration, width = :width, height = :height, renditions = :renditions, transcode_ms = :ms"),
		ExpressionAttributeNames: map[string]string{"#status": "status"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":completed":  attr(string(job.StatusCompleted)),
			":duration":   attr(res.DurationSec),
			":width":      attr(res.Width),
			":height":     attr(res.Height),
			":renditions": attr(res.Renditions),
			":ms":         attr(res.TranscodeMs),
		},
	})
	return err
}

// Release returns a retryable failed job to PENDING so the next SQS delivery
// can claim it. Without this the fresh claimed_at makes the retry look like a
// duplicate and the message is dropped before maxReceiveCount.
func (d *Dynamo) Release(ctx context.Context, id string) error {
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(d.table),
		Key:                 jobKey(id),
		UpdateExpression:    aws.String("SET #status = :pending REMOVE claimed_at, #owner"),
		ConditionExpression: aws.String("#status = :processing"),
		ExpressionAttributeNames: map[string]string{
			"#status": "status",
			"#owner":  "owner",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pending":    attr(string(job.StatusPending)),
			":processing": attr(string(job.StatusProcessing)),
		},
	})
	return err
}

func (d *Dynamo) Fail(ctx context.Context, id, reason string) error {
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(d.table),
		Key:              jobKey(id),
		UpdateExpression: aws.String("SET #status = :failed, #error = :reason ADD error_count :one"),
		ExpressionAttributeNames: map[string]string{
			"#status": "status",
			"#error":  "error",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":failed": attr(string(job.StatusFailed)),
			":reason": attr(truncate(reason, 2000)),
			":one":    attr(1),
		},
	})
	return err
}

func jobKey(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"job_id": &types.AttributeValueMemberS{Value: id},
	}
}

func itemToJob(item map[string]types.AttributeValue) (job.Job, error) {
	var j job.Job
	if err := attributevalue.UnmarshalMap(item, &j); err != nil {
		return job.Job{}, fmt.Errorf("unmarshal job: %w", err)
	}
	return j, nil
}

// attr turns a scalar or slice into an expression value. Every caller passes a
// type DynamoDB always accepts, so a marshal error here is a programming bug.
func attr(v any) types.AttributeValue {
	a, err := attributevalue.Marshal(v)
	if err != nil {
		panic("awsx: " + err.Error())
	}
	return a
}

// truncate keeps the item under DynamoDB's 400 KB limit without splitting a
// UTF-8 sequence.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
