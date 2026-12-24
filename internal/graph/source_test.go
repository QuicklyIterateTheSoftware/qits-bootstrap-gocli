package graph

import (
	"os"
	"path/filepath"
	"testing"
)

// testSource is an in-memory ProjectSource: repositories in insertion order (the Java tests'
// Source).
type testSource struct {
	order       []string
	consumes    map[string][]Pin
	produces    map[string][]Coordinate
	deployments map[string]Deployment
}

func newSource() *testSource {
	return &testSource{consumes: map[string][]Pin{}, produces: map[string][]Coordinate{},
		deployments: map[string]Deployment{}}
}

func (s *testSource) repo(name string) *testSource {
	if _, ok := s.consumes[name]; !ok {
		s.order = append(s.order, name)
		s.consumes[name] = []Pin{}
	}
	return s
}

func (s *testSource) produce(name string, ecosystem Ecosystem, coordinate string) *testSource {
	s.repo(name)
	c := Coordinate{ecosystem, coordinate}
	for _, known := range s.produces[name] {
		if known == c {
			return s
		}
	}
	s.produces[name] = append(s.produces[name], c)
	return s
}

func (s *testSource) consume(name string, ecosystem Ecosystem, coordinate string) *testSource {
	s.repo(name)
	s.consumes[name] = append(s.consumes[name], Pin{Coordinate{ecosystem, coordinate}, "1", "pom.xml", "property"})
	return s
}

func (s *testSource) deploys(name, application string, resources ...string) *testSource {
	s.repo(name)
	s.deployments[name] = Deployment{Application: application, Resources: resources}
	return s
}

// edge is a shorthand: downstream pins a maven coordinate upstream produces.
func (s *testSource) edge(upstream, downstream string) *testSource {
	coordinate := "eu.wohlben.qits:" + upstream
	return s.produce(upstream, Maven, coordinate).consume(downstream, Maven, coordinate)
}

func (s *testSource) graph(t *testing.T) *ProjectGraph {
	t.Helper()
	g, err := Of(s, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (s *testSource) Repositories() []string                  { return append([]string(nil), s.order...) }
func (s *testSource) Consumes(repository string) []Pin        { return s.consumes[repository] }
func (s *testSource) Produces(repository string) []Coordinate { return s.produces[repository] }
func (s *testSource) Deployment(repository string) (Deployment, bool) {
	d, ok := s.deployments[repository]
	return d, ok
}

// javalibEstate is a verbatim copy of a real file under testdata/estate (the Java tests' Estate).
func javalibEstate(t *testing.T, repository, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "estate", repository, name))
	if err != nil {
		t.Fatalf("no test resource %s/%s: %v", repository, name, err)
	}
	return string(content)
}
