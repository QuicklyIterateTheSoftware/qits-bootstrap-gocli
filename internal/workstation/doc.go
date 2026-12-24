// Package workstation is what `qits-bootstrap login` and `qits-bootstrap git-credential` need on a
// person's own machine: the PKCE pair, the one-use loopback callback the idp redirects to, the git
// origin a credential is bound to, and the operating system's credential store the refresh token
// lives in. Java: eu.wohlben.qits.cli.bootstrap.workstation (its TokenClient is api.TokenClient).
package workstation
