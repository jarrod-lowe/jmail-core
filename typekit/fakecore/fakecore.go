// Package fakecore stands in for core in a type's tests, on a laptop. It takes the calls that typekit makes, and keeps
// what it gets in memory:
//
//	core := fakecore.New(t)
//	core.Claim("account1", contract.Address{Kind: "sample", Value: "someone@sample.example"})
//	client, err := typekit.New(core.URL, "sample", core.Config())
//
// It refuses what core refuses: a request that isn't signed, one that breaks the contract, a message of a type that isn't
// registered, and one whose files aren't there. Core's own tests check that it agrees with the API's document.
package fakecore

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/typekit"
)

const (
	region      = "ap-southeast-2"
	contentRole = "content"
	maxFiles    = 1001
	maxFileSize = 5 << 30
	linksLast   = 15 * time.Minute
)

var made = aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}

// Core is a fake core. Its methods can be used while requests come in.
type Core struct {
	URL string

	mu        sync.Mutex
	manifests map[string]contract.Manifest // by type
	accounts  map[string]bool
	owners    map[contract.Address]string
	promised  map[messageKey][]file
	uploaded  map[string][]byte // by message, file ID and hash
	links     map[string]link
	messages  []*Message
	faults    map[typekit.Call][]int
	requests  map[typekit.Call]int
}

// Message is one that was stored.
type Message struct {
	Type, Account       string
	MessageID, ThreadID string
	Envelope            contract.Envelope // of its first delivery
	Content             contract.Content
	Files               map[string]File // by ID, without content.json
	Deliveries          []string        // each DeliveryID once, in the order that they came
	DeliveredTo         []string        // the addresses of all deliveries
}

// File is what was uploaded.
type File struct {
	MediaType, Charset string
	Data               []byte
}

type messageKey struct{ account, id string }

type file struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Size      *int64 `json:"size"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"mediaType"`
	Charset   string `json:"charset"`
}

type link struct {
	name    string // of the file, in uploaded
	size    int64
	headers map[string]string
}

// New starts one that has no accounts and knows no types. It ends with the test.
func New(t testing.TB) *Core {
	t.Helper()
	c := &Core{
		manifests: map[string]contract.Manifest{},
		accounts:  map[string]bool{}, owners: map[contract.Address]string{}, promised: map[messageKey][]file{},
		uploaded: map[string][]byte{}, links: map[string]link{},
		faults: map[typekit.Call][]int{}, requests: map[typekit.Call]int{},
	}
	mux := http.NewServeMux()
	const types = "POST /sys/v1/types/{type}"
	mux.Handle("PUT /sys/v1/types/{type}/manifest", c.call(typekit.CallRegister, c.register))
	mux.Handle(types+"/addresses:resolve", c.call(typekit.CallResolve, c.resolve))
	mux.Handle(types+"/accounts/{acct}/messages:prepare", c.call(typekit.CallPrepare, c.prepare))
	mux.Handle(types+"/accounts/{acct}/messages:commit", c.call(typekit.CallCommit, c.commit))
	mux.Handle("PUT /upload/{link}", c.call(typekit.CallUpload, c.upload))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { asAWS(http.StatusNotFound).write(w) })
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	c.URL = server.URL
	return c
}

// Config is the AWS config for typekit.New. With it, retries don't wait.
func (c *Core) Config() aws.Config {
	return aws.Config{
		Region:      region,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return made, nil }),
		Retryer: func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
			})
		},
	}
}

// AddAccount makes an account.
func (c *Core) AddAccount(account string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts[account] = true
}

// Claim gives an address to an account, and makes the account if it isn't there.
func (c *Core) Claim(account string, address contract.Address) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts[account] = true
	c.owners[address] = account
}

// Lost is for Fail: the request does its work, and the connection breaks before the answer.
const Lost = -1

// Fail makes the next requests of a call fail, one with each of these statuses, or with Lost. The answers to 403, 404
// and 429 are as AWS gives them when core doesn't get the request.
func (c *Core) Fail(call typekit.Call, statuses ...int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.faults[call] = append(c.faults[call], statuses...)
}

// Requests is how many requests there were of a call, those that failed among them.
func (c *Core) Requests(call typekit.Call) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests[call]
}

// Manifest gives what a type registered with last. It isn't ok if the type isn't registered.
func (c *Core) Manifest(kind string) (m contract.Manifest, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok = c.manifests[kind]
	return m, ok
}

// Messages gives what is stored, the oldest first.
func (c *Core) Messages() []Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	messages := make([]Message, len(c.messages))
	for i, m := range c.messages {
		messages[i] = *m
		messages[i].Files = maps.Clone(m.Files)
		messages[i].Deliveries = slices.Clone(m.Deliveries)
		messages[i].DeliveredTo = slices.Clone(m.DeliveredTo)
	}
	return messages
}

type answer struct {
	status int
	body   any // nil for none
}

func (a answer) write(w http.ResponseWriter) {
	if a.body == nil {
		w.WriteHeader(a.status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(a.status)
	_ = json.MarshalWrite(w, a.body)
}

func asAWS(status int) answer {
	return answer{status, map[string]string{"message": http.StatusText(status)}}
}

func refuse(status int, kind typekit.Kind, places ...typekit.Field) answer {
	return answer{status, map[string]any{"error": struct {
		Kind   typekit.Kind    `json:"kind"`
		Fields []typekit.Field `json:"fields,omitempty"`
	}{kind, places}}}
}

func badRequest(place string) answer {
	return refuse(http.StatusBadRequest, typekit.KindInvalidRequest, typekit.Field{In: "body", Name: place})
}

func notRegistered() answer {
	return refuse(http.StatusConflict, typekit.KindConflict, typekit.Field{In: "path", Name: "type"})
}

func failure(call typekit.Call, status int) answer {
	switch {
	case call == typekit.CallUpload:
		return answer{status: status}
	case status == http.StatusForbidden || status == http.StatusNotFound || status == http.StatusTooManyRequests:
		return asAWS(status)
	case status == http.StatusBadRequest:
		return refuse(status, typekit.KindInvalidRequest)
	case status == http.StatusConflict:
		return refuse(status, typekit.KindConflict)
	}
	return refuse(status, typekit.KindServerFail)
}

// call does what every request needs, one at a time.
func (c *Core) call(name typekit.Call, do func(r *http.Request, body []byte) answer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		result, lost := c.answer(name, do, r, body)
		if lost {
			panic(http.ErrAbortHandler)
		}
		result.write(w)
	})
}

func (c *Core) answer(name typekit.Call, do func(*http.Request, []byte) answer, r *http.Request, body []byte) (a answer, lost bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests[name]++
	fault := 0
	if next := c.faults[name]; len(next) > 0 {
		fault, c.faults[name] = next[0], next[1:]
	}
	switch {
	case fault > 0:
		return failure(name, fault), false
	case name != typekit.CallUpload && !signed(r, body):
		return asAWS(http.StatusForbidden), false
	}
	return do(r, body), fault == Lost
}

// signed says whether the signature is the one for this request.
func signed(r *http.Request, body []byte) bool {
	at, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil || time.Since(at).Abs() > 5*time.Minute {
		return false
	}
	address := "https://" + r.Host + r.RequestURI
	again, err := http.NewRequestWithContext(r.Context(), r.Method, address, bytes.NewReader(body)) //nolint:gosec // it is signed, and never sent
	if err != nil {
		return false
	}
	again.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	hash := sha256.Sum256(body)
	err = v4.NewSigner().SignHTTP(r.Context(), made, again, hex.EncodeToString(hash[:]), "execute-api", region, at)
	return err == nil && again.Header.Get("Authorization") == r.Header.Get("Authorization")
}

// These are as in api/openapi.yaml.
var (
	kindName  = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,31}$`)
	fileID    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	hexHash   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	mediaType = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]*/[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]*$`)
	charset   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,39}$`)
	fileRoles = []string{"raw", "attachment", "inline", "body", contentRole}
)

func (c *Core) register(r *http.Request, body []byte) answer {
	m, err := contract.ParseManifest(body)
	if broken, ok := errors.AsType[*contract.Error](err); ok {
		return badRequest(broken.Path)
	}
	if m.Type != r.PathValue("type") {
		return badRequest("/type")
	}
	if last, ok := c.manifests[m.Type]; ok && last.Audience != m.Audience {
		return refuse(http.StatusConflict, typekit.KindConflict, typekit.Field{In: "body", Name: "/audience"})
	}
	c.manifests[m.Type] = m
	return answer{status: http.StatusNoContent}
}

func (c *Core) resolve(_ *http.Request, body []byte) answer {
	var request struct {
		Addresses []contract.Address `json:"addresses"`
	}
	if json.Unmarshal(body, &request, json.RejectUnknownMembers(true)) != nil {
		return badRequest("")
	}
	if n := len(request.Addresses); n < 1 || n > 10 {
		return badRequest("/addresses")
	}
	for i, a := range request.Addresses {
		if !kindName.MatchString(a.Kind) {
			return badRequest(fmt.Sprintf("/addresses/%d/kind", i))
		}
		if a.Value == "" || utf8.RuneCountInString(a.Value) > 1000 {
			return badRequest(fmt.Sprintf("/addresses/%d/value", i))
		}
	}
	for _, a := range request.Addresses {
		if account, ok := c.owners[a]; ok {
			return answer{http.StatusOK, map[string]string{"account": account}}
		}
	}
	return answer{http.StatusOK, struct{}{}}
}

type header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type upload struct {
	ID      string   `json:"id"`
	URL     string   `json:"url"`
	Headers []header `json:"headers"`
}

type prepared struct {
	MessageID string    `json:"messageId"`
	Exists    bool      `json:"exists"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	Uploads   []upload  `json:"uploads,omitempty"`
}

func (c *Core) prepare(r *http.Request, body []byte) answer {
	var request struct {
		DedupeKey string `json:"dedupeKey"`
		Files     []file `json:"files"`
	}
	if json.Unmarshal(body, &request, json.RejectUnknownMembers(true)) != nil {
		return badRequest("")
	}
	if n := utf8.RuneCountInString(request.DedupeKey); n < 1 || n > 512 {
		return badRequest("/dedupeKey")
	}
	if n := len(request.Files); n < 1 || n > maxFiles {
		return badRequest("/files")
	}
	seen := map[string]bool{}
	for i, f := range request.Files {
		if wrong := f.wrong(); wrong != "" || seen[f.ID] {
			return badRequest(fmt.Sprintf("/files/%d/%s", i, cmp.Or(wrong, "id")))
		}
		seen[f.ID] = true
	}
	if _, ok := c.manifests[r.PathValue("type")]; !ok {
		return notRegistered()
	}
	key := keyOf(r, request.DedupeKey)
	if !c.accounts[key.account] {
		return refuse(http.StatusNotFound, typekit.KindNotFound)
	}
	reply := prepared{MessageID: key.id, Exists: c.find(key) != nil}
	if reply.Exists {
		return answer{http.StatusOK, reply}
	}
	c.promised[key] = request.Files
	reply.ExpiresAt = time.Now().Add(linksLast).UTC().Truncate(time.Second)
	for _, f := range request.Files {
		reply.Uploads = append(reply.Uploads, c.link(r, key, f))
	}
	return answer{http.StatusOK, reply}
}

// wrong gives the name of the first value that isn't as the API's document says, or nothing.
func (f file) wrong() string {
	switch {
	case !fileID.MatchString(f.ID):
		return "id"
	case !slices.Contains(fileRoles, f.Role):
		return "role"
	case f.Size == nil || *f.Size < 0 || *f.Size > maxFileSize:
		return "size"
	case !hexHash.MatchString(f.SHA256):
		return "sha256"
	case len(f.MediaType) > 127 || !mediaType.MatchString(f.MediaType):
		return "mediaType"
	case f.Charset != "" && !charset.MatchString(f.Charset):
		return "charset"
	}
	return ""
}

// link makes a link that takes exactly this file.
func (c *Core) link(r *http.Request, key messageKey, f file) upload {
	hash, _ := hex.DecodeString(f.SHA256) // which was checked
	contentType := f.MediaType
	if f.Charset != "" {
		contentType += "; charset=" + f.Charset
	}
	headers := map[string]string{
		"Content-Length": strconv.FormatInt(*f.Size, 10), "Content-Type": contentType, "If-None-Match": "*",
		"X-Amz-Checksum-Sha256": base64.StdEncoding.EncodeToString(hash),
	}
	name := rand.Text()
	c.links[name] = link{name: fileName(key, f), size: *f.Size, headers: headers}
	given := upload{ID: f.ID, URL: "http://" + r.Host + "/upload/" + name}
	for _, h := range slices.Sorted(maps.Keys(headers)) {
		given.Headers = append(given.Headers, header{h, headers[h]})
	}
	return given
}

func fileName(key messageKey, f file) string {
	return key.account + "/" + key.id + "/" + f.ID + "-" + f.SHA256
}

// upload answers as S3 does.
func (c *Core) upload(r *http.Request, body []byte) answer {
	to, ok := c.links[r.PathValue("link")]
	if !ok || r.ContentLength != to.size {
		return answer{status: http.StatusForbidden}
	}
	for name, value := range to.headers {
		if name != "Content-Length" && r.Header.Get(name) != value {
			return answer{status: http.StatusForbidden}
		}
	}
	hash := sha256.Sum256(body)
	if base64.StdEncoding.EncodeToString(hash[:]) != to.headers["X-Amz-Checksum-Sha256"] {
		return answer{status: http.StatusBadRequest}
	}
	if _, ok := c.uploaded[to.name]; ok {
		return answer{status: http.StatusPreconditionFailed}
	}
	c.uploaded[to.name] = body
	return answer{status: http.StatusOK}
}

// keyOf makes the same ID as core does.
func keyOf(r *http.Request, dedupeKey string) messageKey {
	hash := sha256.New()
	for _, part := range []string{r.PathValue("acct"), r.PathValue("type"), dedupeKey} {
		_, _ = fmt.Fprintf(hash, "%d:%s", len(part), part)
	}
	return messageKey{r.PathValue("acct"), strings.ToLower(base32.StdEncoding.EncodeToString(hash.Sum(nil)))[:26]}
}

func (c *Core) find(key messageKey) *Message {
	for _, m := range c.messages {
		if m.Account == key.account && m.MessageID == key.id {
			return m
		}
	}
	return nil
}

func (c *Core) commit(r *http.Request, body []byte) answer {
	envelope, err := contract.ParseEnvelope(body)
	if broken, ok := errors.AsType[*contract.Error](err); ok {
		return badRequest(broken.Path)
	}
	if _, ok := c.manifests[r.PathValue("type")]; !ok {
		return notRegistered()
	}
	if place := cantBeStored(envelope); place != "" {
		return badRequest(place)
	}
	key := keyOf(r, envelope.DedupeKey)
	if !c.accounts[key.account] {
		return refuse(http.StatusNotFound, typekit.KindNotFound)
	}
	m := c.find(key)
	switch {
	case m == nil:
		m = &Message{
			Type: r.PathValue("type"), Account: key.account, MessageID: key.id, ThreadID: strings.ToLower(rand.Text()), Envelope: envelope,
		}
		if wrong := c.takeFiles(key, m); wrong != nil {
			return *wrong
		}
		c.messages = append(c.messages, m)
	case slices.Contains(m.Deliveries, envelope.DeliveryID):
		return m.stored()
	}
	m.Deliveries = append(m.Deliveries, envelope.DeliveryID)
	for _, address := range envelope.DeliveredTo {
		if !slices.Contains(m.DeliveredTo, address) {
			m.DeliveredTo = append(m.DeliveredTo, address)
		}
	}
	return m.stored()
}

func (m *Message) stored() answer {
	return answer{http.StatusOK, typekit.Stored{MessageID: m.MessageID, ThreadID: m.ThreadID}}
}

// cantBeStored finds what the contract allows and core's table can't hold.
func cantBeStored(e contract.Envelope) string {
	if e.SortAt.UnixMilli() < 0 {
		return "/sortAt"
	}
	for _, value := range e.Variables {
		if n, ok := value.(float64); ok && n != 0 && (math.Abs(n) < 1e-130 || math.Abs(n) > 1e125) {
			return "/variables"
		}
	}
	return ""
}

// takeFiles gives the message its files, or says why it can't: the envelope must have exactly those that were promised
// last, and all of them must be there.
func (c *Core) takeFiles(key messageKey, m *Message) *answer {
	conflict := refuse(http.StatusConflict, typekit.KindConflict)
	promised := c.promised[key]
	if len(promised) != len(m.Envelope.Files)+1 {
		return &conflict
	}
	byID := map[string]file{}
	for _, f := range promised {
		byID[f.ID] = f
		if _, ok := c.uploaded[fileName(key, f)]; !ok {
			return &conflict
		}
	}
	m.Files = map[string]File{}
	for _, f := range m.Envelope.Files {
		p := byID[f.ID]
		if p.Role != string(f.Role) {
			return &conflict
		}
		m.Files[f.ID] = File{p.MediaType, p.Charset, c.uploaded[fileName(key, p)]}
	}
	content := byID[m.Envelope.Content.File]
	if content.Role != contentRole || content.SHA256 != m.Envelope.Content.SHA256 {
		return &conflict
	}
	var err error
	if m.Content, err = readContent(c.uploaded[fileName(key, content)]); err != nil {
		wrong := badRequest("/content")
		return &wrong
	}
	delete(c.promised, key)
	return nil
}

func readContent(zipped []byte) (contract.Content, error) {
	unzip, err := gzip.NewReader(bytes.NewReader(zipped))
	if err != nil {
		return contract.Content{}, err
	}
	data, err := io.ReadAll(io.LimitReader(unzip, contract.MaxContentBytes+1))
	if err != nil {
		return contract.Content{}, err
	}
	return contract.ParseContent(data)
}
