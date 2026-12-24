package host

import (
	"os"
	"path/filepath"
	"testing"
)

// The host's docker login on its way to the payload's docker (qits-4849).

// Where docker keeps it, DOCKER_CONFIG before the home, and nothing when there is no login.
func TestTheHostsFileIsTheOneDockerReads(t *testing.T) {
	temp := t.TempDir()
	home := map[string]string{"HOME": temp}
	if got := DockerLoginFile(home); got != "" {
		t.Error(got)
	}
	if got := DockerLoginFile(nil); got != "" {
		t.Error(got)
	}
	file := filepath.Join(temp, ".docker", "config.json")
	mkdirs(t, filepath.Dir(file))
	write(t, file, "{}")
	if got := DockerLoginFile(home); got != file {
		t.Error(got)
	}
	if got := DockerLoginFile(map[string]string{"HOME": temp, "DOCKER_CONFIG": filepath.Join(temp, "other")}); got != "" {
		t.Error(got)
	}
}

// The logins alone: a credential helper of the host is not in the image.
func TestThePayloadTakesTheLoginsAndNoHelper(t *testing.T) {
	temp := t.TempDir()
	own := filepath.Join(temp, "home/.docker/config.json")
	if err := adoptDockerLogin(filepath.Join(temp, "absent"), own); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(own); err == nil {
		t.Error("adopted an absent file")
	}

	mounted := filepath.Join(temp, "mounted.json")
	write(t, mounted, `{"credsStore":"desktop"}`)
	if err := adoptDockerLogin(mounted, own); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(own); err == nil {
		t.Error("adopted a file with no logins")
	}

	write(t, mounted, `{"auths":{"https://index.docker.io/v1/":{"auth":"eA=="}},"credsStore":"desktop"}`)
	if err := adoptDockerLogin(mounted, own); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(own)
	if err != nil || string(data) != `{"auths":{"https://index.docker.io/v1/":{"auth":"eA=="}}}` {
		t.Errorf("%q %v", data, err)
	}
	if info, _ := os.Stat(own); info.Mode().Perm() != 0o600 {
		t.Error(info.Mode())
	}
}
