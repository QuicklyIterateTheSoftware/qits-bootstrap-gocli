package graph

import "testing"

// require blocks, single requires, indirect, and the two kinds of replace.

func goPinNamed(t *testing.T, pins []ParsedPin, name string) ParsedPin {
	t.Helper()
	for _, pin := range pins {
		if pin.Name == name {
			return pin
		}
	}
	t.Fatalf("no pin %s in %+v", name, pins)
	return ParsedPin{}
}

// The real access-client go.mod: two require blocks, the second all indirect.
func TestGoModReadsTheRealAccessClient(t *testing.T) {
	goMod := javalibEstate(t, "qits-network-access-service", "access-client/go.mod")

	pins := ParseGoMod("access-client/go.mod", goMod)

	if len(pins) != 8 {
		t.Fatalf("got %d pins", len(pins))
	}
	if module, ok := GoModModule(goMod); !ok || module != "qits.wohlben.eu/access-client" {
		t.Errorf("module %q %v", module, ok)
	}
	direct := goPinNamed(t, pins, "golang.zx2c4.com/wireguard")
	if direct.Ecosystem != Go || direct.ManifestPath != "access-client/go.mod" ||
		direct.Version != "v0.0.0-20250521234502-f333402bd9cb" || direct.Location != GoRequire ||
		!direct.Plausible() || direct.ReactorOwn {
		t.Errorf("got %+v", direct)
	}
	if got := goPinNamed(t, pins, "github.com/google/btree").Location; got != GoIndirect {
		t.Errorf("btree at %s", got)
	}
	indirect := 0
	for _, pin := range pins {
		if pin.Location == GoIndirect {
			indirect++
		}
	}
	if indirect != 4 {
		t.Errorf("%d indirect", indirect)
	}
}

// The real edge-init go.mod: one single-line require.
func TestGoModReadsTheRealEdgeInit(t *testing.T) {
	goMod := javalibEstate(t, "qits-edge-service", "docker/edge-init/go.mod")

	pins := ParseGoMod("docker/edge-init/go.mod", goMod)

	if len(pins) != 1 || pins[0].Name != "golang.org/x/sys" || pins[0].Version != "v0.32.0" || pins[0].Location != GoRequire {
		t.Fatalf("got %+v", pins)
	}
	if module, ok := GoModModule(goMod); !ok || module != "qits.wohlben.eu/edge-init" {
		t.Errorf("module %q %v", module, ok)
	}
}

// replace => ./path: built from this repository, so its own, with the version as required.
func TestGoModLocalReplaceIsTheRepositorysOwn(t *testing.T) {
	goMod := `module qits.example/app

require qits.example/lib v0.0.0-00010101000000-000000000000

replace qits.example/lib => ../lib
`
	pin := ParseGoMod("app/go.mod", goMod)[0]

	if pin.Name != "qits.example/lib" || !pin.ReactorOwn || pin.Location != GoRequire {
		t.Fatalf("got %+v", pin)
	}
}

// replace X => Y vN: the build fetches Y at vN, so that is the pin.
func TestGoModVersionedReplaceChangesThePin(t *testing.T) {
	goMod := "module m\nrequire (\n\tgolang.org/x/net v0.39.0\n\tgolang.org/x/sys v0.32.0 // indirect\n)\n" +
		"replace (\n\tgolang.org/x/net => github.com/fork/net v0.40.1\n\tgolang.org/x/sys v0.1.0 => golang.org/x/sys v0.2.0\n)\n"

	pins := ParseGoMod("go.mod", goMod)

	if len(pins) != 2 {
		t.Fatalf("got %+v", pins)
	}
	moved := pins[0]
	if moved.Name != "github.com/fork/net" || moved.Version != "v0.40.1" || moved.Location != GoReplace || moved.ReactorOwn {
		t.Errorf("got %+v", moved)
	}
	// A replace that names a version applies only to that version.
	if pins[1].Name != "golang.org/x/sys" || pins[1].Version != "v0.32.0" || pins[1].Location != GoIndirect {
		t.Errorf("got %+v", pins[1])
	}
}

// Quotes, comments and directives that are not pins.
func TestGoModSkipsWhatIsNotAPin(t *testing.T) {
	goMod := "// a header comment\nmodule \"qits.example/quoted\" // Deprecated: use another\ngo 1.25\n" +
		"toolchain go1.25.1\nexclude a.b/c v1.0.0\nretract (\n\tv1.0.0 // broken\n)\n" +
		"tool golang.org/x/tools/cmd/stringer\nrequire \"a.b/c\" v1.2.3 // a remark, not indirect\n" +
		"replace d.e/f => ./f\nthis is not a directive at all\n"

	pins := ParseGoMod("go.mod", goMod)

	if len(pins) != 1 || pins[0].Name != "a.b/c" || pins[0].Location != GoRequire {
		t.Fatalf("got %+v", pins)
	}
	if module, ok := GoModModule(goMod); !ok || module != "qits.example/quoted" {
		t.Errorf("module %q %v", module, ok)
	}
}

// Nothing to read is no pins, never a failure. Java's null is Go's empty string here.
func TestGoModEmptyYieldsNothing(t *testing.T) {
	if pins := ParseGoMod("go.mod", ""); len(pins) != 0 {
		t.Errorf("got %+v", pins)
	}
	if module, ok := GoModModule("go 1.25\n"); ok {
		t.Errorf("module %q", module)
	}
}
