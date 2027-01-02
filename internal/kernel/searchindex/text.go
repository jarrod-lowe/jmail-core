package searchindex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
)

// textKey is the key of the one vector of a message that has its text, as Put makes it.
func textKey(message string) string { return message + "#0" }

// Texts gives what up to 100 messages say, by their ID, as somebody would read it: the subject, who it is from, the day, and all
// of its text that the index has. A message that isn't in the index is left out. An error has nothing of what AWS said but its code.
func (s Searcher) Texts(ctx context.Context, messages []string) (map[string]string, error) {
	ask := &s3vectors.GetVectorsInput{VectorBucketName: &s.Bucket, IndexName: aws.String(Name(s.Account)), ReturnMetadata: true}
	for _, message := range messages {
		ask.Keys = append(ask.Keys, textKey(message))
	}
	reply, err := s.Client.GetVectors(ctx, ask)
	if err != nil {
		return nil, fmt.Errorf("read what messages say: %w", codeOf(err))
	}
	texts := map[string]string{}
	for _, v := range reply.Vectors {
		var fields struct {
			Subject string   `document:"subject"`
			Sender  string   `document:"from_display"`
			From    []string `document:"from"`
			Date    int64    `document:"date"`
			Body    string   `document:"body_exact"`
		}
		if v.Metadata == nil || v.Metadata.UnmarshalSmithyDocument(&fields) != nil {
			return nil, errors.New("what a message says isn't as it was stored")
		}
		from := fields.Sender
		if len(fields.From) > 0 {
			_, address, _ := strings.Cut(fields.From[0], "#") // as AddressValue makes it
			if from == "" {
				from = address
			} else {
				from += " (" + address + ")"
			}
		}
		id, _, _ := strings.Cut(aws.ToString(v.Key), "#")
		texts[id] = "Subject: " + fields.Subject + "\nFrom: " + from + "\nDate: " + time.Unix(fields.Date, 0).UTC().Format(time.DateOnly) + "\n\n" + fields.Body
	}
	return texts, nil
}
