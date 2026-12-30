package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	// tries and sendTime are how often a message is sent, and how long all of that may take. AWS
	// answered one of 20 with an error of its own when this was tried, and the next went well.
	tries    = 3
	sendTime = 2500 * time.Millisecond
	// firstWait is about how long the wait before the second try is. The next is twice that.
	firstWait = 100 * time.Millisecond
	// maxAnswer is more than AWS ever answers.
	maxAnswer = 64 << 10
)

// Sender sends messages to the channels of one definition. The generated client has one. It can
// be used by several goroutines at once.
type Sender struct {
	url, channels, region string
	credentials           aws.CredentialsProvider
	client                aws.HTTPClient
}

// NewSender makes a Sender with the credentials of cfg. prefix is how the environment variables
// start that the function's connection gives, such as LIVE.
func NewSender(cfg aws.Config, prefix string) (*Sender, error) {
	host, channels := os.Getenv(prefix+"_HOST"), os.Getenv(prefix+"_CHANNELS")
	if host == "" || channels == "" {
		return nil, fmt.Errorf("the environment variables %[1]s_HOST and %[1]s_CHANNELS are not set: does the function connect to it, with the profile send?", prefix)
	}
	region := os.Getenv("AWS_REGION") // the function's own, which is where the address is: cfg can be for another
	if region == "" {
		return nil, errors.New("AWS_REGION is not set")
	}
	if cfg.Credentials == nil {
		return nil, errors.New("the AWS config has no credentials to send with")
	}
	s := &Sender{"https://" + host + "/event", channels, region, cfg.Credentials, cfg.HTTPClient}
	if s.client == nil {
		s.client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return s, nil
}

// Send sends one message to a channel, by its name in the definition and its values. An error
// means that it may not have arrived. None ever has the message or a value in it.
func (s *Sender) Send(ctx context.Context, channel string, values []string, message any) error {
	fail := func(why string, err error) error {
		if err != nil {
			return fmt.Errorf("the message to the channel %q may not have arrived: %s: %w", channel, why, err)
		}
		return fmt.Errorf("the message to the channel %q may not have arrived: %s", channel, why)
	}
	if !allUsable(values) {
		return fmt.Errorf("the message to the channel %q was not sent: a value has to be 1 to 50 letters, digits and dashes", channel)
	}
	event, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("the message to the channel %q was not sent: its type %T cannot be written as JSON", channel, message)
	}
	body, err := json.Marshal(struct {
		Channel string   `json:"channel"`
		Events  []string `json:"events"`
	}{s.channels + "/" + strings.Join(append([]string{channel}, values...), "/"), []string{string(event)}})
	if err != nil {
		return fail("rdk cannot write the request", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, sendTime)
	defer cancel()
	wait := firstWait
	for try := 1; ; try++ {
		again, why, err := s.once(ctx, body)
		if why == "" {
			return nil
		}
		if !again || try == tries || ctx.Err() != nil {
			return fail(why, err)
		}
		select {
		case <-ctx.Done():
			return fail(why, ctx.Err())
		case <-time.After(wait/2 + rand.N(wait)): //nolint:gosec // it only spreads the tries
		}
		wait *= 2
	}
}

// once sends it once. why is empty if it arrived, and again says that another try can help.
func (s *Sender) once(ctx context.Context, body []byte) (again bool, why string, err error) {
	credentials, err := s.credentials.Retrieve(ctx)
	if err != nil {
		return false, "there are no credentials to send with", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return false, "the address of the live updates cannot be used", nil
	}
	request.Header.Set("Content-Type", "application/json")
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(sum[:]), "appsync", s.region, time.Now()); err != nil {
		return false, "the request cannot be signed", nil
	}
	answer, err := s.client.Do(request)
	if err != nil {
		return true, "AWS did not answer", err
	}
	defer func() { _ = answer.Body.Close() }()
	text, err := io.ReadAll(io.LimitReader(answer.Body, maxAnswer))
	if answer.StatusCode != http.StatusOK {
		// The text of the answer stays out, as it can quote what was sent.
		return answer.StatusCode >= 500 || answer.StatusCode == http.StatusTooManyRequests, fmt.Sprintf("AWS answered %d", answer.StatusCode), nil
	}
	if err != nil {
		return true, "AWS's answer broke off", err
	}
	var said struct{ Failed, Successful []json.RawMessage }
	if json.Unmarshal(text, &said) != nil || len(said.Failed) > 0 || len(said.Successful) != 1 {
		return false, "AWS does not say that it took it", nil
	}
	return false, "", nil
}
