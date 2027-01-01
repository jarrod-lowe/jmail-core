// Package reset empties core's table and its bucket of files, except for the rows that say who has which account and
// address, and deletes the search indexes. It is only for the operator's command, and only for test. It reads the keys of
// rows, and never their content.
package reset

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	passes     = 20 // over everything, while something still arrives
	batch      = 25 // the most rows that DynamoDB deletes at once
	tries      = 8  // at one batch, which wait about 13 seconds in all
	firstPause = 100 * time.Millisecond
)

// ErrStillArriving is the error when each pass found something new.
var ErrStillArriving = errors.New("something keeps writing to core, so it isn't empty yet: running this again carries on")

var errUnprocessed = errors.New("DynamoDB is too busy to delete everything: running this again carries on")

// Stores are the table, the bucket of files and the one with the search indexes. Rest is how it waits.
type Stores struct {
	table     *dynamodb.Client
	tableName string
	files     *s3.Client
	bucket    string
	vectors   *s3vectors.Client
	indexes   string
	Rest      func(ctx context.Context, d time.Duration) error
}

// New is for the table, the bucket of files and the vector bucket with these names.
func New(cfg aws.Config, table, bucket, indexes string) Stores {
	return Stores{
		table: dynamodb.NewFromConfig(cfg), tableName: table,
		files: s3.NewFromConfig(cfg), bucket: bucket,
		vectors: s3vectors.NewFromConfig(cfg), indexes: indexes, Rest: rest,
	}
}

func rest(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Found is what a reset removes, and how many rows it keeps.
type Found struct {
	Rows                        map[string]int // by kind, in words that hold nothing private
	Kept                        int
	Files, OldVersions, Markers int // Markers are S3's delete markers
	Indexes                     int // for search, each with all that is in it
}

// RowCount is how many rows go.
func (f Found) RowCount() int {
	n := 0
	for _, count := range f.Rows {
		n += count
	}
	return n
}

// VersionCount is how many versions of files go, delete markers too.
func (f Found) VersionCount() int { return f.Files + f.OldVersions + f.Markers }

// Nothing says that there is nothing to remove.
func (f Found) Nothing() bool { return f.RowCount()+f.VersionCount()+f.Indexes == 0 }

// Count finds what would go.
func (s Stores) Count(ctx context.Context) (Found, error) {
	found := Found{Rows: map[string]int{}}
	return found, s.pass(ctx, &found, false)
}

// Remove deletes everything that isn't kept, until a whole pass finds nothing. It can be stopped at any time, and run
// again. What it gives is what it removed.
func (s Stores) Remove(ctx context.Context) (Found, error) {
	found := Found{Rows: map[string]int{}}
	for range passes {
		before := found.RowCount() + found.VersionCount() + found.Indexes
		found.Kept = 0
		if err := s.pass(ctx, &found, true); err != nil {
			return found, err
		}
		if found.RowCount()+found.VersionCount()+found.Indexes == before {
			return found, nil
		}
	}
	return found, ErrStillArriving
}

// pass goes over all files, rows and indexes once, and adds what it finds to found. The indexes are last, as an event that
// is still on its way can make one again.
func (s Stores) pass(ctx context.Context, found *Found, remove bool) error {
	if err := s.passFiles(ctx, found, remove); err != nil {
		return err
	}
	if err := s.passRows(ctx, found, remove); err != nil {
		return err
	}
	return s.passIndexes(ctx, found, remove)
}

// passIndexes deletes whole indexes, as the next message of each account makes its own again.
func (s Stores) passIndexes(ctx context.Context, found *Found, remove bool) error {
	pages := s3vectors.NewListIndexesPaginator(s.vectors, &s3vectors.ListIndexesInput{VectorBucketName: &s.indexes})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, index := range page.Indexes {
			if remove {
				_, err := s.vectors.DeleteIndex(ctx, &s3vectors.DeleteIndexInput{VectorBucketName: &s.indexes, IndexName: index.IndexName})
				if err != nil {
					return err
				}
			}
			found.Indexes++
		}
	}
	return nil
}

func (s Stores) passFiles(ctx context.Context, found *Found, remove bool) error {
	pages := s3.NewListObjectVersionsPaginator(s.files, &s3.ListObjectVersionsInput{Bucket: &s.bucket})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		var gone []s3types.ObjectIdentifier
		files, old := 0, 0
		for _, v := range page.Versions {
			gone = append(gone, s3types.ObjectIdentifier{Key: v.Key, VersionId: v.VersionId})
			if aws.ToBool(v.IsLatest) {
				files++
			} else {
				old++
			}
		}
		for _, m := range page.DeleteMarkers {
			gone = append(gone, s3types.ObjectIdentifier{Key: m.Key, VersionId: m.VersionId})
		}
		if remove && len(gone) > 0 {
			if err := s.deleteVersions(ctx, gone); err != nil {
				return err
			}
		}
		found.Files += files
		found.OldVersions += old
		found.Markers += len(page.DeleteMarkers)
	}
	return nil
}

// deleteVersions deletes one page of the list, which has at most 1,000, as many as S3 deletes at once.
func (s Stores) deleteVersions(ctx context.Context, gone []s3types.ObjectIdentifier) error {
	reply, err := s.files.DeleteObjects(ctx, &s3.DeleteObjectsInput{
		Bucket: &s.bucket, Delete: &s3types.Delete{Objects: gone, Quiet: aws.Bool(true)},
	})
	if err != nil {
		return err
	}
	if len(reply.Errors) > 0 { // the reply is a success even so. Its text can have the file's name in it
		return fmt.Errorf("S3 didn't delete %d versions of files. The first error is %s", len(reply.Errors), aws.ToString(reply.Errors[0].Code))
	}
	return nil
}

// passRows scans the table. No Lambda may do that, but this runs with the operator's own login, and has to find kinds of
// row that nobody has thought of.
func (s Stores) passRows(ctx context.Context, found *Found, remove bool) error {
	pages := dynamodb.NewScanPaginator(s.table, &dynamodb.ScanInput{
		TableName: &s.tableName, ConsistentRead: aws.Bool(true), ProjectionExpression: aws.String(rows.PK + ", " + rows.SK),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		var gone []types.WriteRequest
		kinds := map[string]int{}
		for _, key := range page.Items {
			pk, isText := key[rows.PK].(*types.AttributeValueMemberS)
			sk, alsoText := key[rows.SK].(*types.AttributeValueMemberS)
			if !isText || !alsoText {
				return errors.New("a row's key isn't text")
			}
			k := kind(pk.Value, sk.Value)
			if k == kept {
				found.Kept++
				continue
			}
			kinds[k]++
			gone = append(gone, types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: key}})
		}
		if remove {
			for some := range slices.Chunk(gone, batch) {
				if err := s.deleteRows(ctx, some); err != nil {
					return err
				}
			}
		}
		for k, n := range kinds {
			found.Rows[k] += n
		}
	}
	return nil
}

// deleteRows deletes one batch. DynamoDB may leave some of it when it is busy, and then this waits and asks again.
func (s Stores) deleteRows(ctx context.Context, left []types.WriteRequest) error {
	pause := firstPause
	for try := 1; ; try++ {
		reply, err := s.table.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{s.tableName: left},
		})
		if err != nil {
			return err
		}
		left = reply.UnprocessedItems[s.tableName]
		switch {
		case len(left) == 0:
			return nil
		case try == tries:
			return errUnprocessed
		}
		if err := s.Rest(ctx, pause); err != nil {
			return err
		}
		pause *= 2
	}
}
