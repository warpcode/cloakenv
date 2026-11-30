package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	texttemplate "text/template"

	"github.com/warpcode/cloakenv/internal/audit"
	"github.com/warpcode/cloakenv/internal/config"
	"github.com/warpcode/cloakenv/internal/provider"
)

// ExecPreviewSentinel is the deterministic placeholder returned by `exec` in
// preview modes (`cloakenv inspect` and `cloakenv run --dry-run`) without
// spawning external binaries.
const ExecPreviewSentinel = "<REDACTED:exec>"

var (
	errResolutionCycle = errors.New("resolution cycle detected")
	errResolutionDepth = errors.New("resolution depth exceeded")
)

var disallowedPureContextFuncs = []string{
	"exec",
	"resolveEnv",
	"resolveVault",
	"resolveTemplate",
}

// ResolutionTraceStep records a single non-secret dynamic reference resolution event.
type ResolutionTraceStep struct {
	Kind  string `json:"kind" yaml:"kind"`
	Name  string `json:"name" yaml:"name"`
	Query string `json:"query,omitempty" yaml:"query,omitempty"`
	Depth int    `json:"depth" yaml:"depth"`
	Via   string `json:"via,omitempty" yaml:"via,omitempty"`
}

type execMemoEntry struct {
	done   chan struct{}
	result string
	err    error
}

type envMemoEntry struct {
	done   chan struct{}
	result map[string]string
	err    error
}

type vaultMemoEntry struct {
	done   chan struct{}
	result []map[string]any
	err    error
}

type vaultRawMemoEntry struct {
	done    chan struct{}
	entries []SourceEntry
	err     error
}

type templateMemoEntry struct {
	done   chan struct{}
	result string
	err    error
}

type resolveFrame struct {
	kind    string
	name    string
	dynamic bool
}

// ResolveStack tracks active resource resolution frames within a TemplateSession
// for O(1) cycle detection and bounded recursion depth.
type ResolveStack struct {
	frames       []resolveFrame
	inStack      map[string]int
	maxDepth     int
	dynamicDepth int
}

func newResolveStack(maxDepth int) *ResolveStack {
	if maxDepth <= 0 {
		maxDepth = config.DefaultDynamicRefsMaxDepth
	}
	return &ResolveStack{
		inStack:  make(map[string]int),
		maxDepth: maxDepth,
	}
}

func resolveNodeID(kind, name string) string {
	return kind + ":" + name
}

func formatResolveNode(kind, name string) string {
	return fmt.Sprintf("%s %q", kind, name)
}

func (rs *ResolveStack) push(kind, name string, dynamic bool) (int, error) {
	id := resolveNodeID(kind, name)
	if rs.inStack[id] > 0 {
		chain := make([]string, 0, len(rs.frames)+1)
		for _, f := range rs.frames {
			chain = append(chain, formatResolveNode(f.kind, f.name))
		}
		chain = append(chain, formatResolveNode(kind, name))
		return 0, fmt.Errorf("%w: %s", errResolutionCycle, strings.Join(chain, " -> "))
	}
	if dynamic && rs.dynamicDepth+1 > rs.maxDepth {
		return 0, fmt.Errorf("%w (%d) at %s", errResolutionDepth, rs.maxDepth, formatResolveNode(kind, name))
	}
	rs.frames = append(rs.frames, resolveFrame{kind: kind, name: name, dynamic: dynamic})
	rs.inStack[id]++
	if dynamic {
		rs.dynamicDepth++
	}
	return rs.dynamicDepth, nil
}

func (rs *ResolveStack) pop(kind, name string) {
	id := resolveNodeID(kind, name)
	for i := len(rs.frames) - 1; i >= 0; i-- {
		if rs.frames[i].kind == kind && rs.frames[i].name == name {
			if rs.frames[i].dynamic && rs.dynamicDepth > 0 {
				rs.dynamicDepth--
			}
			rs.frames = slices.Delete(rs.frames, i, i+1)
			if rs.inStack[id] > 1 {
				rs.inStack[id]--
			} else {
				delete(rs.inStack, id)
			}
			return
		}
	}
}

func (rs *ResolveStack) callerLabel() string {
	if len(rs.frames) == 0 {
		return "autoload"
	}
	top := rs.frames[len(rs.frames)-1]
	return formatResolveNode(top.kind, top.name)
}

type dynamicRefBackend struct {
	cfg       *config.Config
	fetcher   VaultEntryFetcher
	rules     *RuleEngine
	envs      *EnvsBuilder
	templates *TemplatesRenderer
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
	ctx              context.Context
	exec             *ExecRunner
	preview          bool
	audit            *audit.Logger
	backend          dynamicRefBackend
	memoMu           sync.Mutex
	memo             map[string]*execMemoEntry
	envMemo          map[string]*envMemoEntry
	vaultMemo        map[string]*vaultMemoEntry
	vaultRawMemo     map[string]*vaultRawMemoEntry
	templateMemo     map[string]*templateMemoEntry
	templateFileMemo map[string]*templateMemoEntry
	stackMu          sync.Mutex
	stack            *ResolveStack
	traceMu          sync.Mutex
	trace            []ResolutionTraceStep
	dynSources       []MatchedEntrySummary
	secrets          *SecretCollector
	warnMu           sync.Mutex
	warnings         []string
}

// NewTemplateSession constructs a fresh per-resolution TemplateSession.
func NewTemplateSession(ctx context.Context, execRunner *ExecRunner, preview bool, auditLogger *audit.Logger) *TemplateSession {
	if ctx == nil {
		ctx = context.Background()
	}
	return &TemplateSession{
		ctx:              ctx,
		exec:             execRunner,
		preview:          preview,
		audit:            auditLogger,
		memo:             make(map[string]*execMemoEntry),
		envMemo:          make(map[string]*envMemoEntry),
		vaultMemo:        make(map[string]*vaultMemoEntry),
		vaultRawMemo:     make(map[string]*vaultRawMemoEntry),
		templateMemo:     make(map[string]*templateMemoEntry),
		templateFileMemo: make(map[string]*templateMemoEntry),
		stack:            newResolveStack(config.DefaultDynamicRefsMaxDepth),
		secrets:          NewSecretCollector(),
	}
}

func (s *TemplateSession) bindBackend(b dynamicRefBackend) {
	if s == nil {
		return
	}
	if s.backend.cfg == nil && b.cfg != nil {
		s.backend.cfg = b.cfg
		maxDepth := b.cfg.Templating.DynamicRefs.EffectiveMaxDepth()
		s.stackMu.Lock()
		if s.stack == nil {
			s.stack = newResolveStack(maxDepth)
		} else if maxDepth > 0 {
			s.stack.maxDepth = maxDepth
		}
		s.stackMu.Unlock()
	}
	if s.backend.fetcher == nil && b.fetcher != nil {
		s.backend.fetcher = b.fetcher
	}
	if s.backend.rules == nil && b.rules != nil {
		s.backend.rules = b.rules
	}
	if s.backend.envs == nil && b.envs != nil {
		s.backend.envs = b.envs
	}
	if s.backend.templates == nil && b.templates != nil {
		s.backend.templates = b.templates
	}
}

// Close clears per-session memoization caches and temporary resolved maps when
// the resolution session ends, while intentionally retaining SecretCollector so
// downstream MaskSecrets continues masking child output.
func (s *TemplateSession) Close() {
	if s == nil {
		return
	}
	s.memoMu.Lock()
	defer s.memoMu.Unlock()

	clear(s.memo)
	for _, entry := range s.envMemo {
		if entry != nil && entry.result != nil {
			clear(entry.result)
			entry.result = nil
		}
	}
	clear(s.envMemo)
	for _, entry := range s.vaultMemo {
		if entry != nil {
			for _, m := range entry.result {
				clear(m)
			}
			entry.result = nil
		}
	}
	clear(s.vaultMemo)
	for _, entry := range s.vaultRawMemo {
		if entry != nil {
			for _, src := range entry.entries {
				clear(src.Raw)
			}
			entry.entries = nil
		}
	}
	clear(s.vaultRawMemo)
	clear(s.templateMemo)
	clear(s.templateFileMemo)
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

// ResolutionTrace returns a snapshot copy of dynamic reference trace steps recorded in this session.
func (s *TemplateSession) ResolutionTrace() []ResolutionTraceStep {
	if s == nil {
		return nil
	}
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	return slices.Clone(s.trace)
}

// DynamicSources returns a snapshot copy of dynamically resolved source summaries recorded in this session.
func (s *TemplateSession) DynamicSources() []MatchedEntrySummary {
	if s == nil {
		return nil
	}
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	return slices.Clone(s.dynSources)
}

func (s *TemplateSession) recordTraceStep(step ResolutionTraceStep) {
	if s == nil {
		return
	}
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	s.trace = append(s.trace, step)
}

func (s *TemplateSession) appendDynamicSources(sources []MatchedEntrySummary) {
	if s == nil || len(sources) == 0 {
		return
	}
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	s.dynSources = append(s.dynSources, sources...)
}

func (s *TemplateSession) pushFrame(kind, name string, dynamic bool) (int, string, error) {
	if s == nil {
		return 0, "", nil
	}
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	if s.stack == nil {
		s.stack = newResolveStack(config.DefaultDynamicRefsMaxDepth)
	}
	via := s.stack.callerLabel()
	depth, err := s.stack.push(kind, name, dynamic)
	return depth, via, err
}

func (s *TemplateSession) popFrame(kind, name string) {
	if s == nil {
		return
	}
	s.stackMu.Lock()
	defer s.stackMu.Unlock()
	if s.stack != nil {
		s.stack.pop(kind, name)
	}
}

// Funcs returns a Go text/template FuncMap bound to this session.
// When allowImpure is false, `exec` and dynamic references fail with a context-specific error.
func (s *TemplateSession) Funcs(allowImpure bool, contextLabel string) texttemplate.FuncMap {
	funcs := ruleTemplateFuncs()
	if !allowImpure {
		funcs["exec"] = func(args ...any) (string, error) {
			return "", fmt.Errorf("exec is not allowed in %s context", contextLabel)
		}
		funcs["resolveEnv"] = func(name any) (map[string]string, error) {
			return nil, fmt.Errorf("resolveEnv is not allowed in %s context", contextLabel)
		}
		funcs["resolveVault"] = func(name any, query ...any) ([]map[string]any, error) {
			return nil, fmt.Errorf("resolveVault is not allowed in %s context", contextLabel)
		}
		funcs["resolveTemplate"] = func(name any) (string, error) {
			return "", fmt.Errorf("resolveTemplate is not allowed in %s context", contextLabel)
		}
		return funcs
	}
	funcs["exec"] = func(args ...any) (string, error) {
		if s == nil || s.exec == nil {
			return "", fmt.Errorf("exec is disabled (set exec.enabled: true to allow)")
		}
		return s.exec.Execute(s, args...)
	}
	funcs["resolveEnv"] = func(name any) (map[string]string, error) {
		return s.resolveEnv(name)
	}
	funcs["resolveVault"] = func(name any, query ...any) ([]map[string]any, error) {
		return s.resolveVault(name, query...)
	}
	funcs["resolveTemplate"] = func(name any) (string, error) {
		return s.resolveTemplate(name)
	}
	return funcs
}

func (s *TemplateSession) checkDynamicRefPolicy(kind, name string) error {
	if s == nil || s.backend.cfg == nil {
		return fmt.Errorf("dynamic template references are disabled (set templating.dynamic_refs.enabled: true to allow)")
	}
	policy := s.backend.cfg.Templating.DynamicRefs
	if !policy.Enabled {
		if kind == "vault" {
			s.logVaultAudit(name, "DENIED")
		}
		return fmt.Errorf("dynamic template references are disabled (set templating.dynamic_refs.enabled: true to allow)")
	}
	if policy.MaxDepth != nil && (*policy.MaxDepth < 1 || *policy.MaxDepth > config.MaxDynamicRefsMaxDepth) {
		return fmt.Errorf("invalid templating.dynamic_refs.max_depth: %d (must be between 1 and %d)", *policy.MaxDepth, config.MaxDynamicRefsMaxDepth)
	}

	var allowList []string
	var fnName, listName string
	switch kind {
	case "env":
		allowList = policy.Allow.Envs
		fnName = "resolveEnv"
		listName = "envs"
	case "vault":
		allowList = policy.Allow.Vaults
		fnName = "resolveVault"
		listName = "vaults"
	case "template":
		allowList = policy.Allow.Templates
		fnName = "resolveTemplate"
		listName = "templates"
	default:
		return fmt.Errorf("unsupported dynamic reference kind %q", kind)
	}

	for _, allowed := range allowList {
		if allowed == "*" || allowed == name {
			return nil
		}
	}
	if kind == "vault" {
		s.logVaultAudit(name, "DENIED")
	}
	return fmt.Errorf("%s: %s %q is not in templating.dynamic_refs.allow.%s", fnName, kind, name, listName)
}

func (s *TemplateSession) logVaultAudit(vaultName, outcome string) {
	if s == nil || s.audit == nil || vaultName == "" {
		return
	}
	_ = s.audit.Log(vaultName+"://", outcome)
}

func parseDynamicResourceName(fnName, kind string, raw any) (string, error) {
	name, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s: %s name must be a string, got %T", fnName, kind, raw)
	}
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%s: %s name cannot be empty", fnName, kind)
	}
	return name, nil
}

func (s *TemplateSession) resolveEnv(rawName any) (map[string]string, error) {
	name, err := parseDynamicResourceName("resolveEnv", "env", rawName)
	if err != nil {
		return nil, err
	}
	if err := s.checkDynamicRefPolicy("env", name); err != nil {
		return nil, err
	}

	depth, via, err := s.pushFrame("env", name, true)
	if err != nil {
		return nil, err
	}
	defer s.popFrame("env", name)

	s.memoMu.Lock()
	if existing, ok := s.envMemo[name]; ok {
		s.memoMu.Unlock()
		select {
		case <-existing.done:
			if existing.err != nil {
				return nil, existing.err
			}
			return maps.Clone(existing.result), nil
		case <-s.Context().Done():
			return nil, fmt.Errorf("resolveEnv %q: canceled: %w", name, s.Context().Err())
		}
	}
	entry := &envMemoEntry{done: make(chan struct{})}
	s.envMemo[name] = entry
	s.memoMu.Unlock()

	var resolved map[string]string
	var resolveErr error
	defer func() {
		entry.result = resolved
		entry.err = resolveErr
		if resolveErr != nil && (errors.Is(resolveErr, errResolutionCycle) || errors.Is(resolveErr, errResolutionDepth)) {
			s.memoMu.Lock()
			if s.envMemo[name] == entry {
				delete(s.envMemo, name)
			}
			s.memoMu.Unlock()
		}
		close(entry.done)
	}()

	eb := s.backend.envs
	if eb == nil && s.backend.cfg != nil && s.backend.fetcher != nil {
		eb = NewEnvsBuilderWithFetcher(s.backend.cfg, s.backend.fetcher, s.backend.rules)
		eb.auditLogger = s.audit
		eb.templates = s.backend.templates
	}
	if eb == nil {
		resolveErr = fmt.Errorf("resolveEnv %q: envs builder is not configured", name)
		return nil, resolveErr
	}

	s.recordTraceStep(ResolutionTraceStep{
		Kind:  "env",
		Name:  name,
		Depth: depth,
		Via:   via,
	})

	res, directSources, buildErr := eb.buildDetailedInternal(s, name, true)
	if buildErr != nil {
		resolveErr = buildErr
		return nil, resolveErr
	}

	envLabel := formatResolveNode("env", name)
	for i := range directSources {
		if directSources[i].Via == "" {
			directSources[i].Via = envLabel
		}
	}
	s.appendDynamicSources(directSources)

	for _, v := range res.Env {
		if v != "" && (!s.Preview() || !strings.Contains(v, ExecPreviewSentinel)) {
			s.AddSecret(v)
		}
	}

	resolved = maps.Clone(res.Env)
	return maps.Clone(resolved), nil
}

func (s *TemplateSession) resolveTemplate(rawName any) (string, error) {
	name, err := parseDynamicResourceName("resolveTemplate", "template", rawName)
	if err != nil {
		return "", err
	}
	if err := s.checkDynamicRefPolicy("template", name); err != nil {
		return "", err
	}

	depth, via, err := s.pushFrame("template", name, true)
	if err != nil {
		return "", err
	}
	defer s.popFrame("template", name)

	s.memoMu.Lock()
	if existing, ok := s.templateMemo[name]; ok {
		s.memoMu.Unlock()
		select {
		case <-existing.done:
			return existing.result, existing.err
		case <-s.Context().Done():
			return "", fmt.Errorf("resolveTemplate %q: canceled: %w", name, s.Context().Err())
		}
	}
	entry := &templateMemoEntry{done: make(chan struct{})}
	s.templateMemo[name] = entry
	s.memoMu.Unlock()

	var rendered string
	var renderErr error
	defer func() {
		entry.result = rendered
		entry.err = renderErr
		if renderErr != nil && (errors.Is(renderErr, errResolutionCycle) || errors.Is(renderErr, errResolutionDepth)) {
			s.memoMu.Lock()
			if s.templateMemo[name] == entry {
				delete(s.templateMemo, name)
			}
			s.memoMu.Unlock()
		}
		close(entry.done)
	}()

	tr := s.backend.templates
	if tr == nil && s.backend.cfg != nil && s.backend.fetcher != nil {
		eb := s.backend.envs
		if eb == nil {
			eb = NewEnvsBuilderWithFetcher(s.backend.cfg, s.backend.fetcher, s.backend.rules)
			eb.auditLogger = s.audit
		}
		tr = NewTemplatesRendererWithFetcher(s.backend.cfg, s.backend.fetcher, s.backend.rules, eb)
		tr.auditLogger = s.audit
	}
	if tr == nil {
		renderErr = fmt.Errorf("resolveTemplate %q: templates renderer is not configured", name)
		return "", renderErr
	}

	s.recordTraceStep(ResolutionTraceStep{
		Kind:  "template",
		Name:  name,
		Depth: depth,
		Via:   via,
	})

	res, directSources, err := tr.renderDetailedInternal(s, name, true)
	if err != nil {
		renderErr = err
		return "", renderErr
	}

	tmplLabel := formatResolveNode("template", name)
	for i := range directSources {
		if directSources[i].Via == "" {
			directSources[i].Via = tmplLabel
		}
	}
	s.appendDynamicSources(directSources)

	if res.Content != "" && (!s.Preview() || !strings.Contains(res.Content, ExecPreviewSentinel)) {
		s.AddSecret(res.Content)
	}
	for _, entryMap := range res.Entries {
		for _, v := range entryMap {
			if v != "" && (!s.Preview() || !strings.Contains(v, ExecPreviewSentinel)) {
				s.AddSecret(v)
			}
		}
	}

	rendered = res.Content
	return rendered, nil
}

func (s *TemplateSession) resolveVault(rawName any, queryArgs ...any) ([]map[string]any, error) {
	name, err := parseDynamicResourceName("resolveVault", "vault", rawName)
	if err != nil {
		return nil, err
	}
	if len(queryArgs) > 1 {
		return nil, fmt.Errorf("resolveVault accepts 1 or 2 arguments (vault name and optional query), got %d", len(queryArgs)+1)
	}
	var query string
	if len(queryArgs) == 1 {
		q, ok := queryArgs[0].(string)
		if !ok {
			return nil, fmt.Errorf("resolveVault: query must be a string, got %T", queryArgs[0])
		}
		query = q
	}

	if err := s.checkDynamicRefPolicy("vault", name); err != nil {
		return nil, err
	}
	if err := validateQueryPredicatePurity(query); err != nil {
		return nil, fmt.Errorf("resolveVault %q: %w", name, err)
	}

	depth, via, err := s.pushFrame("vault", name, true)
	if err != nil {
		return nil, err
	}
	defer s.popFrame("vault", name)

	memoKey := fmt.Sprintf("%q:%q", name, query)
	s.memoMu.Lock()
	if existing, ok := s.vaultMemo[memoKey]; ok {
		s.memoMu.Unlock()
		select {
		case <-existing.done:
			if existing.err != nil {
				return nil, existing.err
			}
			return cloneRawEntries(existing.result), nil
		case <-s.Context().Done():
			return nil, fmt.Errorf("resolveVault %q: canceled: %w", name, s.Context().Err())
		}
	}
	entry := &vaultMemoEntry{done: make(chan struct{})}
	s.vaultMemo[memoKey] = entry
	s.memoMu.Unlock()

	var result []map[string]any
	var resolveErr error
	defer func() {
		entry.result = result
		entry.err = resolveErr
		close(entry.done)
	}()

	if s.backend.fetcher == nil {
		resolveErr = fmt.Errorf("resolveVault %q: entry fetcher is not configured", name)
		return nil, resolveErr
	}

	s.recordTraceStep(ResolutionTraceStep{
		Kind:  "vault",
		Name:  name,
		Query: query,
		Depth: depth,
		Via:   via,
	})

	rawEntries, fetchErr := s.fetchVaultEntries(s.Context(), s.backend.fetcher, name)
	if fetchErr != nil {
		resolveErr = fmt.Errorf("resolveVault %q: %w", name, fetchErr)
		return nil, resolveErr
	}

	matched := make([]SourceEntry, 0, len(rawEntries))
	for _, candidate := range rawEntries {
		ok, qErr := EvaluateQueryPredicate(query, candidate.Raw)
		if qErr != nil {
			resolveErr = fmt.Errorf("resolveVault %q: %w", name, qErr)
			return nil, resolveErr
		}
		if ok {
			matched = append(matched, candidate)
		}
	}

	slices.SortStableFunc(matched, func(a, b SourceEntry) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Title, b.Title),
			cmp.Compare(sourceEntryUUID(a), sourceEntryUUID(b)),
		)
	})

	out := make([]map[string]any, 0, len(matched))
	dynSummaries := make([]MatchedEntrySummary, 0, len(matched))
	for _, m := range matched {
		clonedRaw := cloneRawEntryMap(m.Raw)
		out = append(out, clonedRaw)
		dynSummaries = append(dynSummaries, MatchedEntrySummary{
			Vault: name,
			Path:  m.Path,
			Title: m.Title,
			Tags:  slices.Clone(m.Tags),
			Via:   via,
		})
	}
	s.appendDynamicSources(dynSummaries)

	result = cloneRawEntries(out)
	return out, nil
}

func (s *TemplateSession) fetchVaultEntries(ctx context.Context, fetcher VaultEntryFetcher, vaultName string) ([]SourceEntry, error) {
	if fetcher == nil {
		return nil, fmt.Errorf("entry fetcher is nil")
	}
	if s == nil {
		return fetcher.FetchEntries(ctx, vaultName)
	}
	if ctx == nil {
		ctx = s.Context()
	}

	s.memoMu.Lock()
	if existing, ok := s.vaultRawMemo[vaultName]; ok {
		s.memoMu.Unlock()
		select {
		case <-existing.done:
			return existing.entries, existing.err
		case <-ctx.Done():
			return nil, fmt.Errorf("vault %q fetch canceled: %w", vaultName, ctx.Err())
		}
	}
	entry := &vaultRawMemoEntry{done: make(chan struct{})}
	s.vaultRawMemo[vaultName] = entry
	s.memoMu.Unlock()

	entries, err := fetcher.FetchEntries(ctx, vaultName)
	if err == nil {
		cloned := make([]SourceEntry, len(entries))
		for i, e := range entries {
			cloned[i] = SourceEntry{
				Vault: e.Vault,
				Path:  e.Path,
				Title: e.Title,
				Tags:  slices.Clone(e.Tags),
				Raw:   cloneRawEntryMap(e.Raw),
			}
		}
		entries = cloned
	}
	entry.entries = entries
	entry.err = err
	close(entry.done)
	return entries, err
}

func (s *TemplateSession) readTemplateFile(expandedPath, templateName, displayPath string) (string, error) {
	if s == nil {
		data, err := os.ReadFile(expandedPath) //nolint:gosec // operator-configured template file path
		if err != nil {
			return "", fmt.Errorf("template %q: failed to read template path %q: %w", templateName, displayPath, err)
		}
		return string(data), nil
	}

	s.memoMu.Lock()
	if existing, ok := s.templateFileMemo[expandedPath]; ok {
		s.memoMu.Unlock()
		select {
		case <-existing.done:
			return existing.result, existing.err
		case <-s.Context().Done():
			return "", fmt.Errorf("template %q: canceled: %w", templateName, s.Context().Err())
		}
	}
	entry := &templateMemoEntry{done: make(chan struct{})}
	s.templateFileMemo[expandedPath] = entry
	s.memoMu.Unlock()

	data, readErr := os.ReadFile(expandedPath) //nolint:gosec // operator-configured template file path
	if readErr != nil {
		entry.err = fmt.Errorf("template %q: failed to read template path %q: %w", templateName, displayPath, readErr)
	} else {
		entry.result = string(data)
	}
	close(entry.done)
	return entry.result, entry.err
}

func cloneRawEntryMap(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = provider.CloneValue(v)
	}
	return out
}

func cloneRawEntries(entries []map[string]any) []map[string]any {
	if entries == nil {
		return nil
	}
	out := make([]map[string]any, len(entries))
	for i, m := range entries {
		out[i] = cloneRawEntryMap(m)
	}
	return out
}

func validateQueryPredicatePurity(query string) error {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	t, err := texttemplate.New("query").Funcs(ruleTemplateFuncs()).Option("missingkey=error").Parse(query)
	if err != nil {
		return fmt.Errorf("invalid query template: %w", err)
	}
	for _, fnName := range disallowedPureContextFuncs {
		if config.TemplateUsesFunc(t, fnName) {
			return fmt.Errorf("invalid query template: %s is not allowed in query context", fnName)
		}
	}
	return nil
}
