package search

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/byaddress"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/searchindex"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
	"golang.org/x/sync/errgroup"
)

// A search by meaning with a filter loses some of what fits, and doesn't say so, if many more than 100 vectors do. So it is
// split into windows of time, by how many vectors there are. "Date windows, for broad filters" in SEARCH-DESIGN.md has what
// was measured.
const (
	inWindow  = 100  // vectors
	inWindows = 3000 // in all of them, the most that the trial tested. What is older gets one search, which may miss some
	atOnce    = 15   // searches, beside the one by words
	eachTime  = 300  // vectors, of those that are found in a window, or among the messages that a search names
	daySecs   = 24 * 60 * 60
)

// window is a time in whole seconds since 1970. It has its start, and not its end.
type window struct{ from, to int64 }

// some is how many vectors there are in a time. It may be more than there are.
type some struct {
	window
	vectors int64
}

// windows splits the time of a filter, the newest part first. Where the last one starts isn't the start of the filter, if
// that is too far back. Then the time says where it is, and another window has all the rest.
func (s Search) windows(ctx context.Context, filter searchindex.Filter) ([]window, time.Time, error) {
	var counts []some
	var back int64 // the counts have all from then on
	var err error
	if len(filter.From) > 0 {
		counts, back, err = s.fromSenders(ctx, filter)
	} else {
		counts, err = s.byDay(ctx, filter)
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	all := window{secondsOf(filter.Since, 0), secondsOf(filter.Before, endOfTime)}
	windows, backTo := split(all, counts, back)
	if backTo == all.from {
		return windows, time.Time{}, nil
	}
	return append(windows, window{all.from, backTo}), time.Unix(backTo, 0).UTC(), nil
}

// endOfTime is after the year 9999, the last that a message can have.
const endOfTime = 1 << 38

func secondsOf(t time.Time, none int64) int64 {
	if t.IsZero() {
		return none
	}
	return t.Unix()
}

// split makes windows that meet with no gap between them, so that a message that isn't counted is in one too. They go from the
// end of all back to the time that it gives, which is the start if the counts aren't too many. The counts are the newest first,
// and don't overlap. They have nothing of what is before back.
func split(all window, counts []some, back int64) (windows []window, backTo int64) {
	end := all.to
	start := end         // of the window that is being filled
	var total, now int64 // in all windows, and in that one
	for _, c := range counts {
		if c.from, c.to = max(c.from, all.from), min(c.to, all.to); c.from >= c.to || c.from < back {
			continue
		}
		if total > 0 && total+c.vectors > inWindows {
			return append(windows, window{start, end}), start
		}
		if now > 0 && now+c.vectors > inWindow {
			windows = append(windows, window{start, end})
			end, now = start, 0
		}
		start = c.from
		total, now = total+c.vectors, now+c.vectors
	}
	backTo = max(back, all.from)
	return append(windows, window{backTo, end}), backTo
}

// fromSenders counts what is from the senders of a filter, by the second.
func (s Search) fromSenders(ctx context.Context, filter searchindex.Filter) (counts []some, back int64, err error) {
	found := make([][]byaddress.Count, len(filter.From))
	backs := make([]time.Time, len(filter.From))
	group, ctx := errgroup.WithContext(ctx)
	for i, address := range filter.From {
		group.Go(func() (err error) {
			found[i], backs[i], err = byaddress.Counts(ctx, s.Rows, s.Table, s.Account, address, filter.Since, filter.Before, inWindows)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, 0, err
	}
	for _, b := range backs {
		back = max(back, secondsOf(b, 0))
	}
	all := slices.Concat(found...)
	slices.SortFunc(all, func(a, b byaddress.Count) int { return b.At.Compare(a.At) })
	for _, c := range all {
		at := c.At.Unix()
		if last := len(counts) - 1; last >= 0 && counts[last].from == at {
			counts[last].vectors += c.Vectors
			continue
		}
		counts = append(counts, some{window{at, at + 1}, c.Vectors})
	}
	return counts, back, nil
}

// byDay counts all vectors of the account. Nobody knows when on a day its messages came, so one with too many is split into
// equal times, each of which can have more than its part.
func (s Search) byDay(ctx context.Context, filter searchindex.Filter) (counts []some, err error) {
	from, to := "0", ":" // around all digits
	if !filter.Since.IsZero() {
		from = filter.Since.UTC().Format(time.DateOnly)
	}
	if !filter.Before.IsZero() {
		to = filter.Before.UTC().Format(time.DateOnly)
	}
	reply, err := s.Rows.Query(ctx, &dynamodb.QueryInput{
		TableName: &s.Table, KeyConditionExpression: aws.String(rows.PK + " = :pk AND " + rows.SK + " BETWEEN :from AND :to"),
		ExpressionAttributeValues: rows.Item{
			":pk": rows.Text(rows.VectorsPartition(s.Account)), ":from": rows.Text(from), ":to": rows.Text(to),
		},
		ScanIndexForward: aws.Bool(false), ConsistentRead: aws.Bool(true),
		Limit: aws.Int32(inWindows + 1), // each has a vector at least, so these are too many
	})
	if err != nil {
		return nil, fmt.Errorf("read how many vectors each day has: %w", err)
	}
	for _, row := range reply.Items {
		day, err := time.Parse(time.DateOnly, text(row[rows.SK]))
		number, ok := row["vectors"].(*types.AttributeValueMemberN)
		if err != nil || !ok {
			return nil, errors.New("a day's vectors can't be read")
		}
		vectors, err := strconv.ParseInt(number.Value, 10, 64)
		if err != nil {
			return nil, errors.New("a day has no number of vectors")
		}
		parts := min((vectors+inWindow-1)/inWindow, daySecs)
		for i := parts - 1; i >= 0; i-- {
			counts = append(counts, some{
				window{day.Unix() + i*daySecs/parts, day.Unix() + (i+1)*daySecs/parts}, (vectors + parts - 1) / parts,
			})
		}
	}
	return counts, nil
}

// inWindows gives the messages that are nearest in any of these windows, the nearest first.
func (s Search) inWindows(ctx context.Context, vector []float32, filter searchindex.Filter, windows []window) ([]searchindex.Found, error) {
	found := make([][]searchindex.Found, len(windows))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(atOnce)
	for i, w := range windows {
		group.Go(func() (err error) {
			part := filter
			if w.from > 0 {
				part.Since = time.Unix(w.from, 0)
			}
			if w.to < endOfTime {
				part.Before = time.Unix(w.to, 0)
			}
			found[i], err = s.Index.ByMeaning(ctx, vector, eachTime, part)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return nearest(found), nil // a message is in one window, as all its vectors have one time
}

// nearest makes one list of several searches by meaning, which have no message in common.
func nearest(found [][]searchindex.Found) []searchindex.Found {
	all := slices.Concat(found...)
	slices.SortStableFunc(all, func(a, b searchindex.Found) int { return cmp.Compare(a.Distance, b.Distance) })
	return all
}
