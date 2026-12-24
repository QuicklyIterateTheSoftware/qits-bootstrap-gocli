// Package contracts holds the bootstrap's consumer pacts (qits-1149, ported in qits-4295): every
// REST call it makes to a qits service, through its real internal/api client code, against the
// providers' golden masters. Everything is in the tests:
//
//   - TestOwnPacts: one row per (trigger, call), each run against a pact mock server of its own;
//     the pacts are written to pacts/ (rewritten with QITS_GOLDEN_UPDATE=true).
//   - TestEveryCallHasAPact: the platform's guard (no net/http call site without a row) and
//     TestEveryClientMethodHasARow: every exported method of every client in internal/api,
//     invoked against a recording server, sends only requests some row is (Java:
//     BootstrapCallGuardTest).
//
// The bootstrap serves no HTTP, so it has no golden masters and verifies no pacts. pact-go needs
// cgo and libpact_ffi; only this test package imports it, never the binary.
package contracts
