package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The host's `docker login`, for the payload's own docker (qits-4849). Docker Hub limits anonymous
// pulls, and a login raises the limit. But a pull is authorised by the docker CLIENT, and the
// client of the seed builds is the one inside the payload container, whose home is empty. So the
// launcher mounts the host's file read-only and the payload takes the logins out of it.
//
// Only its auths: a credsStore names a helper program the image does not hold, and docker fails
// every pull over a helper it cannot start. The file is copied rather than mounted in place,
// because docker keeps state of its own beside it.

// DockerLoginMounted is where the payload finds the host's file.
const DockerLoginMounted = "/run/qits/docker-config.json"

// DockerLoginFile is the host's file: where docker itself looks for it, when it is there; "" when
// it is not. Java: DockerLogin.file.
func DockerLoginFile(environment map[string]string) string {
	directory := environment["DOCKER_CONFIG"]
	home := environment["HOME"]
	var file string
	switch {
	case strings.TrimSpace(directory) != "":
		file = filepath.Join(directory, "config.json")
	case strings.TrimSpace(home) != "":
		file = filepath.Join(home, ".docker", "config.json")
	default:
		return ""
	}
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return file
	}
	return abs
}

// AdoptDockerLogin is in the payload: the mounted logins become this container's own, when there
// are any. Java: DockerLogin.adopt(String).
func AdoptDockerLogin(home string) error {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	return adoptDockerLogin(DockerLoginMounted, filepath.Join(home, ".docker", "config.json"))
}

func adoptDockerLogin(mounted, own string) error {
	data, err := os.ReadFile(mounted)
	if err != nil {
		// Not readable is not there: there is nothing to adopt.
		return nil
	}
	if _, err := os.Lstat(own); err == nil || !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(data, &document); err != nil {
		return err
	}
	auths := bytesTrim(document["auths"])
	// Jackson's path("auths").isEmpty(): absent, null, an empty object — or not a container at all.
	var entries map[string]json.RawMessage
	if len(auths) == 0 || json.Unmarshal(auths, &entries) != nil || len(entries) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(own, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	compact, err := compactJSON(auths)
	if err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.WriteString(`{"auths":` + compact + `}`); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func bytesTrim(raw json.RawMessage) []byte {
	text := strings.TrimSpace(string(raw))
	if text == "null" {
		return nil
	}
	return []byte(text)
}

// compactJSON is Jackson's JsonNode.toString: the value without the whitespace it was written
// with, keys in their written order.
func compactJSON(raw []byte) (string, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "", err
	}
	return out.String(), nil
}
