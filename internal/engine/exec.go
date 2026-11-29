package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"

	"github.com/warpcode/cloakenv/internal/config"
)

var errExecOutputLimit = errors.New("exec output exceeded max_output_bytes")

var strippedInheritedEnvExact = map[string]bool{
	"CACHE_TOKEN":      true,
	"CACHE_DISK_TOKEN": true,
	"CACHE_MASTER_KEY": true,
	"KEYRING_TOKEN":    true,
	"KEYRING_PASSWORD": true,
	"KEYRING_PASS":     true,
}

// ExecRunner enforces allowlist, argv, environment, timeout, and output-cap
// policies for the `exec` template function. It holds only immutable policy
// configuration; per-resolution state lives strictly on TemplateSession.
type ExecRunner struct {
	cfg config.ExecConfig
}

// NewExecRunner constructs an ExecRunner from immutable ExecConfig policy.
func NewExecRunner(cfg config.ExecConfig) *ExecRunner {
	return &ExecRunner{
		cfg: cloneExecConfig(cfg),
	}
}

func cloneExecConfig(cfg config.ExecConfig) config.ExecConfig {
	cloned := cfg
	if cfg.MaxOutputBytes != nil {
		v := *cfg.MaxOutputBytes
		cloned.MaxOutputBytes = &v
	}
	if cfg.MaskOutput != nil {
		v := *cfg.MaskOutput
		cloned.MaskOutput = &v
	}
	if cfg.Env != nil {
		cloned.Env = maps.Clone(cfg.Env)
	}
	if cfg.Allow != nil {
		cloned.Allow = append([]string(nil), cfg.Allow...)
	}
	if cfg.AllowArgs != nil {
		cloned.AllowArgs = make(map[string][][]string, len(cfg.AllowArgs))
		for k, prefixes := range cfg.AllowArgs {
			copied := make([][]string, len(prefixes))
			for i, p := range prefixes {
				copied[i] = append([]string(nil), p...)
			}
			cloned.AllowArgs[k] = copied
		}
	}
	return cloned
}

// Execute validates argv and policy, handles preview mode and per-session
// memoization, runs the allowlisted binary directly (no shell), and returns
// stdout with trailing CR/LF stripped.
func (r *ExecRunner) Execute(session *TemplateSession, args ...any) (string, error) {
	if r == nil || !r.cfg.Enabled {
		if session != nil && session.audit != nil && len(args) > 0 {
			if argv, err := parseExecArgs(args); err == nil && len(argv) > 0 {
				_ = session.audit.Log("exec://"+filepath.Base(argv[0]), "DENIED")
			}
		}
		return "", fmt.Errorf("exec is disabled (set exec.enabled: true to allow)")
	}

	argv, err := parseExecArgs(args)
	if err != nil {
		return "", err
	}

	exe := argv[0]
	auditTarget := "exec://" + filepath.Base(exe)

	if hasRelativePathSeparator(exe) {
		r.logAudit(session, auditTarget, "DENIED")
		return "", fmt.Errorf("exec %q: relative executable paths are not allowed", exe)
	}

	if session != nil && session.Preview() {
		return r.executePreview(session, exe, argv[1:], auditTarget)
	}

	resolvedExe, matchedEntries, err := r.resolveAndAuthorize(exe)
	if err != nil {
		if errors.Is(err, errExecDenied) {
			r.logAudit(session, auditTarget, "DENIED")
		} else {
			r.logAudit(session, auditTarget, "ERROR")
		}
		return "", err
	}

	if !r.checkAllowArgs(matchedEntries, argv[1:]) {
		r.logAudit(session, auditTarget, "DENIED")
		return "", fmt.Errorf("exec %q: arguments do not match allow_args policy", exe)
	}

	if session == nil {
		return r.runProcess(context.Background(), exe, resolvedExe, argv[1:], nil)
	}

	memoKeyBytes, err := json.Marshal(append([]string{resolvedExe}, argv[1:]...))
	if err != nil {
		r.logAudit(session, auditTarget, "ERROR")
		return "", fmt.Errorf("exec %q: failed to encode memo key: %w", exe, err)
	}
	memoKey := string(memoKeyBytes)

	session.memoMu.Lock()
	if existing, ok := session.memo[memoKey]; ok {
		session.memoMu.Unlock()
		select {
		case <-existing.done:
			return existing.result, existing.err
		case <-session.Context().Done():
			return "", fmt.Errorf("exec %q: canceled: %w", exe, session.Context().Err())
		}
	}
	entry := &execMemoEntry{done: make(chan struct{})}
	session.memo[memoKey] = entry
	session.memoMu.Unlock()

	defer func() {
		close(entry.done)
	}()

	out, runErr := r.runProcess(session.Context(), exe, resolvedExe, argv[1:], session)
	if runErr != nil {
		r.logAudit(session, auditTarget, "ERROR")
	} else {
		r.logAudit(session, auditTarget, "SUCCESS")
		if r.cfg.EffectiveMaskOutput() && out != "" {
			session.AddSecret(out)
		}
	}

	entry.result = out
	entry.err = runErr
	return out, runErr
}

func (r *ExecRunner) executePreview(session *TemplateSession, exe string, cmdArgs []string, auditTarget string) (string, error) {
	resolvedExe, matchedEntries, err := r.resolveAndAuthorizePreview(exe)
	if err != nil {
		if errors.Is(err, errExecDenied) {
			r.logAudit(session, auditTarget, "DENIED")
		}
		return "", err
	}
	if !r.checkAllowArgs(matchedEntries, cmdArgs) {
		r.logAudit(session, auditTarget, "DENIED")
		return "", fmt.Errorf("exec %q: arguments do not match allow_args policy", exe)
	}
	display := filepath.Base(exe)
	if resolvedExe != "" {
		display = filepath.Base(resolvedExe)
	}
	session.AddWarning(fmt.Sprintf("exec %q skipped in preview mode; returning %s", display, ExecPreviewSentinel))
	return ExecPreviewSentinel, nil
}

func (r *ExecRunner) logAudit(session *TemplateSession, target, outcome string) {
	if session == nil || session.audit == nil {
		return
	}
	_ = session.audit.Log(target, outcome)
}

var errExecDenied = errors.New("exec denied by policy")

func (r *ExecRunner) resolveAndAuthorize(exe string) (string, []string, error) {
	looked, err := osexec.LookPath(exe)
	if err != nil {
		if errors.Is(err, osexec.ErrDot) {
			return "", nil, fmt.Errorf("%w: exec %q resolved via current directory (exec.ErrDot) which is blocked", errExecDenied, exe)
		}
		return "", nil, fmt.Errorf("exec %q: executable not found: %w", exe, err)
	}

	resolvedExe, cleanExe, err := canonicalizeExecPath(looked)
	if err != nil {
		return "", nil, fmt.Errorf("exec %q: failed to resolve path: %w", exe, err)
	}

	var matched []string
	for _, allowEntry := range r.cfg.Allow {
		if !isValidAllowEntrySyntax(allowEntry) {
			continue
		}
		allowResolved, allowClean, allowErr := resolveAllowEntry(allowEntry)
		if allowErr != nil {
			continue
		}
		if sameExecutablePath(resolvedExe, allowResolved) || sameExecutablePath(cleanExe, allowClean) {
			matched = append(matched, allowEntry)
		}
	}

	if len(matched) == 0 {
		return "", nil, fmt.Errorf("%w: exec %q is not in exec.allow", errExecDenied, exe)
	}
	return resolvedExe, matched, nil
}

func (r *ExecRunner) resolveAndAuthorizePreview(exe string) (string, []string, error) {
	looked, err := osexec.LookPath(exe)
	if err != nil {
		if errors.Is(err, osexec.ErrDot) {
			return "", nil, fmt.Errorf("%w: exec %q resolved via current directory (exec.ErrDot) which is blocked", errExecDenied, exe)
		}
		// Binary is not installed on the preview host; match literally against allowlist.
		var matched []string
		for _, allowEntry := range r.cfg.Allow {
			if !isValidAllowEntrySyntax(allowEntry) {
				continue
			}
			if sameExecutablePath(exe, allowEntry) || (filepath.IsAbs(exe) && filepath.IsAbs(allowEntry) && sameExecutablePath(filepath.Clean(exe), filepath.Clean(allowEntry))) {
				matched = append(matched, allowEntry)
			}
		}
		if len(matched) == 0 {
			return "", nil, fmt.Errorf("%w: exec %q is not in exec.allow", errExecDenied, exe)
		}
		return "", matched, nil
	}

	resolvedExe, cleanExe, err := canonicalizeExecPath(looked)
	if err != nil {
		return "", nil, fmt.Errorf("exec %q: failed to resolve path: %w", exe, err)
	}

	var matched []string
	for _, allowEntry := range r.cfg.Allow {
		if !isValidAllowEntrySyntax(allowEntry) {
			continue
		}
		if sameExecutablePath(exe, allowEntry) {
			matched = append(matched, allowEntry)
			continue
		}
		allowResolved, allowClean, allowErr := resolveAllowEntry(allowEntry)
		if allowErr != nil {
			continue
		}
		if sameExecutablePath(resolvedExe, allowResolved) || sameExecutablePath(cleanExe, allowClean) {
			matched = append(matched, allowEntry)
		}
	}

	if len(matched) == 0 {
		return "", nil, fmt.Errorf("%w: exec %q is not in exec.allow", errExecDenied, exe)
	}
	return resolvedExe, matched, nil
}

func (r *ExecRunner) checkAllowArgs(matchedAllowEntries []string, cmdArgs []string) bool {
	if len(r.cfg.AllowArgs) == 0 {
		return true
	}
	hasAnyRule := false
	for _, entry := range matchedAllowEntries {
		prefixes, ok := r.cfg.AllowArgs[entry]
		if !ok {
			// If an allowlisted entry has no allow_args constraint, it permits any args.
			return true
		}
		hasAnyRule = true
		for _, prefix := range prefixes {
			if len(prefix) == 0 || len(cmdArgs) < len(prefix) {
				continue
			}
			match := true
			for i := range prefix {
				if cmdArgs[i] != prefix[i] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return !hasAnyRule
}

func (r *ExecRunner) runProcess(parentCtx context.Context, displayExe, resolvedExe string, cmdArgs []string, _ *TemplateSession) (string, error) {
	timeout, err := r.cfg.EffectiveTimeout()
	if err != nil {
		return "", fmt.Errorf("exec %q: invalid timeout: %w", displayExe, err)
	}
	if timeout <= 0 || timeout > config.MaxExecTimeout {
		return "", fmt.Errorf("exec %q: timeout %s out of allowed bounds (0, %s]", displayExe, timeout, config.MaxExecTimeout)
	}

	maxOutput := r.cfg.EffectiveMaxOutputBytes()
	if maxOutput <= 0 || maxOutput > config.MaxExecMaxOutputBytes {
		return "", fmt.Errorf("exec %q: max_output_bytes %d out of allowed bounds (0, %d]", displayExe, maxOutput, config.MaxExecMaxOutputBytes)
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	execCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	// #nosec G204 -- executable is resolved from an explicit allowlist and executed directly with an argv slice (no shell).
	cmd := osexec.CommandContext(execCtx, resolvedExe, cmdArgs...)
	cmd.Stdin = nil
	cmd.Stderr = io.Discard
	cmd.Env = buildExecChildEnv(r.cfg.InheritEnv, r.cfg.Env)

	if r.cfg.Cwd != "" {
		cwd := expandExecCwd(r.cfg.Cwd)
		info, statErr := os.Stat(cwd)
		if statErr != nil {
			return "", fmt.Errorf("exec %q: invalid cwd: %w", displayExe, statErr)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("exec %q: cwd is not a directory", displayExe)
		}
		cmd.Dir = cwd
	}

	var killOnce sync.Once
	killGroup := func() {
		killOnce.Do(func() {
			_ = killExecProcessGroup(cmd)
		})
	}
	configureExecProcessGroup(cmd, killGroup)

	outWriter := &limitedOutputWriter{
		limit: maxOutput,
		onExceed: func() {
			cancel()
			killGroup()
		},
	}
	defer func() {
		b := outWriter.buf.Bytes()
		clear(b[:cap(b)])
		outWriter.buf.Reset()
	}()
	cmd.Stdout = outWriter

	runErr := cmd.Run()

	if outWriter.exceeded {
		return "", fmt.Errorf("exec %q: output exceeded max_output_bytes (%d bytes)", displayExe, maxOutput)
	}
	if ctxErr := execCtx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return "", fmt.Errorf("exec %q: timed out after %s: %w", displayExe, timeout, context.DeadlineExceeded)
		}
		if errors.Is(ctxErr, context.Canceled) {
			return "", fmt.Errorf("exec %q: canceled: %w", displayExe, context.Canceled)
		}
	}
	if runErr != nil {
		var exitErr *osexec.ExitError
		if errors.As(runErr, &exitErr) {
			return "", fmt.Errorf("exec %q: exited with status %d", displayExe, exitErr.ExitCode())
		}
		return "", fmt.Errorf("exec %q: execution failed: %w", displayExe, runErr)
	}

	return strings.TrimRight(outWriter.buf.String(), "\r\n"), nil
}

type limitedOutputWriter struct {
	limit    int
	buf      bytes.Buffer
	exceeded bool
	onExceed func()
}

func (w *limitedOutputWriter) Write(p []byte) (int, error) {
	if w.exceeded {
		return 0, errExecOutputLimit
	}
	remaining := w.limit - w.buf.Len()
	if len(p) > remaining {
		w.exceeded = true
		if w.onExceed != nil {
			w.onExceed()
		}
		return 0, errExecOutputLimit
	}
	return w.buf.Write(p)
}

func parseExecArgs(args []any) ([]string, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("exec requires an executable name or argv slice")
	}

	if len(args) == 1 {
		if args[0] == nil {
			return nil, fmt.Errorf("exec: argument 0 cannot be nil")
		}
		rv := reflect.ValueOf(args[0])
		if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
			if rv.Kind() == reflect.Slice && rv.IsNil() {
				return nil, fmt.Errorf("exec: argv slice cannot be nil")
			}
			n := rv.Len()
			if n == 0 {
				return nil, fmt.Errorf("exec: argv slice cannot be empty")
			}
			argv := make([]string, n)
			for i := range n {
				s, err := stringifyExecArg(i, rv.Index(i).Interface())
				if err != nil {
					return nil, err
				}
				argv[i] = s
			}
			if err := validateExecExecutableArg(argv[0]); err != nil {
				return nil, err
			}
			return argv, nil
		}
	}

	argv := make([]string, len(args))
	for i, a := range args {
		s, err := stringifyExecArg(i, a)
		if err != nil {
			return nil, err
		}
		argv[i] = s
	}
	if err := validateExecExecutableArg(argv[0]); err != nil {
		return nil, err
	}
	return argv, nil
}

func stringifyExecArg(idx int, v any) (string, error) {
	if v == nil {
		return "", fmt.Errorf("exec: argument %d cannot be nil", idx)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map, reflect.Func, reflect.Chan:
		return "", fmt.Errorf("exec: argument %d has unsupported type %T", idx, v)
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return "", fmt.Errorf("exec: argument %d cannot be nil", idx)
		}
	}
	s := fmt.Sprint(v)
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("exec: argument %d contains NUL byte", idx)
	}
	return s, nil
}

func validateExecExecutableArg(exe string) error {
	if exe == "" || exe == "." || exe == ".." || strings.ContainsAny(exe, "\r\n") {
		return fmt.Errorf("exec: invalid executable %q", exe)
	}
	return nil
}

func hasRelativePathSeparator(exe string) bool {
	if filepath.IsAbs(exe) {
		return false
	}
	return strings.ContainsRune(exe, '/') || strings.ContainsRune(exe, filepath.Separator)
}

func isValidAllowEntrySyntax(entry string) bool {
	if strings.TrimSpace(entry) == "" || entry != strings.TrimSpace(entry) {
		return false
	}
	if strings.ContainsRune(entry, 0) || strings.ContainsAny(entry, "\r\n") {
		return false
	}
	if strings.ContainsAny(entry, "*?[") || entry == "." || entry == ".." {
		return false
	}
	if hasRelativePathSeparator(entry) {
		return false
	}
	return true
}

func resolveAllowEntry(entry string) (resolved string, clean string, err error) {
	if filepath.IsAbs(entry) {
		return canonicalizeExecPath(entry)
	}
	looked, err := osexec.LookPath(entry)
	if err != nil {
		return "", "", err
	}
	return canonicalizeExecPath(looked)
}

func canonicalizeExecPath(p string) (resolved string, clean string, err error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", "", err
	}
	clean = filepath.Clean(abs)
	eval, evalErr := filepath.EvalSymlinks(clean)
	if evalErr == nil {
		return filepath.Clean(eval), clean, nil
	}
	return clean, clean, nil
}

func sameExecutablePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func expandExecCwd(cwd string) string {
	if cwd == "~" {
		if home, err := userHomeDir(); err == nil && home != "" {
			return home
		}
		return cwd
	}
	return expandPath(cwd, "")
}

func buildExecChildEnv(inheritEnv bool, overrides map[string]string) []string {
	envMap := make(map[string]string)
	if inheritEnv {
		for k, v := range getParentEnv() {
			if isStrippedInheritedEnvVar(k) {
				continue
			}
			envMap[k] = v
		}
	} else {
		envMap["PATH"] = defaultExecPath()
		if home, err := userHomeDir(); err == nil && home != "" {
			envMap["HOME"] = home
		}
	}

	for k, v := range overrides {
		if k == "" || strings.ContainsRune(k, '=') || strings.ContainsRune(k, 0) || strings.ContainsAny(k, "\r\n") || strings.ContainsRune(v, 0) {
			continue
		}
		envMap[k] = v
	}

	return formatEnvMap(envMap)
}

func isStrippedInheritedEnvVar(key string) bool {
	upper := strings.ToUpper(key)
	if strings.HasPrefix(upper, "CLOAKENV_") {
		return true
	}
	return strippedInheritedEnvExact[upper]
}

func defaultExecPath() string {
	if runtime.GOOS == "windows" {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot != "" {
			return filepath.Join(sysRoot, "System32")
		}
		return `C:\Windows\System32`
	}
	return "/usr/local/bin:/usr/bin:/bin"
}
