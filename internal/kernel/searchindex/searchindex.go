// Package searchindex makes the index that search looks through, one for each account, and checks that it is as it should
// be. Terraform can't set the fields for full text, so this does. "The index" in docs/design/SEARCH-DESIGN.md says why it
// is as it is.
package searchindex

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"
	"github.com/aws/smithy-go"
)

// version is part of the name of each index. Another model, another way to split text, or fields that can't be changed
// need a new index, which can then be filled beside the one in use. A - is in no account's ID, and the limits in
// rdk/enrich.yaml and rdk/api.yaml let an account reach every version of its own.
const version = "v1"

// Dimensions is how many numbers a vector has.
const Dimensions = 1024

// The fields with text that is searched. The subject can be a filter too, and the others can't.
const (
	Subject   = "subject"
	Body      = "body"         // matched by the rules of the account's language, so that "invoice" finds "invoices"
	BodyExact = "body_exact"   // the same text, in any language, matched by whole words as they are written
	Codes     = "codes"        // codes, addresses and numbers
	Sender    = "from_display" // what the sender is called
	Joined    = "joined_words" // the parts of words that a dot or an apostrophe joins, which AWS takes for one word
)

// notFilters are the fields that can't be a filter, as those can have only 2 KB. AWS can't change this list later, so Body
// is always in it.
func notFilters() []string { return []string{Body, BodyExact, Codes, Sender, Joined} }

// Name is that of the account's index.
func Name(account string) string { return account + "-" + version }

// textFields are the fields that are searched, for an account with this language. If AWS has no rules for the language, Body
// isn't one, as it would be the same as BodyExact.
func textFields(language string) []types.TextSearchConfiguration {
	rules := rulesOf(language)
	fields := []types.TextSearchConfiguration{{MetadataKey: aws.String(Subject), Language: rules}}
	if rules != "" {
		fields = append(fields, types.TextSearchConfiguration{MetadataKey: aws.String(Body), Language: rules})
	}
	for _, name := range []string{BodyExact, Codes, Sender, Joined} {
		fields = append(fields, types.TextSearchConfiguration{MetadataKey: aws.String(name)})
	}
	return fields
}

// rulesOf is AWS's code for the language of a tag such as en-NZ, or nothing if it has no rules for that.
func rulesOf(language string) types.LanguageCode {
	primary, _, _ := strings.Cut(strings.ToLower(language), "-")
	if code := types.LanguageCode(primary); slices.Contains(code.Values(), code) {
		return code
	}
	return ""
}

// Index is an account's index, as Ensure found or made it.
type Index struct {
	New    bool      // whether Ensure made it
	MadeAt time.Time // another index of the same name has another time
}

// Ensure makes the account's index if there is none. It gives an error if the index isn't as it should be, whoever made it.
// AWS may still be building the fields of a new one, which is no error.
//
// An error has nothing of what AWS said but its code, as the text can have the account in it.
func Ensure(ctx context.Context, client *s3vectors.Client, bucket, account, language string) (Index, error) {
	made := false
	name := Name(account)
	index, err := get(ctx, client, bucket, name)
	if _, missing := errors.AsType[*types.NotFoundException](err); missing {
		_, err = client.CreateIndex(ctx, &s3vectors.CreateIndexInput{ // no tags, as no function may set them
			VectorBucketName: &bucket, IndexName: &name,
			DataType: types.DataTypeFloat32, Dimension: aws.Int32(Dimensions), DistanceMetric: types.DistanceMetricCosine,
			MetadataConfiguration: &types.MetadataConfiguration{
				NonFilterableMetadataKeys: notFilters(), TextSearchConfigurations: textFields(language),
			},
		})
		made = err == nil
		if _, first := errors.AsType[*types.ConflictException](err); err != nil && !first { // else another message made it
			return Index{}, fmt.Errorf("make a search index: %w", codeOf(err))
		}
		index, err = get(ctx, client, bucket, name)
	}
	if err != nil {
		return Index{}, fmt.Errorf("read a search index: %w", codeOf(err))
	}
	if index.CreationTime == nil {
		return Index{}, errors.New("AWS doesn't say when a search index was made")
	}
	return Index{New: made, MadeAt: *index.CreationTime}, check(index, language)
}

func get(ctx context.Context, client *s3vectors.Client, bucket, name string) (*types.Index, error) {
	reply, err := client.GetIndex(ctx, &s3vectors.GetIndexInput{VectorBucketName: &bucket, IndexName: &name})
	if err != nil {
		return nil, err
	}
	if reply.Index == nil {
		return nil, errors.New("AWS gave no index")
	}
	return reply.Index, nil
}

// codeOf is the error with only the code of AWS's answer, if it answered.
func codeOf(err error) error {
	if answer, ok := errors.AsType[smithy.APIError](err); ok {
		return errors.New("AWS answered " + answer.ErrorCode())
	}
	return err
}

func check(index *types.Index, language string) error {
	if index.IndexMode != types.IndexModeEnhanced {
		return fmt.Errorf("the mode of a search index is %s, not %s", index.IndexMode, types.IndexModeEnhanced)
	}
	if index.DataType != types.DataTypeFloat32 || aws.ToInt32(index.Dimension) != Dimensions || index.DistanceMetric != types.DistanceMetricCosine {
		return errors.New("a search index is for other vectors than ours")
	}
	fields := index.MetadataConfiguration
	if fields == nil {
		return errors.New("a search index has no fields for text")
	}
	if !slices.Equal(slices.Sorted(slices.Values(fields.NonFilterableMetadataKeys)), slices.Sorted(slices.Values(notFilters()))) {
		return errors.New("a search index has other fields that can't be filters than ours")
	}
	if !slices.Equal(described(fields.TextSearchConfigurations), described(textFields(language))) {
		return errors.New("a search index has other fields for text, or another language, than it should")
	}
	return nil
}

type field struct{ name, language string }

func described(fields []types.TextSearchConfiguration) []field {
	all := make([]field, len(fields))
	for i, f := range fields {
		all[i] = field{aws.ToString(f.MetadataKey), string(f.Language)}
	}
	slices.SortFunc(all, func(a, b field) int { return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.language, b.language)) })
	return all
}

// TrySearch searches the account's index for nothing in particular, as a search would, and gives only whether AWS let it. It
// is for the check of the limits. An account with no mail yet has no index, and AWS says so only to those who may look.
func TrySearch(ctx context.Context, client *s3vectors.Client, bucket, account string) error {
	anything := make([]float32, Dimensions)
	anything[0] = 1 // as cosine needs a length
	_, err := client.QueryVectors(ctx, &s3vectors.QueryVectorsInput{
		VectorBucketName: &bucket, IndexName: aws.String(Name(account)), TopK: aws.Int32(1),
		QueryVector: &types.VectorDataMemberFloat32{Value: anything},
		// It needs the permission to read vectors too, as a search does.
		ReturnMetadata: true,
	})
	if _, missing := errors.AsType[*types.NotFoundException](err); missing {
		return nil
	}
	return err
}
