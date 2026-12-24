//go:build unix

package host

import "syscall"

// usableBytes is java.nio.file.FileStore.getUsableSpace: the blocks available to an unprivileged
// user, not the ones only root may still fill.
func usableBytes(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
