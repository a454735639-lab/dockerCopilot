//go:build windows

package utiles

import "errors"

// statfsAvailable Windows 下不支持 syscall.Statfs，返回错误使磁盘预检被跳过。
func statfsAvailable(dir string) (int64, error) {
	return 0, errors.New("statfs not supported on windows")
}
