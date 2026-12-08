package utiles

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var backupFilenamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func BackupDir() string {
	backupDir := os.Getenv("BACKUP_DIR")
	if backupDir == "" {
		backupDir = "/data/backups"
	}
	return backupDir
}

func ResolveBackupPath(filename string, allowedExts ...string) (string, error) {
	name := strings.TrimSpace(filename)
	if name == "" {
		return "", fmt.Errorf("非法文件名")
	}
	if name != filepath.Base(name) {
		return "", fmt.Errorf("非法文件名")
	}
	if strings.ContainsAny(name, `/\`) || !backupFilenamePattern.MatchString(name) {
		return "", fmt.Errorf("非法文件名")
	}

	if len(allowedExts) > 0 {
		ext := strings.ToLower(filepath.Ext(name))
		allowed := false
		for _, candidate := range allowedExts {
			if ext == strings.ToLower(candidate) {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", fmt.Errorf("非法文件名")
		}
	}

	base := filepath.Clean(BackupDir())
	fullPath := filepath.Clean(filepath.Join(base, name))
	basePrefix := base + string(os.PathSeparator)
	if fullPath != base && !strings.HasPrefix(fullPath, basePrefix) {
		return "", fmt.Errorf("非法文件名")
	}

	return fullPath, nil
}

// ResolveBackupDir 校验目录形态备份的目录名，返回其绝对路径。
// 目录名同样受 ^[A-Za-z0-9._-]+$ 白名单限制，挡住路径穿越。
func ResolveBackupDir(dirname string) (string, error) {
	name := strings.TrimSpace(dirname)
	if name == "" {
		return "", fmt.Errorf("非法目录名")
	}
	if name != filepath.Base(name) {
		return "", fmt.Errorf("非法目录名")
	}
	if strings.ContainsAny(name, `/\`) || !backupFilenamePattern.MatchString(name) {
		return "", fmt.Errorf("非法目录名")
	}

	base := filepath.Clean(BackupDir())
	fullPath := filepath.Clean(filepath.Join(base, name))
	basePrefix := base + string(os.PathSeparator)
	if !strings.HasPrefix(fullPath, basePrefix) {
		return "", fmt.Errorf("非法目录名")
	}
	// 必须是已存在的目录
	info, err := os.Stat(fullPath)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("备份目录不存在")
	}

	return fullPath, nil
}
