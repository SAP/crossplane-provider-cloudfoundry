// Package cftest provides a fake Cloud Foundry API for exporter tests.
package cftest

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/config"
)

// Server is a fake CF API. Register list responses per path with
// Handle; every request is recorded so tests can check the filters sent.
type Server struct {
	mu       sync.Mutex
	handlers map[string]func(*http.Request) any
	raw      map[string]string
	requests []*http.Request
}

// NewClient starts a fake CF API and returns a client connected to it.
func NewClient(t *testing.T) (*client.Client, *Server) {
	t.Helper()
	s := &Server{
		handlers: map[string]func(*http.Request) any{},
		raw:      map[string]string{},
	}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)

	cfg, err := config.New(srv.URL, config.Token(fakeJWT(), "refresh"))
	if err != nil {
		t.Fatal(err)
	}
	cfClient, err := client.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfClient, s
}

// Handle registers the resources returned for a list endpoint like
// "/v3/organizations". The function receives the request so it can
// respond based on the query filters.
func (s *Server) Handle(path string, resources func(*http.Request) any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[path] = resources
}

// HandleRaw registers a non-list endpoint that returns body as YAML,
// like "/v3/apps/<guid>/manifest".
func (s *Server) HandleRaw(path, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw[path] = body
}

// Requests returns the recorded requests for the given path.
func (s *Server) Requests(path string) []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []*http.Request
	for _, r := range s.requests {
		if r.URL.Path == path {
			result = append(result, r)
		}
	}
	return result
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r)
	handler, ok := s.handlers[r.URL.Path]
	raw, isRaw := s.raw[r.URL.Path]
	s.mu.Unlock()

	if isRaw {
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write([]byte(raw))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/" {
		// API root used by the CF client for service discovery.
		_, _ = w.Write([]byte("{}"))
		return
	}
	if !ok {
		http.Error(w, "unexpected request: "+r.URL.String(), http.StatusNotFound)
		return
	}
	body := handler(r)
	if _, ok := body.(Response); !ok {
		body = Response{Resources: body}
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// Response is a list response of the CF API. Handlers can return it to
// set fields besides the resources, like included users.
type Response struct {
	Pagination struct {
		TotalPages int `json:"total_pages"`
	} `json:"pagination"`
	Resources any `json:"resources"`
	Included  any `json:"included,omitempty"`
}

// HasFilter reports whether a request filters the given query parameter
// by exactly the given comma separated values.
func HasFilter(r *http.Request, key string, values ...string) bool {
	return r.URL.Query().Get(key) == strings.Join(values, ",")
}

// fakeJWT returns an unsigned token with a far-future expiry, enough for the CF client to accept it.
func fakeJWT() string {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := enc.EncodeToString([]byte(`{"exp":4102444800}`))
	return header + "." + payload + ".sig"
}
