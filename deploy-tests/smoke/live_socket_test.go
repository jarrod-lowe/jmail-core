package smoke_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jarrod-lowe/jmail-core/rdk-managed/deploytest"
)

// answerTime is for one answer of AWS's. The check of who may listen can start cold first.
const answerTime = 15 * time.Second

// place is where to connect, as getClient gives it.
type place struct {
	URL  string `json:"url"`
	Host string `json:"host"`
}

// socket is a connection to the live updates, as a client has it. Nothing that it reports has the token in it.
type socket struct {
	t      *testing.T
	proof  map[string]string // the token, as each message that needs it has it
	conn   *websocket.Conn
	came   chan frame // what AWS sends, and closed when the connection ends
	asked  int
	events []string // that came while we waited for something else
}

// frame is what AWS sends, of any type.
type frame struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	Event  json.RawMessage `json:"event"` // one text, or a list of them
	Errors []struct {
		Type string `json:"errorType"`
	} `json:"errors"`
}

// tokenOf is a login's access token. rdk keeps it to itself, and sends it only to the API of a definition. So this has it
// sent to a server of our own, on this computer.
func tokenOf(t *testing.T, login deploytest.Login) string {
	t.Helper()
	token := ""
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		token, _ = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	}))
	defer server.Close()
	const variable = "JMAIL_TOKEN_CATCHER"
	t.Setenv(variable, server.URL)
	deploytest.NewClient(t, variable).LoggedInAs(login).Send(deploytest.Request{Call: "the token", Method: http.MethodGet, Path: "/", Login: true})
	if token == "" {
		t.Fatal("the test login has no token")
	}
	return token
}

// open connects, and closes the connection when the test ends.
func open(t *testing.T, to place, token string) *socket {
	t.Helper()
	proof := map[string]string{"host": to.Host, "Authorization": token}
	header, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), answerTime)
	defer cancel()
	conn, reply, err := websocket.Dial(ctx, to.URL, &websocket.DialOptions{
		Subprotocols: []string{"aws-appsync-event-ws", "header-" + base64.RawURLEncoding.EncodeToString(header)},
	})
	if err != nil {
		status := 0
		if reply != nil {
			status = reply.StatusCode
		}
		t.Fatalf("the live updates don't let a login connect: the status is %d", status)
	}
	s := &socket{t: t, proof: proof, conn: conn, came: make(chan frame, 100)}
	t.Cleanup(func() { _ = conn.CloseNow() })
	go s.read(t.Context())
	s.say(map[string]any{"type": "connection_init"})
	if got := s.next(""); got.Type != "connection_ack" {
		t.Fatalf("the live updates answer a new connection with %s", shown(got.Type))
	}
	return s
}

func (s *socket) read(ctx context.Context) {
	defer close(s.came)
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			return
		}
		var got frame
		if json.Unmarshal(data, &got) != nil {
			got = frame{Type: "unreadable"}
		}
		select {
		case s.came <- got:
		case <-ctx.Done():
			return
		}
	}
}

func (s *socket) say(message map[string]any) {
	s.t.Helper()
	data, err := json.Marshal(message)
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(s.t.Context(), answerTime)
	defer cancel()
	if s.conn.Write(ctx, websocket.MessageText, data) != nil {
		s.t.Fatal("the connection to the live updates has ended")
	}
}

// next is AWS's answer to the request with this ID. It keeps the events that come before it.
func (s *socket) next(id string) frame {
	s.t.Helper()
	late := time.After(answerTime)
	for {
		select {
		case got, open := <-s.came:
			switch {
			case !open:
				s.t.Fatal("the live updates have ended the connection")
			case got.Type == "data":
				s.keep(got)
			case got.Type != "ka" && got.ID == id:
				return got
			}
		case <-late:
			s.t.Fatal("the live updates don't answer")
		}
	}
}

func (s *socket) keep(got frame) {
	var one string
	var several []string
	switch {
	case json.Unmarshal(got.Event, &one) == nil:
		s.events = append(s.events, one)
	case json.Unmarshal(got.Event, &several) == nil:
		s.events = append(s.events, several...)
	default:
		s.t.Error("an event is no text")
	}
}

var errRefused = errors.New("refused")

// ask makes a request about a channel, and gives errRefused if AWS says no.
func (s *socket) ask(kind, channel string, more map[string]any) error {
	s.t.Helper()
	s.asked++
	id := strconv.Itoa(s.asked)
	message := map[string]any{"type": kind, "id": id, "channel": channel, "authorization": s.proof}
	for name, value := range more {
		message[name] = value
	}
	s.say(message)
	switch got := s.next(id); got.Type {
	case kind + "_success":
		return nil
	case kind + "_error":
		for _, e := range got.Errors {
			s.t.Logf("%s: %s", kind, shown(e.Type))
		}
		return errRefused
	default:
		s.t.Fatalf("the live updates answer %s with %s", kind, shown(got.Type))
		return nil
	}
}

func (s *socket) listen(channel string) error {
	s.t.Helper()
	return s.ask("subscribe", channel, nil)
}

func (s *socket) publish(channel string) error {
	s.t.Helper()
	return s.ask("publish", channel, map[string]any{"events": []string{`{"threads":[]}`}})
}

// hears waits a little for a message with this thread in it, or if that is empty, for one that names no thread. Each message
// may have the IDs of threads, and nothing else.
func (s *socket) hears(thread string, wait time.Duration) bool {
	s.t.Helper()
	late := time.After(wait)
	for {
		for _, event := range s.events {
			var got map[string][]string
			if json.Unmarshal([]byte(event), &got) != nil || len(got) != 1 || got["threads"] == nil {
				s.t.Fatal("a message has something else than the IDs of threads")
			}
			if thread == "" && len(got["threads"]) == 0 || thread != "" && slices.Contains(got["threads"], thread) {
				s.events = nil
				return true
			}
		}
		s.events = nil
		select {
		case got, open := <-s.came:
			if !open {
				s.t.Fatal("the live updates have ended the connection")
			}
			if got.Type == "data" {
				s.keep(got)
			}
		case <-late:
			return false
		}
	}
}

var aName = regexp.MustCompile(`^[A-Za-z_:]{1,60}$`)

// shown is a name that AWS gave, if it looks like one, as anyone can read the pipeline's log.
func shown(name string) string {
	if aName.MatchString(name) {
		return name
	}
	return "something else"
}
