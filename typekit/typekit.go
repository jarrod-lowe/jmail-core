// Package typekit is how a message type calls core. A type registers with Register, finds out who owns an address with
// Resolve, and gives core a message with Store. "Registration" and "Intake calls" in TYPE-CONTRACT.md describe the calls
// behind them.
//
// Every call can be repeated safely, so a type keeps its source item until Store succeeds, and starts again after any
// failure, unless Hopeless says that it won't help.
package typekit

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/jarrod-lowe/jmail-core/contract"
	"golang.org/x/sync/errgroup"
)

const (
	// contentID is the ID and the role of content.json, so no other file can have this ID.
	contentID        = "content"
	contentMediaType = "application/gzip" // it is stored zipped
	usualMediaType   = "application/octet-stream"

	storeTries    = 3 // from prepare on
	uploadsAtOnce = 4
	firstWait     = 500 * time.Millisecond
	longestWait   = 5 * time.Second
)

// Client calls core for one type of message. It can be used by many goroutines at once.
type Client struct {
	url, kind   string
	region      string
	credentials aws.CredentialsProvider
	retryer     aws.Retryer
	manifest    atomic.Pointer[jsontext.Value] // what Register was given last, or nil
}

var kindName = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,31}$`) // as in api/openapi.yaml

// New makes a client for the type of this name, such as sample. The address is that of core's API, as core publishes
// it. The config's credentials sign each request, and its Region has to be that of the API.
//
// Each request is tried three times over a few seconds. If the config has a Retryer, that decides instead.
func New(address, kind string, config aws.Config) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, errors.New("typekit: the address of core's API is not a web address")
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("typekit: the address of core's API has no https") // but for a fake one on this computer
	}
	if !kindName.MatchString(kind) {
		return nil, errors.New("typekit: the name of the type must be a small letter, then up to 31 letters and digits")
	}
	if config.Region == "" || config.Credentials == nil {
		return nil, errors.New("typekit: the AWS config has no Region, or no credentials")
	}
	c := &Client{
		url: strings.TrimSuffix(address, "/"), kind: kind, region: config.Region, credentials: config.Credentials,
		retryer: retry.NewStandard(func(o *retry.StandardOptions) { o.BaseDelay, o.MaxBackoff = firstWait, longestWait }),
	}
	if config.Retryer != nil {
		c.retryer = config.Retryer()
	}
	return c, nil
}

// Register tells core what the type is. Core takes no messages of the type before that. Call it whenever a function
// starts, before the function does anything else. The same manifest again changes nothing.
//
// If it fails, log the error and carry on. If core refused the manifest, the last good one stays in use. The client
// remembers this one all the same, and Store sends it again if core turns out not to know the type.
func (c *Client) Register(ctx context.Context, m contract.Manifest) error {
	if err := m.Validate(); err != nil {
		return &Error{Call: CallRegister, what: "the manifest isn't as it should be", cause: err}
	}
	if m.Type != c.kind {
		return &Error{Call: CallRegister, what: "the manifest is another type's than the client"}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return &Error{Call: CallRegister, what: "the manifest can't be written as JSON"} // the cause could have a value in it
	}
	manifest := jsontext.Value(data) // as JSON, so that the caller can't change it
	c.manifest.Store(&manifest)
	return c.register(ctx, manifest)
}

func (c *Client) register(ctx context.Context, manifest jsontext.Value) error {
	return c.ask(ctx, CallRegister, http.MethodPut, "/manifest", manifest, nil)
}

// Resolve gives the account that owns the first of these addresses that anybody owns. It isn't found if nobody owns
// any of them. Core compares them exactly, and takes from 1 to 10.
func (c *Client) Resolve(ctx context.Context, addresses []contract.Address) (account string, found bool, err error) {
	var reply struct {
		Account string `json:"account"`
	}
	err = c.ask(ctx, CallResolve, http.MethodPost, "/addresses:resolve", struct {
		Addresses []contract.Address `json:"addresses"`
	}{addresses}, &reply)
	return reply.Account, reply.Account != "", err
}

// Message is a message to store.
type Message struct {
	// Envelope is what core needs to know. Store sets its ContractVersion, Files and Content, so leave those out.
	Envelope contract.Envelope
	// Content is what the message says. Store sets its ContractVersion.
	Content contract.Content
	// Files are the message's others, in the order that the envelope lists them. None may have the ID "content".
	Files []File
}

// File is a file of a message, whole.
type File struct {
	ID        string
	Role      contract.FileRole
	Name      string // empty if it has none
	MediaType string // without parameters. If it is empty, core gets application/octet-stream
	Charset   string // of a text, if it is known
	Data      []byte
}

// Stored is where core has put a message.
type Stored struct {
	MessageID string `json:"messageId"`
	ThreadID  string `json:"threadId"`
}

// Store gives core a message and its files. Once it returns without an error, core has the message and won't lose it.
// A repeat with the same DedupeKey and DeliveryID changes nothing, and gives the same answer.
//
// It checks the message against the contract before it sends anything. If core doesn't know the type, it registers it with
// the manifest that Register was given, and tries again.
func (c *Client) Store(ctx context.Context, account string, m Message) (Stored, error) {
	envelope, files, err := assemble(m)
	if err != nil {
		return Stored{}, err
	}
	for try := 1; ; try++ {
		stored, err := c.storeOnce(ctx, account, envelope, files)
		if err == nil || try == storeTries {
			return stored, err
		}
		if manifest := c.manifest.Load(); manifest != nil && unregistered(err) {
			if err := c.register(ctx, *manifest); err != nil {
				return Stored{}, err
			}
			continue // there is nothing to wait for
		}
		if !startAgain(err) {
			return Stored{}, err
		}
		if err := c.wait(ctx, CallCommit, try, err); err != nil {
			return Stored{}, err
		}
	}
}

func (c *Client) storeOnce(ctx context.Context, account string, e contract.Envelope, files []promise) (Stored, error) {
	messages := "/accounts/" + url.PathEscape(account) + "/messages:"
	var prepared struct {
		Exists  bool     `json:"exists"`
		Uploads []upload `json:"uploads"`
	}
	err := c.ask(ctx, CallPrepare, http.MethodPost, messages+"prepare", struct {
		DedupeKey string    `json:"dedupeKey"`
		Files     []promise `json:"files"`
	}{e.DedupeKey, files}, &prepared)
	if err != nil {
		return Stored{}, err
	}
	if !prepared.Exists {
		if err := c.uploadAll(ctx, prepared.Uploads, files); err != nil {
			return Stored{}, err
		}
	}
	var stored Stored
	err = c.ask(ctx, CallCommit, http.MethodPost, messages+"commit", e, &stored)
	return stored, err
}

// startAgain says whether to prepare the message again: core doesn't have the files that it was promised, as after two
// deliveries at once, or a link no longer works.
func startAgain(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && (e.Call == CallCommit && e.Status == http.StatusConflict && !unregistered(err) ||
		e.Call == CallUpload && e.Status == http.StatusForbidden)
}

// promise is a file, as messages:prepare gets it.
type promise struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Size      int    `json:"size"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"mediaType"`
	Charset   string `json:"charset,omitempty"`
	data      []byte
}

func newPromise(id, role, mediaType, charset string, data []byte) promise {
	hash := sha256.Sum256(data)
	if mediaType == "" {
		mediaType = usualMediaType
	}
	return promise{id, role, len(data), hex.EncodeToString(hash[:]), mediaType, charset, data}
}

// upload is how to upload one file.
type upload struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Headers []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
}

func (c *Client) uploadAll(ctx context.Context, links []upload, files []promise) error {
	data := make(map[string][]byte, len(files))
	for _, f := range files {
		data[f.ID] = f.data
	}
	if len(links) != len(files) {
		return &Error{Call: CallPrepare, what: "core didn't give a link for each file"}
	}
	for _, link := range links {
		if _, ok := data[link.ID]; !ok {
			return &Error{Call: CallPrepare, what: "core gave a link for another file"}
		}
	}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(uploadsAtOnce)
	for _, link := range links {
		group.Go(func() error { return c.put(ctx, link, data[link.ID]) })
	}
	return group.Wait()
}

// assemble makes the envelope and the list of files, content.json among them, and checks both of the contract's parts.
func assemble(m Message) (contract.Envelope, []promise, error) {
	m.Content.ContractVersion = contract.Version
	if err := m.Content.Validate(); err != nil {
		return contract.Envelope{}, nil, invalid("content.json", err)
	}
	zipped, err := zip(m.Content)
	if err != nil {
		return contract.Envelope{}, nil, err
	}
	content := newPromise(contentID, contentID, contentMediaType, "", zipped)

	e := m.Envelope
	e.ContractVersion = contract.Version
	e.SortAt = e.SortAt.UTC()
	e.Content = contract.ContentRef{File: contentID, SHA256: content.SHA256}
	e.Files = make([]contract.File, len(m.Files))
	files := []promise{content}
	for i, f := range m.Files {
		e.Files[i] = contract.File{ID: f.ID, Role: f.Role, Name: f.Name}
		files = append(files, newPromise(f.ID, string(f.Role), f.MediaType, f.Charset, f.Data))
	}
	if err := e.Validate(); err != nil {
		return contract.Envelope{}, nil, invalid("the envelope", err)
	}
	return e, files, nil
}

// zip gives the same bytes for the same content, so that a repeat has the same hash and finds the file there.
func zip(content contract.Content) ([]byte, error) {
	data, err := json.Marshal(content, json.Deterministic(true))
	if err != nil {
		return nil, errors.New("typekit: content.json can't be written as JSON") // the cause could have a value in it
	}
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	if _, err := z.Write(data); err != nil {
		return nil, fmt.Errorf("typekit: zip content.json: %w", err)
	}
	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("typekit: zip content.json: %w", err)
	}
	return zipped.Bytes(), nil
}
