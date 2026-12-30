package httpapi

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-lambda-go/events"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// maxBody is the largest body that is read, in bytes. Lambda takes no larger request.
const maxBody = 6 << 20

// Parameter is a value of the path, the query or a header.
type Parameter struct {
	Name  string
	In    string // path, query or header
	Field string // of the request's struct in Go, and of the schema of the request
}

// Body is what a call takes as its body. The schema of the request says whether it has to
// be there, and what it is; its field there is Body.
type Body struct {
	ContentType string // without its parameters
	Bytes       bool   // the method gets the body as it came
	Required    bool   // of Bytes, which the schema does not have
	MaxBytes    int    // if it is lower than Lambda's own limit; else 0
}

// Input is a request whose caller has been checked. The rest of it has been too, but for a
// route's Raw.
type Input struct {
	Event  events.APIGatewayV2HTTPRequest // as it came
	Caller Caller                         // of a call with the check IAM
	Login  Login                          // of a call with the check Token
	Limits any                            // what the Limiter returned; nil without one
	Method string
	Bytes  []byte // the body, if it is not JSON; nil if there is none

	values any // the fields of the request's struct
}

// Decode fills in the request's struct, from the same values that were checked. What it
// returns is a mistake in rdk, and the error's own text could have a value in it.
func (in *Input) Decode(request any) error {
	b, err := json.Marshal(in.values)
	if err == nil {
		err = json.Unmarshal(b, request)
	}
	if err != nil {
		return errors.New("rdk: a checked request does not fit its Go type")
	}
	return nil
}

// refusedError is a request that is not what the document says.
type refusedError struct {
	detail string
	fields []FieldDetail
}

func (e *refusedError) Error() string { return e.detail }

// read puts a request together as one object, with a field for each parameter and one for
// the body, and checks it against the schema that the call has for that.
func (d *Dispatcher) read(route Route, in *Input) error {
	request := in.Event
	schema := d.schemas[route.Request]
	if schema == nil {
		return errors.New("rdk: the request has no schema")
	}
	query, err := queryOf(request)
	if err != nil {
		return err
	}
	values, places := map[string]any{}, map[string]FieldDetail{"Body": {In: "body"}}
	var wrong []FieldDetail
	for _, p := range route.Parameters {
		place := FieldDetail{In: p.In, Name: p.Name}
		places[p.Field] = place
		of, _ := inner(schema.Properties[p.Field])
		texts, there := textsOf(p, isType(of, "array"), query, request)
		switch {
		case !there:
		case !utf8.ValidString(strings.Join(texts, "")):
			place.Detail = "must be text in UTF-8"
			wrong = append(wrong, place)
		case isType(of, "array"):
			list := make([]any, len(texts))
			item, _ := inner(of.Items2020)
			for i, text := range texts {
				list[i] = fromText(item, text)
			}
			values[p.Field] = list
		case len(texts) > 1:
			place.Detail = "must be there once"
			wrong = append(wrong, place)
		default:
			values[p.Field] = fromText(of, texts[0])
		}
	}
	if len(wrong) > 0 {
		return &refusedError{"Some values cannot be read.", wrong}
	}
	if route.Body != nil {
		if err := readBody(in, values, route.Body, request); err != nil {
			return err
		}
	}
	round(schema, values)
	if err := schema.Validate(values); err != nil {
		return &refusedError{"Some values are not what the API's document says.", explain(schema, err, places)}
	}
	fitted, few := fitAndCount(schema, values)
	if few {
		if err := schema.Validate(fitted); err != nil {
			return &refusedError{"Some values are not what the API's document says.", explain(schema, err, places)}
		}
	}
	in.values = fitted
	return nil
}

// queryOf reads the query as it was sent, by name. API Gateway also gives the query as a
// map, but there the values of a repeated name are joined with commas. The map is only for
// a request that a test made, without the other.
func queryOf(request events.APIGatewayV2HTTPRequest) (url.Values, error) {
	if request.RawQueryString == "" {
		out := url.Values{}
		for name, value := range request.QueryStringParameters {
			out.Set(name, value)
		}
		return out, nil
	}
	// It also refuses a semicolon, which some take for an &.
	out, err := url.ParseQuery(request.RawQueryString)
	if err != nil {
		return nil, &refusedError{detail: "The query is not valid: escape its values, as in a URL."}
	}
	return out, nil
}

// textsOf finds the values of a parameter, as text.
func textsOf(p Parameter, list bool, query url.Values, request events.APIGatewayV2HTTPRequest) ([]string, bool) {
	switch p.In {
	case "path":
		value, ok := request.PathParameters[p.Name]
		return []string{value}, ok
	case "query":
		texts, ok := query[p.Name]
		if list && ok && request.RawQueryString == "" {
			texts = strings.Split(texts[0], ",") // as API Gateway joined them
		}
		return texts, ok
	default:
		// API Gateway makes the names small, and a test may not.
		for name, value := range request.Headers {
			if !strings.EqualFold(name, p.Name) {
				continue
			}
			if !list {
				return []string{value}, true
			}
			texts := strings.Split(value, ",")
			for i := range texts {
				texts[i] = strings.TrimSpace(texts[i])
			}
			return texts, true
		}
		return nil, false
	}
}

// fromText is a parameter's text as the type that its schema has. What is no number or
// boolean stays text, so that the check refuses it.
func fromText(s *jsonschema.Schema, text string) any {
	if isType(s, "string") {
		return text
	}
	if value, why := parseJSON([]byte(text)); why == "" && fmt.Sprint(value) == text {
		return value
	}
	return text
}

func readBody(in *Input, values map[string]any, body *Body, request events.APIGatewayV2HTTPRequest) error {
	limit := cmp.Or(body.MaxBytes, maxBody)
	if len(request.Body) > base64.StdEncoding.EncodedLen(limit) {
		return &refusedError{detail: "The body is too large."}
	}
	raw := []byte(request.Body)
	if request.IsBase64Encoded {
		var err error
		if raw, err = base64.StdEncoding.DecodeString(request.Body); err != nil {
			return &refusedError{detail: "The body cannot be read."}
		}
	}
	if len(raw) > limit {
		return &refusedError{detail: "The body is too large."}
	}
	if len(raw) == 0 {
		if body.Bytes && body.Required {
			return &refusedError{detail: "The body is missing."}
		}
		return nil
	}
	var sent string
	for name, value := range request.Headers {
		if strings.EqualFold(name, "content-type") {
			sent = value
		}
	}
	kind, params, err := mime.ParseMediaType(sent)
	if charset := params["charset"]; err != nil || kind != body.ContentType || charset != "" && !strings.EqualFold(charset, "utf-8") {
		return &refusedError{detail: "The header Content-Type must be " + body.ContentType + "."}
	}
	if body.Bytes {
		in.Bytes = raw
		return nil
	}
	value, why := parseJSON(raw)
	if why != "" {
		return &refusedError{detail: "The body " + why + "."}
	}
	values["Body"] = value
	return nil
}
