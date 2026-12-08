//go:build linux || darwin || freebsd || netbsd || openbsd

package utiles

import (
	"syscall"
)

// statfsAvailable 获取目录所在文件系统的可用空间（Unix 实现）
func statfsAvailable(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
