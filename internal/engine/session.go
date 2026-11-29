package engine

import (
	"context"
	"fmt"
	"slices"
	"sync"
	texttemplate "text/template"

	"github.com/warpcode/cloakenv/internal/audit"
)

// ExecPreviewSentinel is the deterministic placeholder returned by `exec` in
// preview modes (`cloakenv inspect` and `cloakenv run --dry-run`) without
// spawning external binaries.
const ExecPreviewSentinel = "<REDACTED:exec>"

type execMemoEntry struct {
	done   chan struct{}
	result string
	err    error
}

// SecretCollector collects non-empty secret strings produced during a single
// resolution session so they can be included in the runtime MaskTrie.
type SecretCollector struct {
	mu      sync.Mutex
	seen    map[string]struct{}
	secrets []string
}

// NewSecretCollector constructs an empty SecretCollector.
func NewSecretCollector() *SecretCollector {
	return &SecretCollector{
		seen: make(map[string]struct{}),
	}
}

// Add records a secret string if non-empty and not already present.
func (c *SecretCollector) Add(secret string) {
	if c == nil || secret == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.seen[secret]; exists {
		return
	}
	c.seen[secret] = struct{}{}
	c.secrets = append(c.secrets, secret)
}

// Secrets returns a snapshot slice of collected secrets in insertion order.
func (c *SecretCollector) Secrets() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.secrets)
}

// TemplateSession carries per-resolution execution state across RuleEngine,
// EnvsBuilder, TemplatesRenderer, and EnvBuilder without storing request state
// on shared structs or package globals.
type TemplateSession struct {
	ctx      context.Context
	exec     *ExecRunner
	preview  bool
	audit    *audit.Logger
	memoMu   sync.Mutex
	memo     map[string]*execMemoEntry
	secrets  *SecretCollector
	warnMu   sync.Mutex
	warnings []string
}

// NewTemplateSession constructs a fresh per-resolution TemplateSession.
func NewTemplateSession(ctx context.Context, execRunner *ExecRunner, preview bool, auditLogger *audit.Logger) *TemplateSession {
	if ctx == nil {
		ctx = context.Background()
	}
	return &TemplateSession{
		ctx:     ctx,
		exec:    execRunner,
		preview: preview,
		audit:   auditLogger,
		memo:    make(map[string]*execMemoEntry),
		secrets: NewSecretCollector(),
	}
}

// Context returns the session context.
func (s *TemplateSession) Context() context.Context {
	if s == nil || s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// Preview reports whether this session is running in side-effect-free preview mode.
func (s *TemplateSession) Preview() bool {
	return s != nil && s.preview
}

// AddSecret records a secret value in the session's SecretCollector.
func (s *TemplateSession) AddSecret(secret string) {
	if s == nil || s.secrets == nil {
		return
	}
	s.secrets.Add(secret)
}

// Secrets returns all secret values collected during this session.
func (s *TemplateSession) Secrets() []string {
	if s == nil || s.secrets == nil {
		return nil
	}
	return s.secrets.Secrets()
}

// AddWarning records a non-secret operational warning for this session.
func (s *TemplateSession) AddWarning(warning string) {
	if s == nil || warning == "" {
		return
	}
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	if !slices.Contains(s.warnings, warning) {
		s.warnings = append(s.warnings, warning)
	}
}

// Warnings returns a copy of all warnings recorded during this session.
func (s *TemplateSession) Warnings() []string {
	if s == nil {
		return nil
	}
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	return slices.Clone(s.warnings)
}

// Funcs returns a Go text/template FuncMap bound to this session.
// When allowExec is false, `exec` fails with a context-specific error.
func (s *TemplateSession) Funcs(allowExec bool, contextLabel string) texttemplate.FuncMap {
	funcs := ruleTemplateFuncs()
	if !allowExec {
		funcs["exec"] = func(args ...any) (string, error) {
			return "", fmt.Errorf("exec is not allowed in %s context", contextLabel)
		}
		return funcs
	}
	funcs["exec"] = func(args ...any) (string, error) {
		if s == nil || s.exec == nil {
			return "", fmt.Errorf("exec is disabled (set exec.enabled: true to allow)")
		}
		return s.exec.Execute(s, args...)
	}
	return funcs
}
