// Package dynamotest stands in for DynamoDB in tests.
package dynamotest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// Request is what the code sent: the name of the operation, such as GetItem, and its input as JSON.
type Request struct {
	Operation string
	Body      map[string]any
}

// Lost is the status that breaks the connection instead of answering.
const Lost = 0

// Answer gives the status and the body of an answer.
type Answer func(Request) (status int, body string)

// Denied is AWS's answer to what the credentials don't allow.
func Denied() (int, string) {
	return http.StatusBadRequest, `{"__type":"com.amazon.coral.service#AccessDeniedException","Message":"not authorized"}`
}

// Server is a stand-in for DynamoDB.
type Server struct {
	config aws.Config
	answer Answer
	mu     sync.Mutex
	got    []Request
}

// New starts a stand-in that answers with answer.
func New(t testing.TB, answer Answer) *Server {
	t.Helper()
	s := &Server{answer: answer}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.config = aws.Config{
		Region:       "ap-southeast-2",
		BaseEndpoint: &server.URL,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
		}),
		RetryMaxAttempts: 1,
	}
	return s
}

// ServeHTTP answers one request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	request := Request{Operation: strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "DynamoDB_20120810.")}
	if err := json.NewDecoder(r.Body).Decode(&request.Body); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.got = append(s.got, request)
	s.mu.Unlock()
	status, body := s.answer(request)
	if status == Lost {
		panic(http.ErrAbortHandler)
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, body)
}

// Config is for a client of the stand-in.
func (s *Server) Config() aws.Config { return s.config }

// Requests are those that arrived so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.got...)
}
