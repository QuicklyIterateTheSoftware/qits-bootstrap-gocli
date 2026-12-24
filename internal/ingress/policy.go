package ingress

import "strings"

// Target is where a permitted request goes. There is one.
type Target int

const (
	// NoTarget is a refused request's.
	NoTarget Target = iota
	// UI is the progress page.
	UI
)

// Decision is the policy's answer: Status 0 is permitted, to Target at Path.
type Decision struct {
	Status int
	Target Target
	Path   string
}

// Permitted is whether the request may pass.
func (d Decision) Permitted() bool { return d.Status == 0 }

// Policy is the complete public policy of the temporary bootstrap ingress.
//
// It serves the progress page and nothing else: three GET surfaces, without credentials, and no
// catch-all route. A seed build resolves nothing through it — the platform's jars and the musl
// toolchain come out of the qits-maven-seed volume as a named build context — and no phase pushes
// through it. Any new bootstrap surface must be added here explicitly, with a test, instead of
// accidentally becoming a general reverse proxy. Java: BootstrapIngressPolicy.
type Policy struct{}

var uiPaths = map[string]bool{"/": true, "/state.json": true, "/events": true}

// AuthorizeProgress: the public progress surface has no credential and does not use Host as a
// route selector. path is the request's raw path, as it was sent: never decoded.
func (Policy) AuthorizeProgress(method, path string) Decision {
	if method == "" || unsafePath(path) {
		return Decision{Status: 403}
	}
	if strings.EqualFold(method, "CONNECT") {
		return Decision{Status: 405}
	}
	if (Policy{}).AllowedRoute(method, path) {
		return Decision{Target: UI, Path: path}
	}
	return Decision{Status: 403}
}

// AllowedRoute is the route-only check for the clear-text listener: redirect only known
// bootstrap surfaces.
func (Policy) AllowedRoute(method, path string) bool {
	if method == "" || unsafePath(path) {
		return false
	}
	return uiPaths[path] && strings.EqualFold(method, "GET")
}

func unsafePath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.ContainsRune(path, '\\') {
		return true
	}
	lowered := strings.ToLower(path)
	if strings.Contains(lowered, "%2f") || strings.Contains(lowered, "%5c") || strings.Contains(lowered, "%2e") {
		return true
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return true
		}
	}
	return false
}
