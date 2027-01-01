package clock

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/schedule"
)

const queue = "https://sqs.madeup.example/work"

// hour does a run with these accounts, for whom the queue takes no job if refused has them. It gives the jobs that it took.
func hour(t *testing.T, accounts []string, refused ...string) (jobs []string, err error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch _, operation, _ := strings.Cut(r.Header.Get("X-Amz-Target"), "."); operation {
		case "Query":
			if fmt.Sprint(body["ExpressionAttributeValues"]) != "map[:pk:map[S:ACCTS]]" || body["ConsistentRead"] != true {
				t.Errorf("it reads %v", body)
			}
			// A page for each account, and the last is empty.
			n := 0
			if start, ok := body["ExclusiveStartKey"].(map[string]any); ok {
				n = 1 + slices.Index(accounts, start["SK"].(map[string]any)["S"].(string))
			}
			if n == len(accounts) {
				_, _ = fmt.Fprint(w, `{"Items":[]}`)
				return
			}
			key := fmt.Sprintf(`{"PK":{"S":"ACCTS"},"SK":{"S":%q}}`, accounts[n])
			_, _ = fmt.Fprintf(w, `{"Items":[%s],"LastEvaluatedKey":%s}`, key, key)
		case "SendMessage":
			sent, _ := body["MessageBody"].(string)
			if body["QueueUrl"] != queue || slices.ContainsFunc(refused, func(a string) bool { return strings.Contains(sent, a) }) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, `{"__type":"com.amazonaws.sqs#OverLimit"}`)
				return
			}
			jobs = append(jobs, sent)
			sum := md5.Sum([]byte(sent)) // as SQS replies
			_, _ = fmt.Fprintf(w, `{"MessageId":"m","MD5OfMessageBody":%q}`, hex.EncodeToString(sum[:]))
		default:
			t.Errorf("it asks for %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("MAIN_TABLE_NAME", "main")
	t.Setenv("WORK_QUEUE_URL", queue)
	h, err := with(aws.Config{
		Region: "ap-southeast-2", BaseEndpoint: &server.URL, RetryMaxAttempts: 1,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.Hourly(t.Context(), schedule.Run{})
	return jobs, err
}

func TestEachAccountGetsAJob(t *testing.T) {
	jobs, err := hour(t, []string{"a1", "a2", "a3"})
	want := []string{`{"task":"time-comes","account":"a1"}`, `{"task":"time-comes","account":"a2"}`, `{"task":"time-comes","account":"a3"}`}
	if err != nil || !slices.Equal(jobs, want) {
		t.Errorf("it sent %q, with the error %v", jobs, err)
	}
	if jobs, err := hour(t, nil); err != nil || jobs != nil {
		t.Errorf("with no accounts it sent %q, with the error %v", jobs, err)
	}
}

func TestAJobThatCanNotBeSent(t *testing.T) {
	jobs, err := hour(t, []string{"a1", "a2", "a3"}, "a1", "a2")
	if err == nil || !strings.HasPrefix(err.Error(), "2 of 3 jobs") || !slices.Equal(jobs, []string{`{"task":"time-comes","account":"a3"}`}) {
		t.Errorf("it sent %q, with the error %v", jobs, err)
	}
}

func TestItNeedsItsSettings(t *testing.T) {
	for _, missing := range []string{"MAIN_TABLE_NAME", "WORK_QUEUE_URL"} {
		t.Setenv("MAIN_TABLE_NAME", "main")
		t.Setenv("WORK_QUEUE_URL", queue)
		t.Setenv(missing, "")
		if _, err := New(t.Context()); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("without %s the error is %v", missing, err)
		}
	}
}
