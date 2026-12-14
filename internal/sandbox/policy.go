package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var ErrBlocked = errors.New("沙箱策略拒绝操作")
var errEscape = fmt.Errorf("%w：路径越出会话目录", ErrBlocked)

// ResolvePath 逐级检查已有目录，尚未创建的部分只能包含普通路径名称。
func ResolvePath(sessionRoot, relPath string) (string, error) {
	if relPath == "" {
		relPath = "."
	}
	if !filepath.IsLocal(relPath) || strings.Contains("/"+relPath+"/", "/../") || strings.ContainsRune(relPath, 0) {
		return "", errEscape
	}
	root, err := filepath.EvalSymlinks(sessionRoot)
	if err != nil {
		return "", err
	}
	path := root
	parts := strings.Split(filepath.Clean(relPath), "/")
	for i, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return filepath.Join(path, filepath.Join(parts[i+1:]...)), nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return "", errEscape
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) {
			return "", errEscape
		}
	}
	return path, nil
}

var blockedCommands = []struct {
	pattern *regexp.Regexp
	reason  string
}{
	{regexp.MustCompile(`\brm\s+(?:-\S+\s+)*(?:-[a-zA-Z]*[rR][a-zA-Z]*|--recursive)\s+(?:[^;&|\n]*\s+)?/+(?:\.*/*\**)*(?:[\s;&|)]|$)`), "禁止递归删除根目录"},
	{regexp.MustCompile(`:\s*\(\s*\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;?\s*:`), "禁止递归创建进程"},
	{regexp.MustCompile(`\bmkfs\b`), "禁止格式化文件系统"},
	{regexp.MustCompile(`\bdd\s+[^;|&\n]*\bof\s*=\s*/dev/`), "禁止写入设备"},
	{regexp.MustCompile(`\b(shutdown|reboot|halt|poweroff)\b`), "禁止关闭或重启系统"},
	{regexp.MustCompile(`\bnohup\b|(?:^|[^&<>])&(?:\s|$)`), "禁止后台运行命令"},
}

func ValidateCommand(cmd string) error {
	if strings.TrimSpace(cmd) == "" {
		return fmt.Errorf("%w：命令不能为空", ErrBlocked)
	}
	if len(cmd) > 8192 {
		return fmt.Errorf("%w：命令超过 8192 字节", ErrBlocked)
	}
	if strings.ContainsRune(cmd, 0) {
		return fmt.Errorf("%w：命令包含空字符", ErrBlocked)
	}
	normalized := strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(cmd)
	for _, rule := range blockedCommands {
		if rule.pattern.MatchString(normalized) {
			return fmt.Errorf("%w：%s", ErrBlocked, rule.reason)
		}
	}
	return nil
}

func SafeEnv(sessionRoot string) []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=" + sessionRoot, "LANG=C.UTF-8", "LC_ALL=C.UTF-8", "TERM=dumb"}
}
