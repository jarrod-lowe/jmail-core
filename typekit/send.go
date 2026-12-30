package typekit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

// This file signs requests and sends them. If rdk one day makes a client for an external-api, that can take its place.

const (
	coreTimeout   = 35 * time.Second // a little more than API Gateway lets core take
	uploadTimeout = 2 * time.Minute
	maxReply      = 10_000_000 // more than API Gateway passes on
)

var client = &http.Client{
	// A redirect would send the message to somewhere else.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// ask makes a signed call to core, and reads the reply. If reply is nil, there should be none.
func (c *Client) ask(ctx context.Context, call Call, method, path string, body, reply any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return &Error{Call: CallCheck, what: "the request can't be written as JSON"} // the cause could have a value in it
	}
	want := http.StatusOK
	if reply == nil {
		want = http.StatusNoContent
	}
	hash := sha256.Sum256(data)
	return c.try(ctx, call, func() error {
		ctx, cancel := context.WithTimeout(ctx, coreTimeout)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, method, c.url+"/sys/v1/types/"+c.kind+path, bytes.NewReader(data))
		if err != nil {
			return &Error{Call: CallCheck, what: "the request can't be made"}
		}
		request.Header.Set("Content-Type", "application/json")
		credentials, err := c.credentials.Retrieve(ctx)
		if err != nil {
			return &Error{Call: call, what: "there are no AWS credentials to sign with"}
		}
		err = v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(hash[:]), "execute-api", c.region, time.Now())
		if err != nil {
			return &Error{Call: call, what: "the request can't be signed"}
		}
		status, answer, err := send(call, request)
		if err != nil {
			return err
		}
		if status != want {
			return refusal(call, status, answer)
		}
		if reply == nil {
			return nil
		}
		if err := json.Unmarshal(answer, reply); err != nil {
			return &Error{Call: call, what: "core's answer can't be read"}
		}
		return nil
	})
}

// refusal reads an error of core's. AWS's own have another shape, {"message": "..."}, and so no kind.
func refusal(call Call, status int, answer []byte) *Error {
	var body struct {
		Error struct {
			Kind   Kind    `json:"kind"`
			Fields []Field `json:"fields"`
		} `json:"error"`
	}
	if json.Unmarshal(answer, &body) != nil {
		return &Error{Call: call, Status: status}
	}
	return &Error{Call: call, Status: status, Kind: body.Error.Kind, Fields: body.Error.Fields}
}

// put uploads a file by its link, which is signed already.
func (c *Client) put(ctx context.Context, to upload, data []byte) error {
	return c.try(ctx, CallUpload, func() error {
		ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodPut, to.URL, bytes.NewReader(data))
		if err != nil {
			return &Error{Call: CallUpload, what: "the link isn't a link"}
		}
		for _, h := range to.Headers {
			// Go sends the length of what there is, which is what core was told.
			if http.CanonicalHeaderKey(h.Name) != "Content-Length" {
				request.Header.Set(h.Name, h.Value)
			}
		}
		status, _, err := send(CallUpload, request)
		if err != nil {
			return err
		}
		if status != http.StatusOK && status != http.StatusPreconditionFailed { // it is there already
			return &Error{Call: CallUpload, Status: status}
		}
		return nil
	})
}

func send(call Call, request *http.Request) (status int, body []byte, err error) {
	reply, err := client.Do(request)
	if err == nil {
		defer func() { _ = reply.Body.Close() }()
		body, err = io.ReadAll(io.LimitReader(reply.Body, maxReply))
	}
	if err != nil {
		return 0, nil, &Error{Call: call, what: why(err), lost: true}
	}
	return reply.StatusCode, body, nil
}

// why gives a reason that is safe to log. The error itself has the link, or the name of the host.
func why(err error) string {
	var dns *net.DNSError
	var number syscall.Errno
	var slow net.Error
	switch {
	case errors.As(err, &dns):
		return "no answer: the name of the host can't be looked up"
	case errors.As(err, &number):
		return "no answer: " + number.Error()
	case errors.As(err, &slow) && slow.Timeout():
		return "no answer in time"
	}
	return "no answer"
}

// try does something until it succeeds or the retryer gives up. If the caller's context ends, that is the error.
func (c *Client) try(ctx context.Context, call Call, do func() error) error {
	for attempt := 1; ; attempt++ {
		err := do()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return stopped(ctx, call)
		}
		if attempt >= c.retryer.MaxAttempts() || !c.retryer.IsErrorRetryable(err) && !beingUploaded(err) {
			return err
		}
		if err := c.wait(ctx, call, attempt, err); err != nil {
			return err
		}
	}
}

// beingUploaded says whether S3 refused a file only because the same one is on its way, which may yet fail.
func beingUploaded(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Call == CallUpload && e.Status == http.StatusConflict
}

func (c *Client) wait(ctx context.Context, call Call, attempt int, after error) error {
	delay, err := c.retryer.RetryDelay(attempt, after)
	if err != nil {
		return &Error{Call: call, what: "how long to wait can't be decided"}
	}
	select {
	case <-ctx.Done():
		return stopped(ctx, call)
	case <-time.After(delay):
		return nil
	}
}

func stopped(ctx context.Context, call Call) *Error {
	return &Error{Call: call, what: "stopped", cause: ctx.Err()}
}
