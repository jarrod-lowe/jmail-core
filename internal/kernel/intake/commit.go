package intake

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jarrod-lowe/jmail-core/contract"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/byaddress"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/chunks"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/commit"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/files"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/labels"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/lists"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/ownrules"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/threading"
	"github.com/jarrod-lowe/jmail-core/internal/kernel/unseen"
	"github.com/jarrod-lowe/jmail-core/internal/rows"
)

const (
	// envelopeFile is what the names of stored envelopes start with. The ID of a type's file can't have a dot in it.
	envelopeFile    = ".envelope-"
	envelopeVersion = 1
	putTries        = 5
	putWait         = 100 * time.Millisecond

	contentRole = "content"
)

// ErrPrepareAgain is the error when the files aren't there, or aren't those that were promised last. The type has to
// prepare the message again.
var ErrPrepareAgain = errors.New("the message's files aren't as promised")

// InvalidError is the error for an envelope that core can never store. Trying again won't help.
type InvalidError struct {
	Path string // of what is wrong, as in a contract.Error
}

func (e *InvalidError) Error() string { return "the envelope can't be stored: " + e.Path }

// Committed is where a message is.
type Committed struct {
	MessageID string
	ThreadID  string
	Version   string // of its content, as the request made it. Only for a message that a person wrote here
}

// Commit stores a message of the type that registered with this manifest, in the thread and the place that the rules
// decide. A variable that the manifest hasn't is left out. The envelope must have come through contract.ParseEnvelope. A
// delivery that core has seen changes nothing. Another delivery of a message that is there adds its addresses. The listeners
// hear of the message's thread if anything changed.
//
// Whatever goes wrong, it can be called again. An error other than ErrNoAccount, ErrPrepareAgain and an InvalidError may
// come after the message was stored.
func (i *Intake) Commit(ctx context.Context, listeners commit.Listeners, of contract.Manifest, e contract.Envelope) (Committed, error) {
	message := MessageID(i.account, of.Type, e.DedupeKey)
	e.Variables = known(ctx, of, message, e.Variables)
	if err := storable(e); err != nil {
		return Committed{}, err
	}
	d := delivery{
		Intake: i, kind: of.Type, audience: of.Audience, message: message, envelope: e, gave: map[string]rows.Item{},
	}
	// Before the message, as a commit removes this when it adds that. The other way round, neither might be there.
	var err error
	if d.promised, err = i.promised(ctx, d.message); err != nil {
		return Committed{}, err
	}
	stored, err := i.stored(ctx, d.message)
	if err != nil {
		return Committed{}, err
	}
	switch {
	case stored == nil:
		if err := d.checkFiles(ctx); err != nil {
			return Committed{}, err
		}
	case seen(stored, e.DeliveryID):
		return Committed{MessageID: d.message, ThreadID: text(stored[threadID])}, nil
	default:
		d.promised, d.files = nil, nil
	}
	// Before the transaction, so that no message can be there that couldn't be stored again after a restore.
	if err := d.keepEnvelope(ctx); err != nil {
		return Committed{}, err
	}
	// After the envelope, as whoever removes these rows finds them by the addresses in it. And before the transaction, so
	// that no message is there without them.
	if stored == nil {
		if err := byaddress.Add(ctx, i.dynamo, i.table, i.account, d.message, d.kept, e, d.vectors); err != nil {
			return Committed{}, err
		}
	}
	committed := Committed{MessageID: d.message}
	err = commit.New(i.dynamo, i.table, i.account, listeners).Do(ctx, func(ctx context.Context, tx *commit.Tx) error {
		var err error
		committed.ThreadID, err = d.decide(ctx, tx)
		return err
	})
	if err != nil {
		return Committed{}, err
	}
	if d.added { // whoever handles the event of it logs the same two IDs
		slog.InfoContext(ctx, "stored a message", "message", d.message, "correlation_id", e.DeliveryID)
	}
	return committed, nil
}

// storable finds what the contract allows and core's rows can't hold.
func storable(e contract.Envelope) error {
	if e.SortAt.UnixMilli() < 0 {
		return &InvalidError{Path: "/sortAt"}
	}
	for _, value := range e.Variables {
		// DynamoDB's numbers go from 1e-130 to just under 1e126.
		if n, ok := value.(float64); ok && n != 0 && (math.Abs(n) < 1e-130 || math.Abs(n) > 1e125) {
			return &InvalidError{Path: "/variables"}
		}
	}
	return nil
}

// delivery is one delivery of a message.
type delivery struct {
	*Intake
	kind     string
	audience contract.Audience // the type's
	message  string
	envelope contract.Envelope
	promised rows.Item            // the row of what was promised. It is nil if the message is there already
	files    []File               // what that row says
	content  contract.Content     // its content.json, if the message isn't there yet
	vectors  int64                // how many it will have in the search index, if the message isn't there yet
	kept     string               // the name of the stored envelope, without its folder
	gave     map[string]rows.Item // what is kept of each module that ran for it, or nil if that failed
	added    bool                 // whether the last attempt added the message, and not only a delivery of it
	saved    *saved               // for a message that a person wrote here, and nil for one from a type
}

// promised reads which files were promised for a message, or gives nil.
func (i *Intake) promised(ctx context.Context, message string) (rows.Item, error) {
	reply, err := i.dynamo.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &i.table, Key: rows.PrepKey(i.account, message), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, fmt.Errorf("read which files were promised: %w", err)
	}
	return reply.Item, nil
}

// checkFiles makes sure that every file of a new message is there, and that content.json is what it should be.
func (d *delivery) checkFiles(ctx context.Context) error {
	if d.promised[rows.Rev] == nil { // there is no row, or it is from before rows had one
		return ErrPrepareAgain
	}
	d.files = promisedFiles(d.promised)
	content, ok := match(d.envelope, d.files)
	if !ok {
		return ErrPrepareAgain
	}
	there := map[string]int64{}
	pages := s3.NewListObjectsV2Paginator(d.reader, &s3.ListObjectsV2Input{
		Bucket: &d.bucket, Prefix: aws.String(files.OfMessage(d.account, d.message)),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return files.Error("list a message's files", err)
		}
		for _, object := range page.Contents {
			there[aws.ToString(object.Key)] = aws.ToInt64(object.Size)
		}
	}
	for _, f := range d.files {
		if size, ok := there[files.Name(d.account, d.message, f.ID, f.SHA256)]; !ok || size != f.Size {
			return ErrPrepareAgain
		}
	}
	return d.checkContent(ctx, content)
}

// match finds content.json among the promised files. It isn't ok unless the envelope has exactly those files.
func match(e contract.Envelope, promised []File) (content File, ok bool) {
	if len(promised) != len(e.Files)+1 {
		return File{}, false
	}
	byID := make(map[string]File, len(promised))
	for _, f := range promised {
		byID[f.ID] = f
	}
	for _, f := range e.Files {
		if byID[f.ID].Role != string(f.Role) {
			return File{}, false
		}
	}
	content = byID[e.Content.File]
	return content, content.Role == contentRole && content.SHA256 == e.Content.SHA256
}

func (d *delivery) checkContent(ctx context.Context, f File) error {
	invalid := &InvalidError{Path: "/content"}
	if f.Size > files.MaxZipped {
		return invalid
	}
	content, err := files.ReadContent(ctx, d.reader, d.bucket, files.Name(d.account, d.message, f.ID, f.SHA256))
	if errors.Is(err, files.ErrNotContent) {
		return invalid
	}
	if err != nil {
		return err
	}
	if d.content, err = contract.ParseContent(content); err != nil {
		return invalid
	}
	d.vectors = int64(len(chunks.Of(d.envelope, d.content)))
	return nil
}

// keptEnvelope is the file with the envelope. With the message's other files, it is all that is needed to store the
// message again.
type keptEnvelope struct {
	Version  int               `json:"version"`
	Type     string            `json:"type"`
	Envelope contract.Envelope `json:"envelope"`
	Files    []keptFile        `json:"files,omitempty"` // only for a message's first delivery

	// Only for a message that a person wrote here. Such a file says what was really stored, so it is written after the
	// commit, and has the thread too.
	Thread       string `json:"thread,omitempty"`
	WantedThread string `json:"wantedThread,omitempty"`
	WrittenBy    string `json:"writtenBy,omitempty"` // the ID of the user
	Save         int64  `json:"save,omitempty"`      // counted from 1. Of several files, the one with the most is the message as it is

	EditedAt time.Time `json:"editedAt,omitzero"`
	EditedBy string    `json:"editedBy,omitempty"` // the ID of the user who changed it last
}

type keptFile struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"mediaType"`
	Charset   string `json:"charset,omitempty"`
}

// keepEnvelope stores the envelope as a file of the message. A retry has the same name, and finds it there.
func (d *delivery) keepEnvelope(ctx context.Context) error {
	data, err := d.keep("")
	if err != nil {
		return err
	}
	return d.addFile(ctx, files.OfMessage(d.account, d.message)+d.kept, "application/json", data)
}

// keep gives what is in the file with the envelope, and notes its name. The thread is only for a message that a person wrote
// here.
func (d *delivery) keep(thread string) ([]byte, error) {
	kept := keptEnvelope{Version: envelopeVersion, Type: d.kind, Envelope: d.envelope}
	for _, f := range d.files {
		kept.Files = append(kept.Files, keptFile(f))
	}
	if d.saved != nil {
		kept.Thread, kept.WantedThread, kept.WrittenBy, kept.Save = thread, d.saved.WantedThread, d.saved.User, d.saved.save
		kept.EditedAt, kept.EditedBy = d.saved.edited, d.saved.editor
	}
	data, err := json.Marshal(kept, json.Deterministic(true))
	if err != nil {
		return nil, errors.New("write the envelope as JSON") // the cause could have a value in it
	}
	hash := sha256.Sum256(data)
	d.kept = envelopeFile + hex.EncodeToString(hash[:])
	return data, nil
}

// addFile stores a file whose name has the hash of what is in it. If it is there already, that is a success.
func (i *Intake) addFile(ctx context.Context, name, mediaType string, data []byte) error {
	hash := sha256.Sum256(data)
	for try := 1; ; try++ {
		_, err := i.adder.PutObject(ctx, &s3.PutObjectInput{
			Bucket: &i.bucket, Key: &name, Body: bytes.NewReader(data), ContentType: &mediaType, IfNoneMatch: aws.String("*"),
			ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(hash[:])),
		})
		if err == nil || files.Code(err) == "PreconditionFailed" { // it is there already
			return nil
		}
		// S3 says this while another upload of the same name is under way, which may yet fail.
		if files.Code(err) != "ConditionalRequestConflict" || try == putTries {
			return files.Error("store a file", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(putWait):
		}
	}
}

// decide is one attempt at the transaction. It gives the message's thread.
func (d *delivery) decide(ctx context.Context, tx *commit.Tx) (string, error) {
	d.added = false
	var promised rows.Item
	if d.promised != nil { // before the message, as in Commit
		var err error
		if promised, err = get(ctx, tx, rows.PrepKey(d.account, d.message)); err != nil {
			return "", err
		}
	}
	message, err := get(ctx, tx, rows.MessageKey(d.account, d.message))
	if err != nil {
		return "", err
	}
	if message != nil {
		return d.addDelivery(ctx, tx, message)
	}
	// Another prepare may have promised other files since they were checked.
	if promised == nil || !reflect.DeepEqual(promised["files"], d.promised["files"]) {
		return "", ErrPrepareAgain
	}
	return d.addMessage(ctx, tx)
}

func (d *delivery) addMessage(ctx context.Context, tx *commit.Tx) (string, error) {
	finder := threading.New(d.dynamo, d.table, d.account, tx, threading.Message{ID: d.message, Type: d.kind, Envelope: d.envelope})
	p, err := d.placed(ctx, tx, finder)
	if err != nil {
		return "", err
	}
	thread := p.thread
	before, err := get(ctx, tx, rows.ThreadKey(d.account, thread))
	if err != nil {
		return "", err
	}
	isNew := thread == p.fresh
	if isNew != (before == nil) {
		return "", errors.New("a new thread's ID is taken, or an old one's isn't there")
	}
	if d.saved != nil { // the name of its envelope depends on the thread
		if d.saved.file, err = d.keep(thread); err != nil {
			return "", err
		}
	}
	message, err := d.messageRow(thread)
	if err != nil {
		return "", err
	}
	message[threadBy] = rows.Text(p.threadBy)
	if p.senderKind != "" {
		message["senderKind"] = rows.Text(string(p.senderKind))
	}
	if p.about != nil {
		message["about"] = aboutValue(*p.about)
	}
	if results := p.results(); results != nil {
		message[keptResults] = listOf(results)
	}
	if p.found != nil && p.found.Other != "" && thread == p.found.Thread {
		message[alsoIn] = rows.Text(p.found.Other)
	}
	after := maps.Clone(before)
	if isNew {
		after = rows.ThreadKey(d.account, thread)
		after["seen"] = &types.AttributeValueMemberBOOL{Value: true}
	}
	if p.place != lists.Place(before) {
		message[placeBy] = rows.Text(p.placeBy)
	}
	after = p.moved(after)
	if after, err = p.withLabels(ctx, after); err != nil {
		return "", err
	}
	number := lists.Arrived(before)
	member := rows.MessageInThread(d.account, thread, d.message, d.envelope.SortAt)
	if d.envelope.Direction == contract.DirectionIn {
		if unseen.IsOld(before) {
			if err := unseen.Settle(ctx, tx, d.account, before); err != nil {
				return "", err
			}
		}
		number++
		message[arrived], member[arrived] = rows.Number(number), rows.Number(number)
	}
	message[vectors] = rows.Number(d.vectors)
	tx.Put(message)
	d.sentBy(after, message)
	d.addTo(after, tx.Rev(), number, p.seen)
	if after, err = p.afterMove(ctx, before, after); err != nil {
		return "", err
	}
	// No key leads to a message that starts a thread in spam, or it could catch the answers to a real one.
	if !isNew || lists.Place(after) != labels.Spam {
		if err := finder.Point(ctx, thread); err != nil {
			return "", err
		}
	}
	tx.Put(after)
	if err := lists.Update(tx, d.account, thread, before, after); err != nil {
		return "", err
	}
	tx.PutUnread(member) // it is as the message's row says
	if d.promised != nil {
		prep := rows.PrepKey(d.account, d.message)
		tx.Delete(text(prep[rows.PK]), text(prep[rows.SK]))
	}
	// With the message, and so before the vectors are there: a search misses some if this is too low, but not if it is too high.
	day := rows.VectorsKey(d.account, d.envelope.SortAt)
	tx.Add(text(day[rows.PK]), text(day[rows.SK]), map[string]int64{vectors: d.vectors})
	d.log(tx, thread, &types.AttributeValueMemberM{Value: rows.Item{
		"name": rows.Text("message.stored"), "type": rows.Text(d.kind),
		"messageId": rows.Text(d.message), "threadId": rows.Text(thread),
	}})
	d.added = true
	return thread, nil
}

// afterMove gives the thread's row as the rules for a thread that moved leave it, if the message moved it or started it.
func (p *placing) afterMove(ctx context.Context, before, after rows.Item) (_ rows.Item, err error) {
	if lists.Place(before) == lists.Place(after) {
		return after, nil
	}
	if p.own == nil { // for one of the account's own
		if p.own, err = ownrules.Running(ctx, p.tx, p.dynamo, p.table, p.account); err != nil {
			return nil, err
		}
	}
	return Moved{Account: p.account, Thread: p.thread, Before: before, After: after, Looked: p.looked, At: p.now()}.Run(ctx, p.tx, p.own)
}

// addDelivery notes another delivery of a message that is there. It changes nothing if core has seen the delivery.
func (d *delivery) addDelivery(ctx context.Context, tx *commit.Tx, message rows.Item) (string, error) {
	id := text(message[threadID])
	if seen(message, d.envelope.DeliveryID) {
		return id, nil
	}
	// What a client has of the thread is out of date, so the thread's row needs a new rev too.
	thread, err := get(ctx, tx, rows.ThreadKey(d.account, id))
	if err != nil || thread == nil {
		return "", errOr(err, "a message's thread isn't there")
	}
	deliveries := append(list(message[deliveryIDs]), rows.Text(d.envelope.DeliveryID))
	message[deliveryIDs] = listOf(deliveries[max(0, len(deliveries)-maxDeliveries):])
	setDeliveredTo(message, append(list(message[deliveredTo]), texts(d.envelope.DeliveredTo)...))
	tx.Put(message)
	tx.Put(thread)
	// Its place in each list is the same, but they have its rev.
	if err := lists.Update(tx, d.account, id, thread, thread); err != nil {
		return "", err
	}
	d.log(tx, id)
	return id, nil
}

// log has IDs only, as it goes to others. The delivery's ID is one, as the contract with types asks.
func (d *delivery) log(tx *commit.Tx, thread string, events ...types.AttributeValue) {
	who := "type#" + d.kind
	if d.saved != nil {
		who = "user#" + cmp.Or(d.saved.editor, d.saved.User)
	}
	tx.Log(rows.Item{
		"at": rows.Number(d.now().UnixMilli()), "who": rows.Text(who),
		"messages": listOf([]types.AttributeValue{rows.Text(d.message)}),
		"threads":  listOf([]types.AttributeValue{rows.Text(thread)}),
		"events":   listOf(events), "correlationId": rows.Text(d.envelope.DeliveryID),
	})
}

func get(ctx context.Context, tx *commit.Tx, key rows.Item) (rows.Item, error) {
	return tx.Get(ctx, text(key[rows.PK]), text(key[rows.SK]))
}

// errOr is err, or an error that says this if there is none.
func errOr(err error, otherwise string) error {
	if err != nil {
		return err
	}
	return errors.New(otherwise)
}

// seen says whether core has had this delivery of the message.
func seen(message rows.Item, id string) bool {
	return slices.ContainsFunc(list(message[deliveryIDs]), func(v types.AttributeValue) bool { return text(v) == id })
}

// promisedFiles reads what prepRow wrote.
func promisedFiles(prep rows.Item) []File {
	var files []File
	for _, value := range list(prep["files"]) {
		f, ok := value.(*types.AttributeValueMemberM)
		if !ok {
			continue // the envelope's files don't match then
		}
		size, _ := f.Value["size"].(*types.AttributeValueMemberN)
		hash, _ := f.Value["hash"].(*types.AttributeValueMemberB)
		if size == nil || hash == nil {
			continue
		}
		n, err := strconv.ParseInt(size.Value, 10, 64)
		if err != nil {
			continue
		}
		files = append(files, File{
			ID: text(f.Value["id"]), Role: text(f.Value["role"]), Size: n, SHA256: hex.EncodeToString(hash.Value),
			MediaType: text(f.Value["mediaType"]), Charset: text(f.Value["charset"]),
		})
	}
	return files
}
