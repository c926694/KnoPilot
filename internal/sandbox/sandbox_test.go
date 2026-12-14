package sandbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenpeng/knopilot/internal/agent/tools"
	"github.com/chenpeng/knopilot/internal/sandbox"
)

var scope = sandbox.Scope{TenantID: "tenant", UserID: "user", SessionID: "session"}

func TestPaths(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, path := range []string{"../outside", "a/../../b", outside} {
		if _, err := sandbox.ResolvePath(root, path); !errors.Is(err, sandbox.ErrBlocked) {
			t.Fatal(path, err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"link", "link/new/file"} {
		if _, err := sandbox.ResolvePath(root, path); !errors.Is(err, sandbox.ErrBlocked) {
			t.Fatal(path, err)
		}
	}
	if err := os.Symlink(".", filepath.Join(root, "inside")); err != nil {
		t.Fatal(err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := sandbox.ResolvePath(root, "inside/new/file"); err != nil || p != filepath.Join(resolvedRoot, "new/file") {
		t.Fatal(p, err)
	}
}
func TestPolicy(t *testing.T) {
	for _, cmd := range []string{" ", strings.Repeat("a", 8193), "rm -rf /", "rm -fr /*", "/bin/rm -R -f -- '/'", "rm --recursive --force /", ":(){ :|:& };:", "mkfs.ext4 disk", "dd if=src of=/dev/disk", "shutdown now", "reboot", "halt", "poweroff", "sleep 2 &", "nohup echo"} {
		if !errors.Is(sandbox.ValidateCommand(cmd), sandbox.ErrBlocked) {
			t.Errorf("未拦截 %q", cmd)
		}
	}
	if err := sandbox.ValidateCommand("printf hello && printf error >&2"); err != nil {
		t.Fatal(err)
	}
}
func TestExec(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "private")
	mgr := sandbox.NewManager(t.TempDir(), nil)
	r, err := mgr.Exec(t.Context(), scope, `printf '%s' "${OPENAI_API_KEY-unset}"; printf error >&2; exit 1`, "", 0)
	if err != nil || r.ExitCode != 1 || r.Stdout != "unset" || r.Stderr != "error" {
		t.Fatal(r, err)
	}
	r, err = mgr.Exec(t.Context(), scope, `printf 'start%020000dend' 1; printf 'start%010000dend' 1 >&2`, "", 0)
	if err != nil || len(r.Stdout) != 16384 || len(r.Stderr) != 8192 {
		t.Fatal(len(r.Stdout), len(r.Stderr), err)
	}
	for _, text := range []string{r.Stdout, r.Stderr} {
		if !strings.HasPrefix(text, "start") || !strings.HasSuffix(text, "end") {
			t.Fatal("输出头尾缺失")
		}
	}
	r, err = mgr.Exec(t.Context(), scope, `printf data > ../outside`, "", 0)
	if err != nil || r.ExitCode == 0 {
		t.Fatal(r, err)
	}
}
func TestTimeout(t *testing.T) {
	mgr := sandbox.NewManager(t.TempDir(), nil)
	r, err := mgr.Exec(t.Context(), scope, `/bin/sh -c 'echo ready; sleep 1; echo leaked > marker'; echo done`, "", 300*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || r.Status != "timeout" || r.Stdout != "ready\n" {
		t.Fatal(r, err)
	}
	time.Sleep(time.Second)
	if _, err := mgr.ReadFile(t.Context(), scope, "marker"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
func TestTools(t *testing.T) {
	mgr := sandbox.NewManager(t.TempDir(), nil)
	registry := tools.NewToolRegistry()
	tools.RegisterSandboxTools(registry, mgr, scope.TenantID, scope.UserID, scope.SessionID)
	for _, name := range []string{"shell_exec", "sandbox_ls", "sandbox_write", "sandbox_edit", "sandbox_diff"} {
		tool, err := registry.GetTool(name)
		if err != nil || tool.(tools.ConcurrentTool).ConcurrentSafe() != (name == "sandbox_ls" || name == "sandbox_diff") {
			t.Fatal(name, err)
		}
	}
	run := func(name, args string, success bool) string {
		t.Helper()
		r, err := registry.ExecuteTool(t.Context(), name, json.RawMessage(args))
		if r == nil || r.Success != success || success && err != nil {
			t.Fatal(name, r, err)
		}
		return r.Output
	}
	run("sandbox_write", `{"path":"sub/file","content":"one\none\n"}`, true)
	run("sandbox_write", `{"path":"sub/file","content":"two\n","append":true}`, true)
	run("sandbox_edit", `{"path":"sub/file","old_text":"one","new_text":"x"}`, false)
	run("sandbox_edit", `{"path":"sub/file","old_text":"missing","new_text":"x"}`, false)
	run("sandbox_edit", `{"path":"sub/file","old_text":"two","new_text":"three"}`, true)
	diff := run("sandbox_diff", `{"path":"sub/file","new_content":"one\none\nfour\n"}`, true)
	if !strings.Contains(diff, "-three\n+four") {
		t.Fatal(diff)
	}
	if text, err := mgr.ReadFile(t.Context(), scope, "sub/file"); err != nil || text != "one\none\nthree\n" {
		t.Fatal(text, err)
	}
	run("shell_exec", `{"command":"pwd","timeout_sec":121}`, false)
	if _, err := mgr.WriteFile(t.Context(), scope, "big", strings.Repeat("x", 1<<20+1), false); !errors.Is(err, sandbox.ErrTooLarge) {
		t.Fatal(err)
	}
}
