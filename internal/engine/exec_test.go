package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/warpcode/cloakenv/internal/audit"
	"github.com/warpcode/cloakenv/internal/config"
)

type execHelperConfig struct {
	Mode     string            `json:"mode"`
	ExtraEnv map[string]string `json:"extra_env,omitempty"`
}

func TestMain(m *testing.M) {
	if mode := os.Getenv("GO_WANT_EXEC_HELPER"); mode != "" {
		runExecHelperMode(mode, nil)
		os.Exit(0)
	}
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		exePath = os.Args[0]
	}
	if data, readErr := os.ReadFile(exePath + ".helper.json"); readErr == nil {
		var cfg execHelperConfig
		if jsonErr := json.Unmarshal(data, &cfg); jsonErr == nil && cfg.Mode != "" {
			runExecHelperMode(cfg.Mode, cfg.ExtraEnv)
			os.Exit(0)
		}
		os.Exit(2)
	}
	os.Exit(m.Run())
}

func runExecHelperMode(mode string, extraEnv map[string]string) {
	getEnv := func(k string) string {
		if v, ok := extraEnv[k]; ok {
			return v
		}
		return os.Getenv(k)
	}

	switch mode {
	case "argv-json":
		args := os.Args[1:]
		if args == nil {
			args = []string{}
		}
		b, _ := json.Marshal(args)
		_, _ = os.Stdout.Write(append(b, '\n'))
		os.Exit(0)

	case "raw-stdout":
		_, _ = os.Stdout.WriteString(getEnv("EXEC_HELPER_OUT"))
		os.Exit(0)

	case "template-payload":
		_, _ = os.Stdout.WriteString("{{ .SECRET }}|literal\n")
		os.Exit(0)

	case "fail-with-secret":
		_, _ = os.Stdout.WriteString("SECRET_STDOUT_TOKEN_XYZ\n")
		_, _ = os.Stderr.WriteString("SECRET_STDERR_TOKEN_XYZ\n")
		code, _ := strconv.Atoi(getEnv("EXEC_HELPER_EXIT"))
		if code == 0 {
			code = 1
		}
		os.Exit(code)

	case "env-dump":
		for _, kv := range os.Environ() {
			_, _ = os.Stdout.WriteString(kv + "\n")
		}
		os.Exit(0)

	case "pwd":
		wd, err := os.Getwd()
		if err != nil {
			os.Exit(2)
		}
		_, _ = os.Stdout.WriteString(wd + "\n")
		os.Exit(0)

	case "pg-sleep":
		selfExe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := osexec.Command(selfExe)
		child.Env = append(os.Environ(), "GO_WANT_EXEC_HELPER=sleep")
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_ = child.Wait()
		os.Exit(0)

	case "sleep":
		time.Sleep(10 * time.Second)
		os.Exit(0)

	case "flood":
		chunk := bytes.Repeat([]byte("A"), 4096)
		for {
			if _, err := os.Stdout.Write(chunk); err != nil {
				os.Exit(1)
			}
		}

	case "counter":
		counterFile := getEnv("EXEC_COUNTER_FILE")
		if counterFile != "" {
			data, _ := os.ReadFile(counterFile)
			n, _ := strconv.Atoi(strings.TrimSpace(string(data)))
			_ = os.WriteFile(counterFile, []byte(strconv.Itoa(n+1)), 0o600)
		}
		_, _ = os.Stdout.WriteString("counted-secret-value\n")
		os.Exit(0)
	}
	os.Exit(2)
}

// buildTestHelperWrapper copies the compiled test binary to dir/name (with .exe
// on Windows) alongside a .helper.json config so exec tests run native binaries
// directly without invoking any shell on Unix or Windows.
func buildTestHelperWrapper(t *testing.T, dir, name, mode string, extraEnv map[string]string) string {
	t.Helper()
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}
	binPath := filepath.Join(dir, name)
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	src, err := os.Open(selfExe)
	if err != nil {
		t.Fatalf("failed to open test executable %s: %v", selfExe, err)
	}
	defer func() { _ = src.Close() }()

	dst, err := os.OpenFile(binPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("failed to create helper binary %s: %v", binPath, err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		t.Fatalf("failed to copy helper binary %s: %v", binPath, err)
	}
	if err := dst.Close(); err != nil {
		t.Fatalf("failed to close helper binary %s: %v", binPath, err)
	}

	cfgData, err := json.Marshal(execHelperConfig{Mode: mode, ExtraEnv: extraEnv})
	if err != nil {
		t.Fatalf("failed to marshal helper config: %v", err)
	}
	if err := os.WriteFile(binPath+".helper.json", cfgData, 0o600); err != nil {
		t.Fatalf("failed to write helper config %s.helper.json: %v", binPath, err)
	}
	return binPath
}

func TestExec_ArgvConstructionAndAdversarialArgs(t *testing.T) {
	dir := t.TempDir()
	helperPath := buildTestHelperWrapper(t, dir, "argv-tool", "argv-json", nil)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	runner := NewExecRunner(config.ExecConfig{
		Enabled:    true,
		InheritEnv: true, // keep test binary env for GO_WANT_EXEC_HELPER
		Allow:      []string{"argv-tool"},
	})
	re := NewRuleEngine()

	tests := []struct {
		name string
		tmpl string
		data map[string]any
		want []string
	}{
		{
			name: "variadic string args",
			tmpl: `{{ exec "argv-tool" "auth" "token" }}`,
			data: map[string]any{},
			want: []string{"auth", "token"},
		},
		{
			name: "list helper call form matches variadic",
			tmpl: `{{ exec (list "argv-tool" "auth" "token") }}`,
			data: map[string]any{},
			want: []string{"auth", "token"},
		},
		{
			name: "slice variable call form",
			tmpl: `{{ exec .argv }}`,
			data: map[string]any{"argv": []string{"argv-tool", "get", "item"}},
			want: []string{"get", "item"},
		},
		{
			name: "nested template args and non-string scalars",
			tmpl: `{{ exec "argv-tool" (printf "op://%s/%s" .vault .item) 42 true }}`,
			data: map[string]any{"vault": "prod", "item": "db"},
			want: []string{"op://prod/db", "42", "true"},
		},
		{
			name: "adversarial shell metacharacters stay single argv elements",
			tmpl: `{{ exec "argv-tool" .a .b .c .d .e }}`,
			data: map[string]any{
				"a": "; rm -rf /",
				"b": "| cat /etc/passwd &",
				"c": "$(whoami) `id`",
				"d": "quote 'single' \"double\" space",
				"e": "line1\nline2",
			},
			want: []string{
				"; rm -rf /",
				"| cat /etc/passwd &",
				"$(whoami) `id`",
				"quote 'single' \"double\" space",
				"line1\nline2",
			},
		},
		{
			name: "executable by absolute path matching bare name in allow",
			tmpl: fmt.Sprintf(`{{ exec %q "hello" }}`, helperPath),
			data: map[string]any{},
			want: []string{"hello"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			session := NewTemplateSession(context.Background(), runner, false, nil)
			out, err := re.evalTemplateWithSession(session, tc.name, tc.tmpl, tc.data)
			if err != nil {
				t.Fatalf("evalTemplateWithSession failed: %v", err)
			}
			var got []string
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("invalid json output %q: %v", out, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("argv = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestExec_InvalidArgsAndNilRejection(t *testing.T) {
	runner := NewExecRunner(config.ExecConfig{
		Enabled: true,
		Allow:   []string{"echo"},
	})
	session := NewTemplateSession(context.Background(), runner, false, nil)

	var nilPtr *string
	cases := []struct {
		name string
		args []any
		want string
	}{
		{name: "no args", args: nil, want: "requires an executable"},
		{name: "nil exe", args: []any{nil}, want: "cannot be nil"},
		{name: "nil arg", args: []any{"echo", nil}, want: "cannot be nil"},
		{name: "typed nil pointer", args: []any{"echo", nilPtr}, want: "cannot be nil"},
		{name: "empty slice", args: []any{[]string{}}, want: "cannot be empty"},
		{name: "nil in slice", args: []any{[]any{"echo", nil}}, want: "cannot be nil"},
		{name: "nul byte in arg", args: []any{"echo", "bad\x00arg"}, want: "NUL byte"},
		{name: "nul byte in exe", args: []any{"echo\x00bad"}, want: "NUL byte"},
		{name: "nested slice in variadic", args: []any{"echo", []string{"a"}}, want: "unsupported type"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.Execute(session, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Execute(%v) error = %v, want substring %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestExec_StdoutTrimmingAndNoReTemplating(t *testing.T) {
	dir := t.TempDir()
	buildTestHelperWrapper(t, dir, "raw-tool", "raw-stdout", map[string]string{
		"EXEC_HELPER_OUT": "  leading and\tinternal  \nsecond line\r\n",
	})
	buildTestHelperWrapper(t, dir, "tmpl-tool", "template-payload", nil)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	runner := NewExecRunner(config.ExecConfig{
		Enabled:    true,
		InheritEnv: true,
		Allow:      []string{"raw-tool", "tmpl-tool"},
	})
	re := NewRuleEngine()
	session := NewTemplateSession(context.Background(), runner, false, nil)

	got, err := re.evalTemplateWithSession(session, "trim", `{{ exec "raw-tool" }}`, map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "  leading and\tinternal  \nsecond line"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	gotTmpl, err := re.evalTemplateWithSession(session, "no-retemplate", `{{ exec "tmpl-tool" }}`, map[string]any{"SECRET": "leaked"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotTmpl != "{{ .SECRET }}|literal" {
		t.Fatalf("stdout was re-evaluated or mutated: got %q", gotTmpl)
	}
}

func TestExec_AllowlistRelativePathErrDotAndAllowArgs(t *testing.T) {
	dir := t.TempDir()
	allowedPath := buildTestHelperWrapper(t, dir, "allowed-bin", "argv-json", nil)
	deniedPath := buildTestHelperWrapper(t, dir, "other-bin", "argv-json", nil)
	_ = deniedPath

	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	buildTestHelperWrapper(t, subDir, "rel-bin", "argv-json", nil)

	t.Chdir(dir)
	t.Setenv("PATH", "."+string(os.PathListSeparator)+dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	t.Run("disabled exec rejected", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{Enabled: false, Allow: []string{allowedPath}})
		s := NewTemplateSession(context.Background(), r, false, nil)
		if _, err := r.Execute(s, allowedPath); err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("expected disabled error, got %v", err)
		}
	})

	t.Run("non-allowlisted and relative path rejected", func(t *testing.T) {
		t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin:/bin")
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{allowedPath},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)

		if _, err := r.Execute(s, "other-bin"); err == nil || !strings.Contains(err.Error(), "not in exec.allow") {
			t.Fatalf("expected not allowlisted error, got %v", err)
		}
		if _, err := r.Execute(s, "./allowed-bin"); err == nil || !strings.Contains(err.Error(), "relative executable paths are not allowed") {
			t.Fatalf("expected relative path rejection, got %v", err)
		}
		if _, err := r.Execute(s, "sub/rel-bin"); err == nil || !strings.Contains(err.Error(), "relative executable paths are not allowed") {
			t.Fatalf("expected relative path rejection, got %v", err)
		}
	})

	t.Run("exec.ErrDot rejected even if basename matches allow", func(t *testing.T) {
		dotOnlyDir := t.TempDir()
		buildTestHelperWrapper(t, dotOnlyDir, "dot-bin", "argv-json", nil)
		t.Chdir(dotOnlyDir)
		t.Setenv("PATH", "."+string(os.PathListSeparator)+"/usr/bin:/bin")

		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{"dot-bin"},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		if _, err := r.Execute(s, "dot-bin"); err == nil || !strings.Contains(err.Error(), "exec.ErrDot") {
			t.Fatalf("expected ErrDot rejection, got %v", err)
		}
	})

	t.Run("allow_args prefix enforcement", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{allowedPath},
			AllowArgs: map[string][][]string{
				allowedPath: {{"auth", "token"}, {"read"}},
			},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)

		if _, err := r.Execute(s, allowedPath, "auth", "token", "--hostname", "github.com"); err != nil {
			t.Fatalf("expected matching prefix + extra arg to pass, got %v", err)
		}
		if _, err := r.Execute(s, allowedPath, "read", "item1"); err != nil {
			t.Fatalf("expected second prefix to pass, got %v", err)
		}
		if _, err := r.Execute(s, allowedPath, "repo", "delete"); err == nil || !strings.Contains(err.Error(), "allow_args") {
			t.Fatalf("expected allow_args rejection, got %v", err)
		}
		if _, err := r.Execute(s, allowedPath, "auth"); err == nil || !strings.Contains(err.Error(), "allow_args") {
			t.Fatalf("expected short prefix rejection, got %v", err)
		}
	})

	t.Run("allow_args fails closed when binary matches both constrained and unconstrained allow entries", func(t *testing.T) {
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		r := NewExecRunner(config.ExecConfig{
			Enabled: true,
			Allow:   []string{allowedPath, "allowed-bin"},
			AllowArgs: map[string][][]string{
				"allowed-bin": {{"auth", "token"}},
			},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)

		if _, err := r.Execute(s, allowedPath, "auth", "token"); err != nil {
			t.Fatalf("expected constrained prefix to pass, got %v", err)
		}
		if _, err := r.Execute(s, allowedPath, "repo", "delete"); err == nil || !strings.Contains(err.Error(), "allow_args") {
			t.Fatalf("expected allow_args rejection when another allow spelling is constrained, got %v", err)
		}
	})
}

func TestExec_TimeoutProcessGroupKillOutputCapAndSanitizedErrors(t *testing.T) {
	dir := t.TempDir()

	// Process group timeout helper spawns a sleep grandchild holding stdout open.
	pgScript := buildTestHelperWrapper(t, dir, "pg-sleep", "pg-sleep", nil)
	floodScript := buildTestHelperWrapper(t, dir, "flood-bin", "flood", nil)
	failScript := buildTestHelperWrapper(t, dir, "fail-bin", "fail-with-secret", map[string]string{
		"EXEC_HELPER_EXIT": "7",
	})

	t.Run("timeout kills process group and error is sanitized", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled: true,
			Timeout: "150ms",
			Allow:   []string{pgScript},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		start := time.Now()
		_, err := r.Execute(s, pgScript, "SECRET_ARG_NEVER_LEAK")
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("process group kill took too long: %s", elapsed)
		}
		if strings.Contains(err.Error(), "SECRET_ARG_NEVER_LEAK") {
			t.Fatalf("error leaked secret arg: %v", err)
		}
		if !strings.Contains(err.Error(), "150ms") {
			t.Fatalf("expected timeout duration in error, got %v", err)
		}
	})

	t.Run("max_output_bytes kills process and sanitizes error", func(t *testing.T) {
		limit := 128
		r := NewExecRunner(config.ExecConfig{
			Enabled:        true,
			InheritEnv:     true,
			MaxOutputBytes: &limit,
			Allow:          []string{floodScript},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		_, err := r.Execute(s, floodScript, "SECRET_FLOOD_ARG")
		if err == nil || !strings.Contains(err.Error(), "max_output_bytes") {
			t.Fatalf("expected max_output_bytes error, got %v", err)
		}
		if strings.Contains(err.Error(), "AAAA") || strings.Contains(err.Error(), "SECRET_FLOOD_ARG") {
			t.Fatalf("output cap error leaked stdout or arg: %v", err)
		}
	})

	t.Run("non-zero exit does not leak args stdout or stderr", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{failScript},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		_, err := r.Execute(s, failScript, "SECRET_FAIL_ARG_123")
		if err == nil {
			t.Fatal("expected non-zero exit error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "exited with status 7") {
			t.Fatalf("expected exit status 7 in error, got %q", msg)
		}
		for _, leak := range []string{"SECRET_FAIL_ARG_123", "SECRET_STDOUT_TOKEN_XYZ", "SECRET_STDERR_TOKEN_XYZ"} {
			if strings.Contains(msg, leak) {
				t.Fatalf("error leaked %q: %q", leak, msg)
			}
		}
	})
}

func TestExec_EnvironmentIsolationAndInheritEnvAndCwd(t *testing.T) {
	dir := t.TempDir()
	cwdDir := filepath.Join(dir, "workdir")
	if err := os.MkdirAll(cwdDir, 0755); err != nil {
		t.Fatal(err)
	}

	envDumpScript := buildTestHelperWrapper(t, dir, "dump-env", "env-dump", nil)
	pwdScript := buildTestHelperWrapper(t, dir, "pwd-tool", "pwd", nil)

	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("PARENT_SECRET_SHOULD_NOT_LEAK", "top-secret-parent")
	t.Setenv("CLOAKENV_INTERNAL_KEY", "cloak-secret")
	t.Setenv("CACHE_TOKEN", "cache-tok")
	t.Setenv("CACHE_DISK_TOKEN", "disk-tok")
	t.Setenv("CACHE_MASTER_KEY", "master-key")
	t.Setenv("KEYRING_TOKEN", "kr-tok")
	t.Setenv("KEYRING_PASSWORD", "kr-pass")
	t.Setenv("KEYRING_PASS", "kr-p")

	t.Run("isolated env default", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: false,
			Env:        map[string]string{"CUSTOM_EXEC_VAR": "custom_ok"},
			Allow:      []string{envDumpScript},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		out, err := r.Execute(s, envDumpScript)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if strings.Contains(out, "PARENT_SECRET_SHOULD_NOT_LEAK") || strings.Contains(out, "CLOAKENV_INTERNAL_KEY") {
			t.Fatalf("isolated child env leaked parent variables:\n%s", out)
		}
		if !strings.Contains(out, "CUSTOM_EXEC_VAR=custom_ok") || !strings.Contains(out, "PATH=") || !strings.Contains(out, "HOME=") {
			t.Fatalf("expected PATH, HOME, and CUSTOM_EXEC_VAR in isolated env:\n%s", out)
		}
	})

	t.Run("inherit_env true strips CLOAKENV_* and keyring/cache tokens", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Env:        map[string]string{"OVERRIDE_VAR": "yes"},
			Allow:      []string{envDumpScript},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		out, err := r.Execute(s, envDumpScript)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if !strings.Contains(out, "PARENT_SECRET_SHOULD_NOT_LEAK=top-secret-parent") {
			t.Fatalf("expected parent env var when inherit_env=true:\n%s", out)
		}
		if !strings.Contains(out, "OVERRIDE_VAR=yes") {
			t.Fatalf("expected OVERRIDE_VAR in env:\n%s", out)
		}
		for _, stripped := range []string{
			"CLOAKENV_INTERNAL_KEY",
			"CACHE_TOKEN",
			"CACHE_DISK_TOKEN",
			"CACHE_MASTER_KEY",
			"KEYRING_TOKEN",
			"KEYRING_PASSWORD",
			"KEYRING_PASS",
		} {
			if strings.Contains(out, stripped+"=") {
				t.Fatalf("expected %s to be stripped when inherit_env=true:\n%s", stripped, out)
			}
		}
	})

	t.Run("cwd sets working directory", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled: true,
			Cwd:     cwdDir,
			Allow:   []string{pwdScript},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)
		out, err := r.Execute(s, pwdScript)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		realCwd, _ := filepath.EvalSymlinks(cwdDir)
		realOut, _ := filepath.EvalSymlinks(out)
		if realOut != realCwd {
			t.Fatalf("cwd = %q, want %q", realOut, realCwd)
		}
	})
}

func TestExec_PreviewModeMemoizationAuditAndMasking(t *testing.T) {
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "count.txt")
	counterBin := buildTestHelperWrapper(t, dir, "counter-bin", "counter", map[string]string{
		"EXEC_COUNTER_FILE": counterFile,
	})
	auditLog := filepath.Join(dir, "audit.jsonl")

	t.Run("preview mode never executes and returns sentinel + warning", func(t *testing.T) {
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{counterBin},
		})
		re := NewRuleEngine()
		s := NewTemplateSession(context.Background(), r, true, nil)

		got, err := re.evalTemplateWithSession(s, "preview", fmt.Sprintf(`{{ exec %q "a" }}`, counterBin), map[string]any{})
		if err != nil {
			t.Fatalf("preview eval failed: %v", err)
		}
		if got != ExecPreviewSentinel {
			t.Fatalf("got %q, want %q", got, ExecPreviewSentinel)
		}
		if len(s.Warnings()) == 0 {
			t.Fatalf("expected preview warning recorded on session")
		}
		if _, err := os.Stat(counterFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("counter binary executed during preview mode!")
		}

		// Parsing stdout with fromJSON in preview mode reports clear preview error without executing.
		_, err = re.evalTemplateWithSession(s, "preview-json", fmt.Sprintf(`{{ (exec %q "a" | fromJSON).tok }}`, counterBin), map[string]any{})
		if err == nil || !strings.Contains(err.Error(), "preview mode") {
			t.Fatalf("expected clear preview parse error for fromJSON, got %v", err)
		}
		if _, err := os.Stat(counterFile); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("counter binary executed during preview fromJSON mode!")
		}
	})

	t.Run("concurrent memoization shares one execution under -race", func(t *testing.T) {
		_ = os.Remove(counterFile)
		var callCount atomic.Int32
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{counterBin},
		})
		s := NewTemplateSession(context.Background(), r, false, nil)

		const workers = 12
		var wg sync.WaitGroup
		results := make([]string, workers)
		errs := make([]error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res, err := r.Execute(s, counterBin, "same-arg")
				results[idx] = res
				errs[idx] = err
				if err == nil {
					callCount.Add(1)
				}
			}(i)
		}
		wg.Wait()

		for i := range workers {
			if errs[i] != nil || results[i] != "counted-secret-value" {
				t.Fatalf("worker %d: res=%q err=%v", i, results[i], errs[i])
			}
		}
		data, err := os.ReadFile(counterFile)
		if err != nil {
			t.Fatalf("failed to read counter file: %v", err)
		}
		if strings.TrimSpace(string(data)) != "1" {
			t.Fatalf("expected exactly 1 execution for memoized concurrent calls, got %q", string(data))
		}
		if callCount.Load() != workers {
			t.Fatalf("callCount = %d, want %d", callCount.Load(), workers)
		}
	})

	t.Run("audit logs exec://<basename> with no args or output", func(t *testing.T) {
		logger, err := audit.NewLogger(audit.Config{
			Enabled: true,
			LogPath: auditLog,
			Format:  "jsonl",
		})
		if err != nil {
			t.Fatalf("audit.NewLogger failed: %v", err)
		}
		r := NewExecRunner(config.ExecConfig{
			Enabled:    true,
			InheritEnv: true,
			Allow:      []string{counterBin},
			AllowArgs: map[string][][]string{
				counterBin: {{"allowed-arg"}},
			},
		})
		s := NewTemplateSession(context.Background(), r, false, logger)
		if _, err := r.Execute(s, counterBin, "allowed-arg", "SENSITIVE_ARG_XYZ"); err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if _, err := r.Execute(s, counterBin, "denied-arg"); err == nil {
			t.Fatal("expected allow_args denial")
		}
		_ = logger.Close()

		rawAudit, err := os.ReadFile(auditLog)
		if err != nil {
			t.Fatalf("failed to read audit log: %v", err)
		}
		logText := string(rawAudit)
		wantURI := `"uri":"exec://` + filepath.Base(counterBin) + `"`
		if !strings.Contains(logText, wantURI) {
			t.Fatalf("expected %s in audit log:\n%s", wantURI, logText)
		}
		if !strings.Contains(logText, `"outcome":"SUCCESS"`) || !strings.Contains(logText, `"outcome":"DENIED"`) {
			t.Fatalf("expected SUCCESS and DENIED outcomes in audit log:\n%s", logText)
		}
		for _, secret := range []string{"SENSITIVE_ARG_XYZ", "allowed-arg", "denied-arg", "counted-secret-value"} {
			if strings.Contains(logText, secret) {
				t.Fatalf("audit log leaked %q:\n%s", secret, logText)
			}
		}
	})
}

func TestExec_PipelineContextsAndMaskSecrets(t *testing.T) {
	dir := t.TempDir()
	secretBin := buildTestHelperWrapper(t, dir, "secret-bin", "raw-stdout", map[string]string{
		"EXEC_HELPER_OUT": `{"token":"exec-json-secret-999","user":"alice"}` + "\n",
	})

	t.Run("disallowed in query, pass, match key/value, and set key", func(t *testing.T) {
		if _, err := EvaluateQueryPredicate(fmt.Sprintf(`{{ eq (exec %q) "x" }}`, secretBin), map[string]any{"a": "1"}); err == nil || !strings.Contains(err.Error(), "not allowed in query") {
			t.Fatalf("expected query rejection, got %v", err)
		}
		if _, err := EvaluateQueryPredicate(fmt.Sprintf(`{{ if false }}{{ exec %q }}{{ end }}true`, secretBin), map[string]any{"a": "1"}); err == nil || !strings.Contains(err.Error(), "not allowed in query") {
			t.Fatalf("expected untaken branch query rejection, got %v", err)
		}

		re := NewRuleEngine()
		r := NewExecRunner(config.ExecConfig{Enabled: true, InheritEnv: true, Allow: []string{secretBin}})
		s := NewTemplateSession(context.Background(), r, false, nil)
		entry := map[string]any{"API_KEY": "val"}

		if _, _, err := re.ApplyWithTraceWithSession(s, entry, []config.RuleConfig{{Type: "pass", Include: []string{fmt.Sprintf(`{{ exec %q }}`, secretBin)}}}, "env"); err == nil || !strings.Contains(err.Error(), "pass rule") {
			t.Fatalf("expected pass rule rejection, got %v", err)
		}
		if _, _, err := re.ApplyWithTraceWithSession(s, entry, []config.RuleConfig{{Type: "match", Match: "^API_KEY$", Key: fmt.Sprintf(`{{ exec %q }}`, secretBin)}}, "env"); err == nil || !strings.Contains(err.Error(), "match key") {
			t.Fatalf("expected match key rejection, got %v", err)
		}
		if _, _, err := re.ApplyWithTraceWithSession(s, entry, []config.RuleConfig{{Type: "match", Match: "^API_KEY$", Key: "K", Value: fmt.Sprintf(`{{ exec %q }}`, secretBin)}}, "env"); err == nil || !strings.Contains(err.Error(), "match value") {
			t.Fatalf("expected match value rejection, got %v", err)
		}
		if _, _, err := re.ApplyWithTraceWithSession(s, entry, []config.RuleConfig{{Type: "set", Values: map[string]string{fmt.Sprintf(`{{ exec %q }}`, secretBin): "v"}}}, "env"); err == nil || !strings.Contains(err.Error(), "set key") {
			t.Fatalf("expected set key rejection, got %v", err)
		}
	})

	t.Run("allowed in set value, template, autoload inline env, autoload path, and MaskSecrets respects mask_output", func(t *testing.T) {
		t.Setenv("DUMMY_SEED", "seed-value")
		makeCfg := func(maskOutput *bool) *config.Config {
			return &config.Config{
				Exec: config.ExecConfig{
					Enabled:    true,
					InheritEnv: true,
					Allow:      []string{secretBin},
					MaskOutput: maskOutput,
				},
				Envs: map[string][]config.VaultSourceConfig{
					"app_env": {
						{
							Vault: "env",
							Rules: []config.RuleConfig{
								{Type: "pass", Include: []string{"DUMMY_SEED"}},
								{
									Type: "set",
									Values: map[string]string{
										"EXEC_USER": fmt.Sprintf(`{{ (exec %q | fromJSON).user }}`, secretBin),
									},
								},
							},
						},
					},
				},
				Templates: map[string]config.TemplateConfig{
					"app_tpl": {
						Driver:   "template",
						Template: fmt.Sprintf(`tok={{ (exec %q | fromJSON).token }}`, secretBin),
					},
				},
				Autoload: []config.AutoloadRule{
					{
						Match: "^mycmd$",
						Envs: []config.AutoloadEnvItem{
							config.NamedEnvItem("app_env"),
							config.InlineEnvItem(map[string]string{
								"INLINE_EXEC": fmt.Sprintf(`{{ (exec %q | fromJSON).token }}`, secretBin),
							}),
						},
						Templates: []config.AutoloadTemplateConfig{
							{
								Template: "app_tpl",
								Env:      "RENDERED_CFG",
							},
						},
					},
				},
			}
		}

		// Default mask_output (nil -> true) collects raw exec stdout into MaskSecrets.
		cfgMasked := makeCfg(nil)
		cfgMasked.CompileAutoloadRules()
		orchMasked, err := NewOrchestrator(cfgMasked)
		if err != nil {
			t.Fatalf("NewOrchestrator failed: %v", err)
		}
		defer func() { _ = orchMasked.Close() }()
		details, err := orchMasked.BuildEnvForCommandDetails(context.Background(), EnvConfig{
			CmdArgs:  []string{"mycmd"},
			EmptyEnv: true,
		})
		if err != nil {
			t.Fatalf("BuildEnvForCommandDetails failed: %v", err)
		}
		if details.ResolvedEnvs["EXEC_USER"] != "alice" {
			t.Fatalf("EXEC_USER = %q, want alice", details.ResolvedEnvs["EXEC_USER"])
		}
		if details.ResolvedEnvs["INLINE_EXEC"] != "exec-json-secret-999" {
			t.Fatalf("INLINE_EXEC = %q, want exec-json-secret-999", details.ResolvedEnvs["INLINE_EXEC"])
		}
		rawStdout := `{"token":"exec-json-secret-999","user":"alice"}`
		if !slices.Contains(details.MaskSecrets, rawStdout) {
			t.Fatalf("expected raw exec stdout in MaskSecrets when mask_output defaults to true; got %v", details.MaskSecrets)
		}

		// Explicit mask_output: false excludes raw exec stdout from SecretCollector.
		falseVal := false
		cfgUnmasked := makeCfg(&falseVal)
		cfgUnmasked.CompileAutoloadRules()
		orchUnmasked, err := NewOrchestrator(cfgUnmasked)
		if err != nil {
			t.Fatalf("NewOrchestrator failed: %v", err)
		}
		defer func() { _ = orchUnmasked.Close() }()
		detailsUnmasked, err := orchUnmasked.BuildEnvForCommandDetails(context.Background(), EnvConfig{
			CmdArgs:  []string{"mycmd"},
			EmptyEnv: true,
		})
		if err != nil {
			t.Fatalf("BuildEnvForCommandDetails failed: %v", err)
		}
		if slices.Contains(detailsUnmasked.MaskSecrets, rawStdout) {
			t.Fatalf("did not expect raw exec stdout in MaskSecrets when mask_output=false; got %v", detailsUnmasked.MaskSecrets)
		}
	})
}
