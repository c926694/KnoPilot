package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
)

type Scope struct{ TenantID, UserID, SessionID string }
type Manager struct {
	baseDir string
	repo    *repository.SandboxRepository
}

func NewManager(baseDir string, repo *repository.SandboxRepository) *Manager {
	if baseDir == "" {
		baseDir = ".scratch/sandboxes"
	}
	return &Manager{baseDir: baseDir, repo: repo}
}

type ExecResult struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
}

type FileEntry struct {
	Path    string    `json:"path"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}
type FileWriteResult struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}
type FileEditResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
}

// sessionDir 禁止租户和会话目录使用符号链接，重置时只删除指定会话。
func (m *Manager) sessionDir(ctx context.Context, s Scope) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := filepath.Abs(m.baseDir)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	for _, id := range []string{s.TenantID, s.SessionID} {
		if !filepath.IsLocal(id) || id == "." || filepath.Base(id) != id {
			return "", errEscape
		}
		dir = filepath.Join(dir, id)
		if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errEscape
		}
	}
	return dir, nil
}

func (m *Manager) Reset(ctx context.Context, s Scope) error {
	dir, err := m.sessionDir(ctx, s)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}
func (m *Manager) ListExecutions(ctx context.Context, s Scope, limit int) ([]model.SandboxExecution, error) {
	if m.repo == nil {
		return nil, errors.New("未配置沙箱审计仓库")
	}
	return m.repo.ListBySession(ctx, s.TenantID, s.SessionID, limit)
}

// audit 使用独立期限，确保请求取消后仍能记录执行结果。
func (m *Manager) audit(ctx context.Context, s Scope, start time.Time, e model.SandboxExecution, opErr error) error {
	if m.repo == nil {
		return opErr
	}
	e.ID = uuid.NewString()
	e.TenantID = s.TenantID
	e.UserID = s.UserID
	e.SessionID = s.SessionID
	e.DurationMS = time.Since(start).Milliseconds()
	if e.Status == "" {
		e.Status = status(opErr, e.ExitCode)
	}
	if opErr != nil {
		e.ErrorMessage = opErr.Error()
	}
	for _, p := range []*string{&e.Command, &e.WorkDir, &e.TargetPath, &e.StdoutPreview, &e.StderrPreview, &e.ErrorMessage} {
		*p = strings.ToValidUTF8(strings.ReplaceAll(*p, "\x00", `\0`), "�")
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := m.repo.Create(auditCtx, e); err != nil {
		return fmt.Errorf("保存沙箱审计记录：%w", errors.Join(err, opErr))
	}
	return opErr
}
func status(err error, exit int) string {
	switch {
	case errors.Is(err, ErrBlocked):
		return "blocked"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case err != nil || exit != 0:
		return "error"
	default:
		return "ok"
	}
}

// preview 持续消费管道，只保存开头和结尾，防止输出量决定内存占用。
type preview struct {
	limit     int
	data      []byte
	truncated bool
}

func (p *preview) Write(b []byte) (int, error) {
	n := len(b)
	p.data = append(p.data, b...)
	if len(p.data) > p.limit {
		p.truncated = true
		half := p.limit / 2
		copy(p.data[half:], p.data[len(p.data)-half:])
		p.data = p.data[:p.limit]
	}
	return n, nil
}
func (p *preview) String() string {
	if !p.truncated {
		return string(p.data)
	}
	const marker = "\n...\n"
	half := p.limit / 2
	return string(p.data[:half]) + marker + string(p.data[half+len(marker):])
}

// Shell 的当前目录不能限制系统调用，执行时由系统限制可访问的文件和网络。
const profile = `(version 1)(deny default)
(allow process-exec process-fork sysctl-read file-read-metadata)
(allow file-read* (literal "/") (subpath "/usr/lib") (subpath "/usr/bin") (subpath "/System/Library") (subpath "/bin"))
(allow file-read* file-write* (literal "/dev/null") (subpath (param "ROOT")))`

func shell(ctx context.Context, root, dir, command string) *exec.Cmd {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		cmd = exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-D", "ROOT="+root, "-p", profile, "/bin/sh", "-c", command)
	case os.Getenv("SANDBOX_CONTAINER_MODE") == "1":
		// 已处于容器隔离环境时，结合最小安全环境变量、命令黑名单与独立进程组执行。
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", command)
	default:
		cmd = exec.CommandContext(ctx, "/usr/bin/bwrap", "--unshare-all", "--die-with-parent", "--ro-bind", "/usr", "/usr", "--ro-bind", "/bin", "/bin", "--ro-bind", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64", "--dev", "/dev", "--bind", root, root, "--chdir", dir, "/bin/sh", "-c", command)
	}
	cmd.Dir = dir
	cmd.Env = SafeEnv(root)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}

func (m *Manager) Exec(ctx context.Context, s Scope, command, workDir string, timeout time.Duration) (result ExecResult, err error) {
	start := time.Now()
	result.ExitCode = -1
	if workDir == "" {
		workDir = "."
	}
	defer func() {
		result.DurationMS = time.Since(start).Milliseconds()
		result.Status = status(err, result.ExitCode)
		err = m.audit(ctx, s, start, model.SandboxExecution{ToolName: "shell_exec", Command: command, WorkDir: workDir, ExitCode: result.ExitCode, StdoutPreview: result.Stdout, StderrPreview: result.Stderr, Status: result.Status}, err)
	}()
	if err = ValidateCommand(command); err != nil {
		return result, err
	}
	root, err := m.sessionDir(ctx, s)
	if err != nil {
		return result, err
	}
	dir, err := ResolvePath(root, workDir)
	if err != nil {
		return result, err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, min(timeout, 120*time.Second))
	defer cancel()
	cmd := shell(runCtx, root, dir, command)
	stdout, stderr := &preview{limit: 16 << 10}, &preview{limit: 8 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	result.Stdout = stdout.String()
	result.Stderr = stderr.String()
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if runCtx.Err() != nil {
		return result, runCtx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return result, nil
	}
	return result, err
}

// filePath 将已检查的路径交给 os.Root，文件操作期间仍限制符号链接的目标。
func (m *Manager) filePath(ctx context.Context, s Scope, path string) (*os.Root, string, error) {
	dir, err := m.sessionDir(ctx, s)
	if err != nil {
		return nil, "", err
	}
	full, err := ResolvePath(dir, path)
	if err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(dir, full)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(dir)
	return root, rel, err
}
func (m *Manager) ListFiles(ctx context.Context, s Scope, path string) ([]FileEntry, error) {
	root, rel, err := m.filePath(ctx, s, path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	result := make([]FileEntry, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		result = append(result, FileEntry{Path: filepath.Join(path, entry.Name()), IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime()})
	}
	return result, nil
}

const maxRead = 256 << 10
const maxWrite = 1 << 20

var ErrTooLarge = errors.New("文件内容超过大小限制")

func (m *Manager) ReadFile(ctx context.Context, s Scope, path string) (string, error) {
	root, rel, err := m.filePath(ctx, s, path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w：只允许读取普通文件", ErrBlocked)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRead+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxRead {
		return "", ErrTooLarge
	}
	return string(data), nil
}
func (m *Manager) WriteFile(ctx context.Context, s Scope, path, content string, appendMode bool) (result FileWriteResult, err error) {
	start := time.Now()
	defer func() {
		err = m.audit(ctx, s, start, model.SandboxExecution{ToolName: "sandbox_write", TargetPath: path, WorkDir: "."}, err)
	}()
	return m.write(ctx, s, path, content, appendMode)
}

// write 由写入和编辑共用，审计归属调用工具。
func (m *Manager) write(ctx context.Context, s Scope, path, content string, appendMode bool) (FileWriteResult, error) {
	result := FileWriteResult{Path: path}
	if len(content) > maxWrite {
		return result, ErrTooLarge
	}
	root, rel, err := m.filePath(ctx, s, path)
	if err != nil {
		return result, err
	}
	defer root.Close()
	if err = root.MkdirAll(filepath.Dir(rel), 0700); err != nil {
		return result, err
	}
	mode := os.O_TRUNC
	if appendMode {
		mode = os.O_APPEND
	}
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|mode|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return result, err
	}
	result.Bytes, err = f.WriteString(content)
	return result, errors.Join(err, f.Close())
}
func (m *Manager) EditFile(ctx context.Context, s Scope, path, oldText, newText string) (result FileEditResult, err error) {
	start := time.Now()
	defer func() {
		err = m.audit(ctx, s, start, model.SandboxExecution{ToolName: "sandbox_edit", TargetPath: path, WorkDir: "."}, err)
	}()
	text, err := m.ReadFile(ctx, s, path)
	if err != nil {
		return result, err
	}
	if oldText == "" || strings.Index(text, oldText) < 0 || strings.Index(text, oldText) != strings.LastIndex(text, oldText) {
		return result, errors.New("old_text 必须在文件中恰好出现一次")
	}
	_, err = m.write(ctx, s, path, strings.Replace(text, oldText, newText, 1), false)
	if err != nil {
		return result, err
	}
	return FileEditResult{Path: path, Replacements: 1}, nil
}
func (m *Manager) DiffFile(ctx context.Context, s Scope, path, proposed string) (string, error) {
	if len(proposed) > maxWrite {
		return "", ErrTooLarge
	}
	current, err := m.ReadFile(ctx, s, path)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(m.baseDir, ".diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for name, text := range map[string]string{"current": current, "proposed": proposed} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			return "", err
		}
	}
	cmd := exec.CommandContext(ctx, "diff", "-u", "-L", "a/"+path, "-L", "b/"+path, "current", "proposed")
	cmd.Dir = dir
	cmd.Env = SafeEnv(dir)
	output, err := cmd.Output()
	var exit *exec.ExitError
	// diff 使用退出码 1 表示文件存在差异。
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return string(output), nil
	}
	return string(output), err
}
