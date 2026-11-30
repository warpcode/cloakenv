package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/warpcode/cloakenv/internal/audit"
	"github.com/warpcode/cloakenv/internal/config"
)

type countingVaultFetcher struct {
	mu     sync.Mutex
	vaults map[string][]SourceEntry
	errs   map[string]error
	calls  map[string]int
}

func newCountingVaultFetcher(vaults map[string][]SourceEntry) *countingVaultFetcher {
	return &countingVaultFetcher{
		vaults: vaults,
		errs:   make(map[string]error),
		calls:  make(map[string]int),
	}
}

func (f *countingVaultFetcher) FetchEntries(_ context.Context, vaultName string) ([]SourceEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[vaultName]++
	if err, ok := f.errs[vaultName]; ok {
		return nil, err
	}
	entries, ok := f.vaults[vaultName]
	if !ok {
		return nil, fmt.Errorf("vault %q not found", vaultName)
	}
	return entries, nil
}

func (f *countingVaultFetcher) CallCount(vaultName string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[vaultName]
}

func TestDynamicRefs_LazyLoadingAndPathDeferral(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()

	fetcher := newCountingVaultFetcher(map[string][]SourceEntry{
		"used_vault": {{
			Vault: "used_vault",
			Path:  "app/api",
			Title: "API",
			Tags:  []string{"prod"},
			Raw: map[string]any{
				"title":   "API",
				"path":    "app/api",
				"tags":    []string{"prod"},
				"API_KEY": "sk-lazy-123",
			},
		}},
		"unused_vault": {{
			Vault: "unused_vault",
			Path:  "unused",
			Title: "Unused",
			Raw:   map[string]any{"title": "Unused", "SECRET": "must-not-fetch"},
		}},
		"untaken_vault": {{
			Vault: "untaken_vault",
			Path:  "untaken",
			Title: "Untaken",
			Raw:   map[string]any{"title": "Untaken", "SECRET": "must-not-fetch-either"},
		}},
	})

	usedTplPath := filepath.Join(tempDir, "used.tmpl")
	if err := os.WriteFile(usedTplPath, []byte(`{{- $e := resolveEnv "used_env" -}}{{ $e.API_KEY }}`), 0o600); err != nil {
		t.Fatal(err)
	}
	missingTplPath := filepath.Join(tempDir, "missing.tmpl")

	yamlCfg := fmt.Sprintf(`
templating:
  dynamic_refs:
    enabled: true
    allow:
      envs: ["*"]
      templates: ["*"]
      vaults: ["*"]
envs:
  used_env:
    - vault: used_vault
      rules:
        - type: pass
          include: ["API_KEY"]
  unused_env:
    - vault: unused_vault
  untaken_env:
    - vault: untaken_vault
templates:
  used_tpl:
    driver: template
    path: %q
  missing_tpl:
    driver: template
    path: %q
  main:
    driver: template
    template: '{{ if true }}{{ resolveTemplate "used_tpl" }}{{ else }}{{ resolveEnv "untaken_env" }}{{ end }}'
  unused_tpl:
    driver: template
    template: '{{ resolveEnv "unused_env" }}'
`, usedTplPath, missingTplPath)

	cfgPath := filepath.Join(tempDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// config.Load must succeed even though missing_tpl points to a nonexistent file.
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load failed with lazy template paths: %v", err)
	}

	re := NewRuleEngine()
	eb := NewEnvsBuilderWithFetcher(cfg, fetcher, re)
	tr := NewTemplatesRendererWithFetcher(cfg, fetcher, re, eb)
	eb.templates = tr

	out, err := tr.Render(ctx, "main")
	if err != nil {
		t.Fatalf("Render(main) failed: %v", err)
	}
	if out != "sk-lazy-123" {
		t.Fatalf("got %q, want %q", out, "sk-lazy-123")
	}

	if got := fetcher.CallCount("used_vault"); got != 1 {
		t.Errorf("used_vault fetch count = %d, want 1", got)
	}
	if got := fetcher.CallCount("unused_vault"); got != 0 {
		t.Errorf("unused_vault fetch count = %d, want 0 (unreferenced resources must not be fetched)", got)
	}
	if got := fetcher.CallCount("untaken_vault"); got != 0 {
		t.Errorf("untaken_vault fetch count = %d, want 0 (untaken branch must not be fetched)", got)
	}

	// Missing template path fails at render time.
	if _, err := tr.Render(ctx, "missing_tpl"); err == nil || !strings.Contains(err.Error(), "failed to read template path") {
		t.Fatalf("expected missing_tpl render error, got %v", err)
	}
}

func TestDynamicRefs_ResolveFunctionsAndDynamicNames(t *testing.T) {
	ctx := context.Background()
	fetcher := newCountingVaultFetcher(map[string][]SourceEntry{
		"work": {
			{
				Vault: "work",
				Path:  "prod/db",
				Title: "Prod DB",
				Tags:  []string{"prod", "db"},
				Raw: map[string]any{
					"title":    "Prod DB",
					"path":     "prod/db",
					"tags":     []string{"prod", "db"},
					"password": "raw-db-password",
					"env_name": "app_env",
				},
			},
			{
				Vault: "work",
				Path:  "dev/db",
				Title: "Dev DB",
				Tags:  []string{"dev"},
				Raw: map[string]any{
					"title":    "Dev DB",
					"path":     "dev/db",
					"tags":     []string{"dev"},
					"password": "dev-password",
				},
			},
		},
	})

	cfg := &config.Config{
		Templating: config.TemplatingConfig{
			DynamicRefs: config.DynamicRefsConfig{
				Enabled: true,
				Allow: config.DynamicRefsAllowConfig{
					Envs:      []string{"app_env"},
					Templates: []string{"base_json"},
					Vaults:    []string{"work"},
				},
			},
		},
		Envs: map[string][]config.VaultSourceConfig{
			"app_env": {{
				Vault: "work",
				Query: `{{ hasTag "prod" .tags }}`,
				Rules: []config.RuleConfig{
					{Type: "pass", Include: []string{"password"}, KeyFormat: "env"},
				},
			}},
		},
		Templates: map[string]config.TemplateConfig{
			"base_json": {
				Driver: "json",
				Vaults: []config.VaultSourceConfig{{
					Vault: "work",
					Query: `{{ hasTag "prod" .tags }}`,
					Rules: []config.RuleConfig{{Type: "pass", Include: []string{"password"}, KeyFormat: "snake"}},
				}},
			},
			"compose": {
				Driver: "template",
				Vaults: []config.VaultSourceConfig{{
					Vault: "work",
					Query: `{{ hasTag "prod" .tags }}`,
					Rules: []config.RuleConfig{{Type: "pass", Include: []string{"env_name"}, KeyFormat: "none"}},
				}},
				Template: `{{- $entry := index .entries 0 -}}
{{- $dynEnv := resolveEnv $entry.env_name -}}
{{- $rawEntries := resolveVault "work" "{{ hasTag \"prod\" .tags }}" -}}
{{- $firstRaw := index $rawEntries 0 -}}
{{- $tpl := resolveTemplate "base_json" -}}
env={{ $dynEnv.PASSWORD }}|raw={{ $firstRaw.title }}:{{ $firstRaw.password }}|tpl={{ (index (fromJSON $tpl) 0).password }}`,
			},
			"bad_empty_name": {
				Driver:   "template",
				Template: `{{ resolveEnv "" }}`,
			},
			"bad_int_name": {
				Driver:   "template",
				Template: `{{ resolveTemplate 123 }}`,
			},
			"bad_vault_query_type": {
				Driver:   "template",
				Template: `{{ resolveVault "work" 42 }}`,
			},
		},
	}

	re := NewRuleEngine()
	eb := NewEnvsBuilderWithFetcher(cfg, fetcher, re)
	tr := NewTemplatesRendererWithFetcher(cfg, fetcher, re, eb)
	eb.templates = tr

	res, err := tr.RenderDetailed(ctx, "compose")
	if err != nil {
		t.Fatalf("RenderDetailed(compose) failed: %v", err)
	}
	want := "env=raw-db-password|raw=Prod DB:raw-db-password|tpl=raw-db-password"
	if res.Content != want {
		t.Fatalf("got %q, want %q", res.Content, want)
	}
	if len(res.ResolutionTrace) != 3 {
		t.Fatalf("expected 3 trace steps, got %+v", res.ResolutionTrace)
	}
	if res.ResolutionTrace[0].Kind != "env" || res.ResolutionTrace[0].Name != "app_env" || res.ResolutionTrace[0].Via != `template "compose"` {
		t.Errorf("unexpected trace[0]: %+v", res.ResolutionTrace[0])
	}
	if res.ResolutionTrace[1].Kind != "vault" || res.ResolutionTrace[1].Query != `{{ hasTag "prod" .tags }}` {
		t.Errorf("unexpected trace[1]: %+v", res.ResolutionTrace[1])
	}
	if res.ResolutionTrace[2].Kind != "template" || res.ResolutionTrace[2].Name != "base_json" {
		t.Errorf("unexpected trace[2]: %+v", res.ResolutionTrace[2])
	}

	// Verify Via labels on dynamically fetched Sources
	var vias []string
	for _, s := range res.Sources {
		if s.Via != "" {
			vias = append(vias, s.Via)
		}
	}
	for _, wantVia := range []string{`env "app_env"`, `template "compose"`, `template "base_json"`} {
		if !slices.Contains(vias, wantVia) {
			t.Errorf("expected Via %q in Sources, got %v", wantVia, vias)
		}
	}

	// Error cases for invalid dynamic names
	if _, err := tr.Render(ctx, "bad_empty_name"); err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Errorf("expected empty name error, got %v", err)
	}
	if _, err := tr.Render(ctx, "bad_int_name"); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Errorf("expected non-string name error, got %v", err)
	}
	if _, err := tr.Render(ctx, "bad_vault_query_type"); err == nil || !strings.Contains(err.Error(), "query must be a string") {
		t.Errorf("expected non-string query error, got %v", err)
	}
}

func TestDynamicRefs_MemoizationAndErrorMemoization(t *testing.T) {
	ctx := context.Background()
	fetcher := newCountingVaultFetcher(map[string][]SourceEntry{
		"work": {{
			Vault: "work",
			Path:  "a",
			Title: "A",
			Tags:  []string{"prod"},
			Raw:   map[string]any{"title": "A", "tags": []string{"prod"}, "KEY": "val"},
		}},
	})
	fetcher.errs["broken"] = errors.New("vault backend offline")

	cfg := &config.Config{
		Templating: config.TemplatingConfig{
			DynamicRefs: config.DynamicRefsConfig{
				Enabled: true,
				Allow: config.DynamicRefsAllowConfig{
					Envs:      []string{"*"},
					Templates: []string{"*"},
					Vaults:    []string{"*"},
				},
			},
		},
		Envs: map[string][]config.VaultSourceConfig{
			"good_env": {{Vault: "work"}},
			"bad_env":  {{Vault: "broken"}},
		},
		Templates: map[string]config.TemplateConfig{
			"sub": {
				Driver:   "template",
				Template: `{{ (resolveEnv "good_env").KEY }}`,
			},
			"repeat": {
				Driver: "template",
				Template: `{{- $a := resolveEnv "good_env" -}}
{{- $b := resolveEnv "good_env" -}}
{{- $v1 := resolveVault "work" "{{ hasTag \"prod\" .tags }}" -}}
{{- $v2 := resolveVault "work" "{{ hasTag \"prod\" .tags }}" -}}
{{- $v3 := resolveVault "work" -}}
{{- $t1 := resolveTemplate "sub" -}}
{{- $t2 := resolveTemplate "sub" -}}
{{ $a.KEY }}-{{ $b.KEY }}-{{ len $v1 }}-{{ len $v2 }}-{{ len $v3 }}-{{ $t1 }}-{{ $t2 }}`,
			},
		},
	}

	re := NewRuleEngine()
	eb := NewEnvsBuilderWithFetcher(cfg, fetcher, re)
	tr := NewTemplatesRendererWithFetcher(cfg, fetcher, re, eb)
	eb.templates = tr

	out, err := tr.Render(ctx, "repeat")
	if err != nil {
		t.Fatalf("Render(repeat) failed: %v", err)
	}
	if out != "val-val-1-1-1-val-val" {
		t.Fatalf("unexpected output: %q", out)
	}
	if got := fetcher.CallCount("work"); got != 1 {
		t.Fatalf("expected work vault to be fetched exactly once per session, got %d", got)
	}

	// Verify defensive clone: mutating returned resolveVault/resolveEnv map does not mutate memo cache.
	s := NewTemplateSession(ctx, nil, false, nil)
	defer s.Close()
	s.bindBackend(dynamicRefBackend{cfg: cfg, fetcher: fetcher, rules: re, envs: eb, templates: tr})
	v1, err := s.resolveVault("work")
	if err != nil {
		t.Fatalf("resolveVault failed: %v", err)
	}
	v1[0]["KEY"] = "mutated"
	v2, err := s.resolveVault("work")
	if err != nil {
		t.Fatalf("second resolveVault failed: %v", err)
	}
	if v2[0]["KEY"] != "val" {
		t.Fatalf("memoized vault entry mutated across calls: got %v", v2[0]["KEY"])
	}

	// Verify error memoization on repeated calls within the same session.
	_, err1 := s.resolveEnv("bad_env")
	_, err2 := s.resolveEnv("bad_env")
	if err1 == nil || err2 == nil || err1.Error() != err2.Error() {
		t.Fatalf("expected identical memoized errors, got err1=%v err2=%v", err1, err2)
	}
	if got := fetcher.CallCount("broken"); got != 1 {
		t.Fatalf("expected broken vault to be fetched once (error memoized), got %d", got)
	}

	// Verify new public call gets a fresh session (no cross-run cache):
	// Render #1 (1) + explicit session s (1) + Render #2 (1) = 3 total fetches.
	if _, err := tr.Render(ctx, "repeat"); err != nil {
		t.Fatalf("second Render(repeat) failed: %v", err)
	}
	if got := fetcher.CallCount("work"); got != 3 {
		t.Fatalf("expected work vault to be fetched once per session (3 total), got %d", got)
	}
}

func TestDynamicRefs_CycleMatrixAndDepthLimit(t *testing.T) {
	ctx := context.Background()
	secretVal := "TOP_SECRET_MUST_NOT_APPEAR_IN_CYCLE_ERR"
	fetcher := newCountingVaultFetcher(map[string][]SourceEntry{
		"work": {{
			Vault: "work",
			Path:  "s",
			Title: "S",
			Raw:   map[string]any{"title": "S", "SECRET": secretVal},
		}},
	})

	baseCfg := func(maxDepth int) *config.Config {
		return &config.Config{
			Templating: config.TemplatingConfig{
				DynamicRefs: config.DynamicRefsConfig{
					Enabled: true,
					Allow: config.DynamicRefsAllowConfig{
						Envs:      []string{"*"},
						Templates: []string{"*"},
						Vaults:    []string{"*"},
					},
					MaxDepth: &maxDepth,
				},
			},
			Envs: map[string][]config.VaultSourceConfig{
				"env_a": {{
					Vault: "work",
					Rules: []config.RuleConfig{
						{Type: "pass", Include: []string{"SECRET"}},
						{Type: "set", Values: map[string]string{"T": `{{ resolveTemplate "tpl_b" }}`}},
					},
				}},
				"env_b": {{
					Vault: "work",
					Rules: []config.RuleConfig{
						{Type: "pass", Include: []string{"SECRET"}},
						{Type: "set", Values: map[string]string{"T": `{{ resolveTemplate "tpl_a" }}`}},
					},
				}},
				"env_dot": {{
					Vault: "work",
					Rules: []config.RuleConfig{
						{Type: "set", Values: map[string]string{"T": `{{ resolveTemplate "dot_cycle" }}`}},
					},
				}},
			},
			Templates: map[string]config.TemplateConfig{
				"self": {
					Driver:   "template",
					Template: `{{ resolveTemplate "self" }}`,
				},
				"two_a": {
					Driver:   "template",
					Template: `{{ resolveTemplate "two_b" }}`,
				},
				"two_b": {
					Driver:   "template",
					Template: `{{ resolveTemplate "two_a" }}`,
				},
				"three_a": {
					Driver:   "template",
					Template: `{{ resolveTemplate "three_b" }}`,
				},
				"three_b": {
					Driver:   "template",
					Template: `{{ resolveTemplate "three_c" }}`,
				},
				"three_c": {
					Driver:   "template",
					Template: `{{ resolveTemplate "three_a" }}`,
				},
				"tpl_a": {
					Driver:   "template",
					Template: `{{ (resolveEnv "env_b").T }}`,
				},
				"tpl_b": {
					Driver:   "template",
					Template: `{{ (resolveEnv "env_a").T }}`,
				},
				"dot_cycle": {
					Driver:  "dotenv",
					FromEnv: "env_dot",
				},
				"d1": {Driver: "template", Template: `{{ resolveTemplate "d2" }}`},
				"d2": {Driver: "template", Template: `{{ resolveTemplate "d3" }}`},
				"d3": {Driver: "template", Template: `ok`},
			},
		}
	}

	cfg := baseCfg(32)
	re := NewRuleEngine()
	eb := NewEnvsBuilderWithFetcher(cfg, fetcher, re)
	tr := NewTemplatesRendererWithFetcher(cfg, fetcher, re, eb)
	eb.templates = tr

	cycleCases := []struct {
		name      string
		run       func() error
		wantChain string
	}{
		{
			name:      "self cycle",
			run:       func() error { _, err := tr.Render(ctx, "self"); return err },
			wantChain: `resolution cycle detected: template "self" -> template "self"`,
		},
		{
			name:      "two-node cycle",
			run:       func() error { _, err := tr.Render(ctx, "two_a"); return err },
			wantChain: `resolution cycle detected: template "two_a" -> template "two_b" -> template "two_a"`,
		},
		{
			name:      "three-node cycle",
			run:       func() error { _, err := tr.Render(ctx, "three_a"); return err },
			wantChain: `resolution cycle detected: template "three_a" -> template "three_b" -> template "three_c" -> template "three_a"`,
		},
		{
			name:      "cross-kind template -> env -> template",
			run:       func() error { _, err := tr.Render(ctx, "tpl_a"); return err },
			wantChain: `resolution cycle detected: template "tpl_a" -> env "env_b" -> template "tpl_a"`,
		},
		{
			name:      "cross-kind env -> template -> env",
			run:       func() error { _, err := eb.Build(ctx, "env_a"); return err },
			wantChain: `resolution cycle detected: env "env_a" -> template "tpl_b" -> env "env_a"`,
		},
		{
			name:      "cross-kind dotenv from_env -> env -> template",
			run:       func() error { _, err := tr.Render(ctx, "dot_cycle"); return err },
			wantChain: `resolution cycle detected: template "dot_cycle" -> env "env_dot" -> template "dot_cycle"`,
		},
	}

	for _, tc := range cycleCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil {
				t.Fatalf("expected cycle error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantChain) {
				t.Errorf("got error %q, want substring %q", err.Error(), tc.wantChain)
			}
			if strings.Contains(err.Error(), secretVal) {
				t.Fatalf("SECURITY LEAK: cycle error contained secret value: %v", err)
			}
		})
	}

	// Depth limit = 1 allows 1 hop (d2 -> d3), fails at 2 hops (d1 -> d2 -> d3).
	cfgDepth1 := baseCfg(1)
	eb1 := NewEnvsBuilderWithFetcher(cfgDepth1, fetcher, re)
	tr1 := NewTemplatesRendererWithFetcher(cfgDepth1, fetcher, re, eb1)
	eb1.templates = tr1
	if out, err := tr1.Render(ctx, "d2"); err != nil || out != "ok" {
		t.Fatalf("expected 1-hop depth=1 to succeed, got out=%q err=%v", out, err)
	}
	if _, err := tr1.Render(ctx, "d1"); err == nil || !strings.Contains(err.Error(), `resolution depth exceeded (1) at template "d3"`) {
		t.Fatalf("expected depth exceeded error at d3, got %v", err)
	}

	// Depth limit = 32 default: chain of 32 dynamic hops succeeds, 33rd fails.
	chainCfg := &config.Config{
		Templating: config.TemplatingConfig{
			DynamicRefs: config.DynamicRefsConfig{
				Enabled: true,
				Allow: config.DynamicRefsAllowConfig{
					Templates: []string{"*"},
				},
			},
		},
		Templates: make(map[string]config.TemplateConfig),
	}
	for i := range 34 {
		name := fmt.Sprintf("node_%d", i)
		if i == 33 {
			chainCfg.Templates[name] = config.TemplateConfig{Driver: "template", Template: "leaf"}
		} else {
			chainCfg.Templates[name] = config.TemplateConfig{
				Driver:   "template",
				Template: fmt.Sprintf(`{{ resolveTemplate "node_%d" }}`, i+1),
			}
		}
	}
	ebChain := NewEnvsBuilderWithFetcher(chainCfg, fetcher, re)
	trChain := NewTemplatesRendererWithFetcher(chainCfg, fetcher, re, ebChain)
	if out, err := trChain.Render(ctx, "node_1"); err != nil || out != "leaf" {
		t.Fatalf("expected 32-hop chain to succeed, got out=%q err=%v", out, err)
	}
	if _, err := trChain.Render(ctx, "node_0"); err == nil || !strings.Contains(err.Error(), `resolution depth exceeded (32) at template "node_33"`) {
		t.Fatalf("expected default depth 32 exceeded error, got %v", err)
	}
}

func TestDynamicRefs_SecurityPolicyAllowlistPurityAndAudit(t *testing.T) {
	ctx := context.Background()
	fetcher := newCountingVaultFetcher(map[string][]SourceEntry{
		"allowed_vault": {{
			Vault: "allowed_vault",
			Path:  "k",
			Title: "K",
			Raw:   map[string]any{"title": "K", "VAL": "secret-val"},
		}},
		"secret_vault": {{
			Vault: "secret_vault",
			Path:  "s",
			Title: "S",
			Raw:   map[string]any{"title": "S", "VAL": "forbidden-val"},
		}},
	})

	t.Run("disabled by default denies all resolvers", func(t *testing.T) {
		cfg := &config.Config{
			Envs: map[string][]config.VaultSourceConfig{"e": {{Vault: "allowed_vault"}}},
			Templates: map[string]config.TemplateConfig{
				"t_env":   {Driver: "template", Template: `{{ resolveEnv "e" }}`},
				"t_vault": {Driver: "template", Template: `{{ resolveVault "allowed_vault" }}`},
				"t_tpl":   {Driver: "template", Template: `{{ resolveTemplate "other" }}`},
				"other":   {Driver: "template", Template: "ok"},
			},
		}
		eb := NewEnvsBuilderWithFetcher(cfg, fetcher, NewRuleEngine())
		tr := NewTemplatesRendererWithFetcher(cfg, fetcher, NewRuleEngine(), eb)
		for _, name := range []string{"t_env", "t_vault", "t_tpl"} {
			if _, err := tr.Render(ctx, name); err == nil || !strings.Contains(err.Error(), "disabled") {
				t.Errorf("%s: expected disabled error, got %v", name, err)
			}
		}
	})

	t.Run("enabled with allowlist enforces exact match and nested policy", func(t *testing.T) {
		cfg := &config.Config{
			Templating: config.TemplatingConfig{
				DynamicRefs: config.DynamicRefsConfig{
					Enabled: true,
					Allow: config.DynamicRefsAllowConfig{
						Envs:      []string{"allowed_env"},
						Templates: []string{"nested_bad"},
						Vaults:    []string{"allowed_vault"},
					},
				},
			},
			Envs: map[string][]config.VaultSourceConfig{
				"allowed_env": {{Vault: "allowed_vault", Rules: []config.RuleConfig{{Type: "pass", Include: []string{"VAL"}}}}},
				"denied_env":  {{Vault: "secret_vault"}},
			},
			Templates: map[string]config.TemplateConfig{
				// Caller has no static vaults:, but can read allowlisted vault via resolveVault.
				"vault_reader": {
					Driver:   "template",
					Template: `{{ (index (resolveVault "allowed_vault") 0).VAL }}`,
				},
				"vault_denied": {
					Driver:   "template",
					Template: `{{ resolveVault "secret_vault" }}`,
				},
				"nested_bad": {
					Driver:   "template",
					Template: `{{ resolveEnv "denied_env" }}`,
				},
				"parent": {
					Driver:   "template",
					Template: `{{ resolveTemplate "nested_bad" }}`,
				},
			},
		}
		eb := NewEnvsBuilderWithFetcher(cfg, fetcher, NewRuleEngine())
		tr := NewTemplatesRendererWithFetcher(cfg, fetcher, NewRuleEngine(), eb)
		eb.templates = tr

		out, err := tr.Render(ctx, "vault_reader")
		if err != nil || out != "secret-val" {
			t.Fatalf("vault_reader got out=%q err=%v", out, err)
		}
		if _, err := tr.Render(ctx, "vault_denied"); err == nil || !strings.Contains(err.Error(), "not in templating.dynamic_refs.allow.vaults") {
			t.Fatalf("expected vault allowlist error, got %v", err)
		}
		if _, err := tr.Render(ctx, "parent"); err == nil || !strings.Contains(err.Error(), "not in templating.dynamic_refs.allow.envs") {
			t.Fatalf("expected nested template to enforce env allowlist, got %v", err)
		}
		if fetcher.CallCount("secret_vault") != 0 {
			t.Fatalf("secret_vault must never be fetched when denied")
		}
	})

	t.Run("query purity rejects exec and dynamic refs even on empty vaults", func(t *testing.T) {
		emptyFetcher := newCountingVaultFetcher(map[string][]SourceEntry{
			"empty": {},
		})
		cfg := &config.Config{
			Templating: config.TemplatingConfig{
				DynamicRefs: config.DynamicRefsConfig{
					Enabled: true,
					Allow:   config.DynamicRefsAllowConfig{Vaults: []string{"empty"}},
				},
			},
			Templates: map[string]config.TemplateConfig{
				"q_exec": {Driver: "template", Template: `{{ resolveVault "empty" "{{ exec \"id\" }}" }}`},
				"q_env":  {Driver: "template", Template: `{{ resolveVault "empty" "{{ if false }}{{ resolveEnv \"x\" }}{{ end }}true" }}`},
				"q_tpl":  {Driver: "template", Template: `{{ resolveVault "empty" "{{ resolveTemplate \"x\" }}" }}`},
				"q_vlt":  {Driver: "template", Template: `{{ resolveVault "empty" "{{ resolveVault \"x\" }}" }}`},
			},
		}
		eb := NewEnvsBuilderWithFetcher(cfg, emptyFetcher, NewRuleEngine())
		tr := NewTemplatesRendererWithFetcher(cfg, emptyFetcher, NewRuleEngine(), eb)
		for _, tc := range []struct {
			tpl  string
			want string
		}{
			{"q_exec", "exec is not allowed in query context"},
			{"q_env", "resolveEnv is not allowed in query context"},
			{"q_tpl", "resolveTemplate is not allowed in query context"},
			{"q_vlt", "resolveVault is not allowed in query context"},
		} {
			_, err := tr.Render(ctx, tc.tpl)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: got err=%v, want %q", tc.tpl, err, tc.want)
			}
		}
		if emptyFetcher.CallCount("empty") != 0 {
			t.Errorf("impure query should fail before fetching vault, got %d fetches", emptyFetcher.CallCount("empty"))
		}
	})

	t.Run("audit logger records DENIED and SUCCESS for dynamic vault access", func(t *testing.T) {
		t.Setenv("DYN_AUDIT_KEY", "audit-secret")
		logPath := filepath.Join(t.TempDir(), "audit.jsonl")
		cfg := &config.Config{
			Audit: config.AuditConfig{
				Enabled: true,
				LogPath: logPath,
				Format:  "jsonl",
			},
			Templating: config.TemplatingConfig{
				DynamicRefs: config.DynamicRefsConfig{
					Enabled: true,
					Allow:   config.DynamicRefsAllowConfig{Vaults: []string{"env"}},
				},
			},
			Templates: map[string]config.TemplateConfig{
				"ok_vault":     {Driver: "template", Template: `{{ (index (resolveVault "env") 0).DYN_AUDIT_KEY }}`},
				"denied_vault": {Driver: "template", Template: `{{ resolveVault "keyring" }}`},
			},
		}
		orch, err := NewOrchestrator(cfg)
		if err != nil {
			t.Fatalf("NewOrchestrator failed: %v", err)
		}
		defer func() { _ = orch.Close() }()

		if _, err := orch.TemplatesRenderer().Render(ctx, "ok_vault"); err != nil {
			t.Fatalf("Render(ok_vault) failed: %v", err)
		}
		if _, err := orch.TemplatesRenderer().Render(ctx, "denied_vault"); err == nil {
			t.Fatal("expected denied_vault to fail")
		}
		_ = orch.Close()

		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile audit log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 audit lines, got %d:\n%s", len(lines), string(raw))
		}
		var ev1, ev2 audit.Event
		if err := json.Unmarshal([]byte(lines[0]), &ev1); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(lines[1]), &ev2); err != nil {
			t.Fatal(err)
		}
		if ev1.URI != "env://" || ev1.Outcome != "SUCCESS" {
			t.Errorf("unexpected audit event 1: %+v", ev1)
		}
		if ev2.URI != "keyring://" || ev2.Outcome != "DENIED" {
			t.Errorf("unexpected audit event 2: %+v", ev2)
		}
	})
}

func TestDynamicRefs_ConcurrentResolutionsRaceSafe(t *testing.T) {
	ctx := context.Background()
	var counter atomic.Int64
	fetcher := newCountingVaultFetcher(map[string][]SourceEntry{
		"work": {{
			Vault: "work",
			Path:  "k",
			Title: "K",
			Raw:   map[string]any{"title": "K", "VAL": "concurrent-secret"},
		}},
	})
	cfg := &config.Config{
		Templating: config.TemplatingConfig{
			DynamicRefs: config.DynamicRefsConfig{
				Enabled: true,
				Allow: config.DynamicRefsAllowConfig{
					Envs:      []string{"*"},
					Templates: []string{"*"},
					Vaults:    []string{"*"},
				},
			},
		},
		Envs: map[string][]config.VaultSourceConfig{
			"e1": {{Vault: "work", Rules: []config.RuleConfig{{Type: "pass", Include: []string{"VAL"}}}}},
		},
		Templates: map[string]config.TemplateConfig{
			"sub":  {Driver: "template", Template: `{{ (resolveEnv "e1").VAL }}`},
			"main": {Driver: "template", Template: `{{ resolveTemplate "sub" }}:{{ (index (resolveVault "work") 0).VAL }}`},
		},
	}

	re := NewRuleEngine()
	eb := NewEnvsBuilderWithFetcher(cfg, fetcher, re)
	tr := NewTemplatesRendererWithFetcher(cfg, fetcher, re, eb)
	eb.templates = tr

	const workers = 16
	var wg sync.WaitGroup
	errs := make([]error, workers)
	outs := make([]string, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := tr.RenderDetailed(ctx, "main")
			errs[idx] = err
			if res != nil {
				outs[idx] = res.Content
			}
			counter.Add(1)
		}(i)
	}
	wg.Wait()

	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if outs[i] != "concurrent-secret:concurrent-secret" {
			t.Fatalf("worker %d got %q", i, outs[i])
		}
	}
	if counter.Load() != workers {
		t.Fatalf("counter = %d, want %d", counter.Load(), workers)
	}
}
