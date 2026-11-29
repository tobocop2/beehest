// Package jiratest holds a fake Jira Cloud site for tests, as net/http/httptest holds a fake server.
// The fake checks every request it gets and every answer it gives against a pruned copy of the OpenAPI document that Atlassian publishes for Jira Cloud (testdata/jira-oas-subset.json).
// A request or an answer that the document does not allow is a violation, and the test that started the server fails with it.
package jiratest

import (
	"bytes"
	_ "embed" // the subset of the published document is part of the fake
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
)

// The account and the token that the fake accepts.
const (
	Email = "ci@acme.example"
	Token = "tok-0123456789abcdef"
	// Caller is the account id of the token, as GET /myself reports it.
	Caller = "acct-caller"
)

//go:embed testdata/jira-oas-subset.json
var subset []byte

// Fault is an answer that the fake gives to every call before it consults the document: a status that the document does not describe, such as 429 or 500.
type Fault struct {
	Status int
	Header http.Header
	Body   string
}

// Logged is one call that the fake received.
type Logged struct {
	Method        string
	Path          string
	Query         string
	Body          string
	Authorization string
}

// Server is a fake Jira Cloud site. Its fields are set before the first call.
type Server struct {
	*httptest.Server

	// Project is the key of the project that the site holds.
	Project string
	// PageSize caps the rows of one page of a search and of a list of comments. Zero means no cap beyond the size that the call asks for.
	PageSize int
	// Close, Reopen and Also name the transitions: Close ends an open issue, Reopen opens a done one, and Also adds transitions that an open issue offers and that do nothing.
	Close  string
	Reopen string
	Also   []string
	// Fault, when set, answers every call.
	Fault *Fault
	// Lag, when set, makes the search skip each issue that a call files from then on, unless the search lists the id of the issue in reconcileIssues. It models the lag of the search index.
	Lag bool

	router     routers.Router
	mu         sync.Mutex
	issues     map[string]*Issue
	calls      []Logged
	jqls       []string
	violations []string
	overrides  map[string]http.HandlerFunc
}

// NewServer starts a fake site that holds the project and no issue. The test fails when the fake meets a violation that the test did not take with Violations.
func NewServer(tb testing.TB, project string) *Server {
	tb.Helper()

	return start(tb, project, subset)
}

// start runs the fake on the document. The test stops when the document cannot be read.
func start(tb testing.TB, project string, document []byte) *Server {
	tb.Helper()

	fake := &Server{Project: project, Close: "Done", Reopen: "Reopen", issues: map[string]*Issue{}, overrides: map[string]http.HandlerFunc{}}
	if err := fake.loadRouter(document); err != nil {
		tb.Fatalf("jiratest: %v", err)

		return nil
	}

	fake.Server = httptest.NewServer(http.HandlerFunc(fake.serve))

	tb.Cleanup(func() {
		fake.Server.Close()

		for _, violation := range fake.Violations() {
			tb.Errorf("jiratest: %s", violation)
		}
	})

	return fake
}

// loadRouter reads the document and builds the router of its operations.
func (s *Server) loadRouter(data []byte) error {
	doc, err := openapi3.NewLoader().LoadFromData(data)
	if err == nil {
		s.router, err = legacy.NewRouter(doc, openapi3.DisableExamplesValidation(), openapi3.DisableSchemaDefaultsValidation())
	}

	if err != nil {
		return fmt.Errorf("read the document: %w", err)
	}

	return nil
}

// Violations returns the requests and the answers that the document does not allow, and forgets them.
func (s *Server) Violations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	found := s.violations
	s.violations = nil

	return found
}

// Calls returns the calls that the fake received, oldest first.
func (s *Server) Calls() []Logged {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.calls)
}

// JQLs returns the text of each search that the fake received, oldest first.
func (s *Server) JQLs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.jqls)
}

// Override replaces the handler of a route, written as the pattern of the fake, such as "GET /rest/api/2/myself" or "GET /rest/api/2/issue/{key}". The answer of the handler is still checked against the document.
func (s *Server) Override(route string, handler http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.overrides[route] = handler
}

// serve checks a call against the document, runs it, and checks the answer.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.violate("the body of %s %s cannot be read: %v", r.Method, r.URL.Path, err)
		Reply(w, http.StatusBadRequest, failure("the body cannot be read"))

		return
	}

	s.log(r, body)

	r.Body = io.NopCloser(bytes.NewReader(body))

	if input, allowed := s.vet(w, r); allowed {
		s.answer(w, r, bytes.NewReader(body), input)
	}
}

// refused answers a call that the fake does not check against the document: the fault of the test, and a call of another account. It reports whether it answered.
func (s *Server) refused(w http.ResponseWriter, r *http.Request) bool {
	if fault := s.fault(); fault != nil {
		copyHeader(w, fault.Header)
		w.WriteHeader(fault.Status)
		fmt.Fprint(w, fault.Body)

		return true
	}

	if r.Header.Get("Authorization") != basic() {
		Reply(w, http.StatusUnauthorized, failure("The credentials are not valid."))

		return true
	}

	return false
}

// vet checks a call against the document. A call that it does not allow is a violation and gets an answer, and vet reports false.
func (s *Server) vet(w http.ResponseWriter, r *http.Request) (*openapi3filter.RequestValidationInput, bool) {
	if s.refused(w, r) {
		return nil, false
	}

	route, params, err := s.router.FindRoute(r)
	if err != nil {
		s.reject(w, r, http.StatusNotFound, "no such route", "no operation of the document matches", err)

		return nil, false
	}

	input := &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route}
	if err := openapi3filter.ValidateRequest(r.Context(), input); err != nil {
		s.reject(w, r, http.StatusBadRequest, "the request breaks the document", "the request breaks the document:", err)

		return nil, false
	}

	return input, true
}

// reject records a violation of the document and answers the call with the status and the text.
func (s *Server) reject(w http.ResponseWriter, r *http.Request, status int, answer, violation string, err error) {
	s.violate("%s %s %s: %v", violation, r.Method, r.URL.Path, err)
	Reply(w, status, failure(answer))
}

// answer runs the handler of the route and sends its answer when the document allows it.
func (s *Server) answer(w http.ResponseWriter, r *http.Request, body io.Reader, input *openapi3filter.RequestValidationInput) {
	r.Body = io.NopCloser(body)

	recorder := httptest.NewRecorder()
	s.routes().ServeHTTP(recorder, r)

	check := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: input, Status: recorder.Code, Header: recorder.Header(),
		Body: io.NopCloser(bytes.NewReader(checked(recorder))), Options: &openapi3filter.Options{IncludeResponseStatus: true},
	}
	if err := openapi3filter.ValidateResponse(r.Context(), check); err != nil {
		s.violate("the answer %d to %s %s breaks the document: %v", recorder.Code, r.Method, r.URL.Path, err)
		Reply(w, http.StatusInternalServerError, failure("the answer breaks the document"))

		return
	}

	copyHeader(w, recorder.Header())
	w.WriteHeader(recorder.Code)
	fmt.Fprint(w, recorder.Body.String())
}

// checked returns the body that the check reads. The document lists a JSON body for the empty answer 204, and the check cannot read an empty text as JSON, so it reads an empty object. The answer that the fake sends stays empty.
func checked(recorder *httptest.ResponseRecorder) []byte {
	if recorder.Code == http.StatusNoContent {
		return []byte("{}")
	}

	return recorder.Body.Bytes()
}

func (s *Server) fault() *Fault {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.Fault
}

func (s *Server) log(r *http.Request, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls = append(s.calls, Logged{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body), Authorization: r.Header.Get("Authorization")})
}

func (s *Server) violate(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.violations = append(s.violations, fmt.Sprintf(format, args...))
}

func copyHeader(w http.ResponseWriter, header http.Header) {
	for name, values := range header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
}

// basic is the Authorization header that the fake accepts.
func basic() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(Email+":"+Token))
}

// Reply writes a JSON answer.
func Reply[T any](w http.ResponseWriter, status int, body T) {
	raw, err := json.Marshal(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprint(w, string(raw))
}

// errorCollection is the body of a failed call.
type errorCollection struct {
	ErrorMessages []string `json:"errorMessages"`
}

func failure(message string) errorCollection {
	return errorCollection{ErrorMessages: []string{message}}
}

// sortedKeys returns the keys of the issues in key order, which is the order that a search by key gives.
func (s *Server) sortedKeys() []string {
	keys := make([]string, 0, len(s.issues))
	for key := range s.issues {
		keys = append(keys, key)
	}

	sort.Slice(keys, func(i, j int) bool {
		return len(keys[i]) < len(keys[j]) || (len(keys[i]) == len(keys[j]) && keys[i] < keys[j])
	})

	return keys
}

// route is a pattern of the standard router and its handler.
type route struct {
	pattern string
	handler http.HandlerFunc
}

// dispatch makes the handler of a route: the override of the test when there is one, and else the handler of the fake, which runs with the lock held.
func (s *Server) dispatch(one route) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		replaced := s.overrides[one.pattern]
		s.mu.Unlock()

		if replaced != nil {
			replaced(w, r)

			return
		}

		s.mu.Lock()
		defer s.mu.Unlock()

		one.handler(w, r)
	}
}

// routes returns the router of the fake. An override replaces the handler of a pattern.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()

	for _, one := range s.table() {
		mux.HandleFunc(one.pattern, s.dispatch(one))
	}

	return mux
}

// table lists the routes of the fake. Each handler runs with the lock held.
func (s *Server) table() []route {
	return []route{
		{"GET /rest/api/2/myself", s.myself},
		{"GET /rest/api/2/issue/{key}", s.onIssue(s.getIssue)},
		{"PUT /rest/api/2/issue/{key}", s.onIssue(s.putIssue)},
		{"POST /rest/api/2/issue", s.postIssue},
		{"GET /rest/api/2/issue/{key}/comment", s.onIssue(s.getComments)},
		{"POST /rest/api/2/issue/{key}/comment", s.onIssue(s.postComment)},
		{"GET /rest/api/2/issue/{key}/transitions", s.onIssue(s.getTransitions)},
		{"POST /rest/api/2/issue/{key}/transitions", s.onIssue(s.postTransition)},
		{"POST /rest/api/2/search/jql", s.search},
	}
}

// refuse is the answer of a handler that cannot serve the call.
func refuse(w http.ResponseWriter, status int, message string) {
	Reply(w, status, failure(message))
}
