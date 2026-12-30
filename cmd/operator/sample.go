package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/madeup"
	"github.com/jarrod-lowe/jmail-core/internal/madeup/madeuptype"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

const sampleType = "sample" // a made-up type of message

// sample does what a message type does: it registers, and sends a new made-up message, to the first made-up account.
// Then it looks for that with GET /threads. The message stays there.
func sample(ctx context.Context, args []string, out io.Writer, connect connector) error {
	flags := flag.NewFlagSet("sample", flag.ContinueOnError)
	env := flags.String("env", "", "the environment, which can only be test")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *env != "test" {
		return errors.New("ENV can only be test, as the message stays there")
	}
	cfg, err := connect(ctx, *env)
	if err != nil {
		return err
	}
	address, err := ssm.NewFromConfig(cfg).GetParameter(ctx, &ssm.GetParameterInput{
		Name: aws.String("/published/" + *env + "/jmail-core/api/url"), // where rdk/addresses.yaml publishes it
	})
	if err != nil {
		return err
	}
	api := caller{url: strings.TrimSuffix(aws.ToString(address.Parameter.Value), "/"), cfg: cfg}

	// This makes the made-up account, and lets the operator's role see it.
	if err := api.call(ctx, http.MethodPut, "/sys/v1/checks/made-up-rows", http.StatusNoContent, nil); err != nil {
		return err
	}
	client, err := typekit.New(api.url, sampleType, cfg)
	if err != nil {
		return err
	}
	if err := client.Register(ctx, madeuptype.Manifest(sampleType)); err != nil {
		return err
	}
	stored, err := client.Store(ctx, madeup.Account, sampleMessage(time.Now()))
	if err != nil {
		return err
	}
	var page threadPage
	// Step 2.3 of the plan has to change this, as the call will need a login token.
	if err := api.call(ctx, http.MethodGet, "/v1/accounts/"+madeup.Account+"/threads?list=inbox", http.StatusOK, &page); err != nil {
		return err
	}
	if !slices.ContainsFunc(page.Threads, func(t thread) bool { return t.ID == stored.ThreadID }) {
		return errors.New("core stored the message, but GET /threads doesn't have it")
	}
	_, err = fmt.Fprintf(out, "Core stored a sample message in the account %s, and GET /threads has its thread, %s.\n", madeup.Account, stored.ThreadID)
	return err
}

type threadPage struct {
	Threads []thread `json:"threads"`
}

type thread struct {
	ID string `json:"id"`
}

func sampleMessage(now time.Time) typekit.Message {
	const text = "This is a made-up message, which make sample sent."
	id := rand.Text()
	return typekit.Message{
		Envelope: contract.Envelope{
			DedupeKey: "sample-" + id, DeliveryID: id, Direction: contract.DirectionIn, SortAt: now,
			SenderVerified: contract.VerifiedUnknown, SenderKind: contract.SenderPerson,
			Title: "A sample message", Preview: text,
			Participants: []contract.Participant{
				{Role: contract.RoleFrom, Name: "Sam Sample", Address: contract.Address{Kind: madeup.AddressKind, Value: "sam@madeup.example"}},
				{Role: contract.RoleTo, Address: contract.Address{Kind: madeup.AddressKind, Value: madeup.Address}},
			},
			DeliveredTo: []string{madeup.Address},
		},
		Content: contract.Content{
			Display: contract.Display{Text: text, HTML: "<p>" + text + "</p>"},
			Text:    contract.Text{Subject: "A sample message", Body: text, Full: text},
		},
		Files: []typekit.File{
			{ID: "raw", Role: contract.FileRaw, MediaType: "text/plain", Charset: "utf-8", Data: []byte(text)},
			{
				ID: "notes", Role: contract.FileAttachment, Name: "notes.txt", MediaType: "text/plain", Charset: "utf-8",
				Data: []byte("This is a made-up attachment.\n"),
			},
		},
	}
}

// caller makes the calls of core's API that aren't a message type's.
type caller struct {
	url string
	cfg aws.Config
}

// call makes a signed call without a body. Its errors never have the API's address in them.
func (c caller) call(ctx context.Context, method, path string, want int, reply any) error {
	what, _, _ := strings.Cut(method+" "+path, "?")
	request, err := http.NewRequestWithContext(ctx, method, c.url+path, nil)
	if err != nil {
		return errors.New("the address of core's API, in SSM, is not a web address")
	}
	credentials, err := c.cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return errors.New("there are no AWS credentials: is AWS_PROFILE set, and its login current?")
	}
	empty := sha256.Sum256(nil)
	err = v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(empty[:]), "execute-api", c.cfg.Region, time.Now())
	if err != nil {
		return fmt.Errorf("sign %s", what)
	}
	answer, err := (&http.Client{Timeout: 35 * time.Second}).Do(request)
	if err != nil {
		return fmt.Errorf("there is no answer to %s", what)
	}
	defer func() { _ = answer.Body.Close() }()
	switch {
	case answer.StatusCode == http.StatusForbidden:
		return fmt.Errorf("the status of %s is 403: may the role of AWS_PROFILE call core's API?", what)
	case answer.StatusCode != want:
		return fmt.Errorf("the status of %s is %d, not %d", what, answer.StatusCode, want)
	case reply == nil:
		return nil
	}
	if err := json.NewDecoder(answer.Body).Decode(reply); err != nil {
		return fmt.Errorf("the answer to %s can't be read", what)
	}
	return nil
}
