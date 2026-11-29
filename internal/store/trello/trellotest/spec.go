package trellotest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The files of the published description, relative to this package.
const (
	SpecFile   = "testdata/swagger.v3.json"
	SourceFile = "testdata/SOURCE"
	schemaRoot = "#/components/schemas/"
	hashPrefix = "sha256: "
)

// Spec is the published OpenAPI description of the Trello API. It checks the names that the store uses: the routes, the query parameters and the fields of the answers.
// It does not check the types of the values and it does not model the behavior of the service.
type Spec struct {
	Paths      map[string]pathItem `json:"paths"`
	Components struct {
		Schemas map[string]schema `json:"schemas"`
	} `json:"components"`
}

type parameter struct {
	Name string `json:"name"`
	In   string `json:"in"`
}

type operation struct {
	Parameters []parameter `json:"parameters"`
}

// pathItem is one route. Its parameters apply to each of its operations.
type pathItem struct {
	Parameters []parameter `json:"parameters"`
	Get        *operation  `json:"get"`
	Put        *operation  `json:"put"`
	Post       *operation  `json:"post"`
	Delete     *operation  `json:"delete"`
}

type schema struct {
	Ref        string            `json:"$ref"`
	Properties map[string]schema `json:"properties"`
	Items      *schema           `json:"items"`
	OneOf      []schema          `json:"oneOf"`
}

// readFile reads one file through the folder that holds it.
func readFile(file string) ([]byte, error) {
	return fs.ReadFile(os.DirFS(filepath.Dir(file)), filepath.Base(file))
}

// LoadSpec reads the description in the file.
func LoadSpec(file string) (*Spec, error) {
	text, err := readFile(file)
	if err != nil {
		return nil, fmt.Errorf("read the description: %w", err)
	}

	var spec Spec
	if err = json.Unmarshal(text, &spec); err != nil {
		return nil, fmt.Errorf("decode the description: %w", err)
	}

	return &spec, nil
}

// Hashes returns the sha256 of the description file and the sha256 that the source file records for it. A source file with no such line records an empty text.
func Hashes(specFile, sourceFile string) (have, recorded string, err error) {
	text, err := readFile(specFile)
	if err != nil {
		return "", "", fmt.Errorf("read the description: %w", err)
	}

	source, err := readFile(sourceFile)
	if err != nil {
		return "", "", fmt.Errorf("read the source of the description: %w", err)
	}

	sum := sha256.Sum256(text)

	for line := range strings.Lines(string(source)) {
		if value, found := strings.CutPrefix(line, hashPrefix); found {
			return hex.EncodeToString(sum[:]), strings.TrimSpace(value), nil
		}
	}

	return hex.EncodeToString(sum[:]), "", nil
}

// CheckRequest says why the description has no such request: no route with the path, no operation with the method, or a query parameter that the operation does not declare.
// A path matches a route when each segment is equal or the route has a name in braces there.
func (s *Spec) CheckRequest(request Request) error {
	template := s.route(request.Path)
	if template == "" {
		return fmt.Errorf("no route of the description matches %s", request.Path)
	}

	item := s.Paths[template]

	one := map[string]*operation{"GET": item.Get, "PUT": item.Put, "POST": item.Post, "DELETE": item.Delete}[request.Method]
	if one == nil {
		return fmt.Errorf("the route %s has no %s operation", template, request.Method)
	}

	return declaredQuery(template, append(item.Parameters, one.Parameters...), request)
}

// route returns the template that matches the path with the most literal segments, so /boards/{id}/cards wins over /boards/{id}/{field}. It returns "" when no template matches.
func (s *Spec) route(path string) string {
	best, most := "", -1

	for template := range s.Paths {
		if literals := strings.Count(template, "/") - strings.Count(template, "{"); matches(template, path) && literals > most {
			best, most = template, literals
		}
	}

	return best
}

func declaredQuery(template string, params []parameter, request Request) error {
	declared := map[string]bool{}

	for _, param := range params {
		if param.In == "query" {
			declared[param.Name] = true
		}
	}

	for name := range request.Query {
		if !declared[name] {
			return fmt.Errorf("%s %s declares no query parameter %q", request.Method, template, name)
		}
	}

	return nil
}

func matches(template, path string) bool {
	want, have := strings.Split(template, "/"), strings.Split(path, "/")

	return len(want) == len(have) && segmentsMatch(want, have)
}

func segmentsMatch(want, have []string) bool {
	for index, segment := range want {
		named := strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}")
		if segment != have[index] && !named {
			return false
		}
	}

	return true
}

// resolve follows a $ref and the options of a oneOf to the schemas that hold properties.
func (s *Spec) resolve(one schema) []schema {
	if name, isRef := strings.CutPrefix(one.Ref, schemaRoot); isRef {
		return s.resolve(s.Components.Schemas[name])
	}

	if len(one.OneOf) == 0 {
		return []schema{one}
	}

	var all []schema
	for _, option := range one.OneOf {
		all = append(all, s.resolve(option)...)
	}

	return all
}

// property returns the schemas of the property name in any of the candidates.
func (s *Spec) property(candidates []schema, name string) []schema {
	var found []schema

	for _, one := range candidates {
		if prop, has := one.Properties[name]; has {
			found = append(found, s.resolve(prop)...)
		}
	}

	return found
}

// element returns the schemas of the items of any of the candidates.
func (s *Spec) element(candidates []schema) []schema {
	var found []schema

	for _, one := range candidates {
		if one.Items != nil {
			found = append(found, s.resolve(*one.Items)...)
		}
	}

	return found
}

// named returns the schema with the name, resolved.
func (s *Spec) named(name string) []schema {
	return s.resolve(schema{Ref: schemaRoot + name})
}

// CheckValue lists each key of a decoded JSON answer that the schema does not have as a property. A list is checked item by item.
func (s *Spec) CheckValue(name string, value any) []string {
	return s.value(name, s.named(name), value)
}

func (s *Spec) value(path string, candidates []schema, got any) []string {
	switch typed := got.(type) {
	case []any:
		return s.list(path, candidates, typed)
	case map[string]any:
		return s.object(path, candidates, typed)
	}

	return nil
}

func (s *Spec) list(path string, candidates []schema, rows []any) []string {
	items := s.element(candidates)
	if len(items) == 0 {
		items = candidates // the answer is a list of the objects that the schema describes
	}

	var problems []string
	for _, one := range rows {
		problems = append(problems, s.value(path, items, one)...)
	}

	return problems
}

func (s *Spec) object(path string, candidates []schema, keys map[string]any) []string {
	var problems []string

	for key, one := range keys {
		next := s.property(candidates, key)
		if len(next) == 0 {
			problems = append(problems, fmt.Sprintf("%s.%s is not in the description", path, key))

			continue
		}

		problems = append(problems, s.value(path+"."+key, next, one)...)
	}

	return problems
}
