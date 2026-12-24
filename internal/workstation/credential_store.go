package workstation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
)

// Credential is the one secret-record kept in the operating system's credential store. Java:
// workstation.WorkstationCredential; the type is api's, which refreshes it.
type Credential = api.WorkstationCredential

// CredentialStore stores refresh tokens outside qits' files and Git's plaintext credential files.
// Java: workstation.CredentialStore. Find answers false when there is none.
type CredentialStore interface {
	Find(ctx context.Context, gitOrigin string) (Credential, bool, error)
	Save(ctx context.Context, credential Credential) error
	Remove(ctx context.Context, gitOrigin string) error
}

// secretToolService is the qits-service attribute every record carries.
const secretToolService = "qits-git-workstation"

// SecretToolCredentialStore is Linux Secret Service storage through libsecret's secret-tool. The
// token is sent on stdin, never in an argument, environment variable, qits config file, or Git
// credential file. Java: workstation.SecretToolCredentialStore.
type SecretToolCredentialStore struct {
	// Bin is the secret-tool executable; "" is secret-tool on PATH. A test names its own.
	Bin string
}

// credentialJSON is the record as Jackson wrote the Java record: its components, in order.
type credentialJSON struct {
	IdpURL       string `json:"idpUrl"`
	Audience     string `json:"audience"`
	GitOrigin    string `json:"gitOrigin"`
	RefreshToken string `json:"refreshToken"`
}

func (s SecretToolCredentialStore) bin() string {
	if s.Bin == "" {
		return "secret-tool"
	}
	return s.Bin
}

// Find looks the origin's record up. Exit 1 or an empty answer is no record.
func (s SecretToolCredentialStore) Find(ctx context.Context, gitOrigin string) (Credential, bool, error) {
	cmd := exec.CommandContext(ctx, s.bin(), "lookup", "qits-service", secretToolService,
		"git-origin", gitOrigin)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return Credential{}, false, errUnavailable
	}
	err := cmd.Wait()
	value := strings.TrimSpace(out.String())
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return Credential{}, false, err
		}
		exit = exitErr.ExitCode()
	}
	if exit == 1 || value == "" {
		return Credential{}, false, nil
	}
	if exit != 0 {
		return Credential{}, false, errors.New("could not read the workstation credential from Secret Service")
	}
	var record credentialJSON
	if err := json.Unmarshal([]byte(value), &record); err != nil {
		return Credential{}, false, err
	}
	return Credential(record), true, nil
}

// Save writes the record, the token on secret-tool's stdin.
func (s SecretToolCredentialStore) Save(ctx context.Context, credential Credential) error {
	value, err := json.Marshal(credentialJSON(credential))
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, s.bin(), "store", "--label=qits Git workstation credential",
		"qits-service", secretToolService, "git-origin", credential.GitOrigin)
	cmd.Stdin = bytes.NewReader(value)
	if err := cmd.Start(); err != nil {
		return errUnavailable
	}
	if err := cmd.Wait(); err != nil {
		return errors.New("could not save the workstation credential in Secret Service")
	}
	return nil
}

// Remove clears the origin's record.
func (s SecretToolCredentialStore) Remove(ctx context.Context, gitOrigin string) error {
	cmd := exec.CommandContext(ctx, s.bin(), "clear", "qits-service", secretToolService,
		"git-origin", gitOrigin)
	if err := cmd.Start(); err != nil {
		return errUnavailable
	}
	if err := cmd.Wait(); err != nil {
		return errors.New("could not remove the workstation credential from Secret Service")
	}
	return nil
}

var errUnavailable = errors.New("No secure credential store is available: install libsecret's secret-tool. " +
	"qits deliberately never writes workstation refresh tokens to disk.")
