package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/warpcode/cloakenv/internal/config"
	"github.com/warpcode/cloakenv/internal/runner"
)

func buildInspectTestConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("api_key", "sk-super-secret-openai-99999")
	t.Setenv("org_id", "org-secret-12345")

	cfg := &config.Config{
		Vaults: map[string]config.VaultConfig{
			"secrets": {
				Provider: "env",
			},
		},
		Envs: map[string][]config.VaultSourceConfig{
			"ai_env": {
				{
					Vault: "secrets",
					Rules: []config.RuleConfig{{Type: "pass", Include: []string{"api_key", "org_id"}}},
				},
			},
		},
		Templates: map[string]config.TemplateConfig{
			"ai_cfg": {
				Driver: "yaml",
				Vaults: []config.VaultSourceConfig{
					{
						Vault: "secrets",
						Rules: []config.RuleConfig{{Type: "pass", Include: []string{"api_key", "org_id"}}},
					},
				},
			},
		},
		Autoload: []config.AutoloadRule{
			{
				Match:   `^litellm\s+(.*)$`,
				Command: "litellm-bin $1",
				Envs: []config.AutoloadEnvItem{
					config.NamedEnvItem("ai_env"),
					config.InlineEnvItem(map[string]string{
						"APP_STAGE":  "staging",
						"INLINE_KEY": "inline-secret-value-8888",
					}),
				},
				Templates: []config.AutoloadTemplateConfig{
					{
						Template: "ai_cfg",
						EnvPath:  "LITELLM_CONFIG_PATH",
						Path:     "/tmp/litellm-{{ .APP_STAGE }}.yaml",
					},
				},
			},
		},
	}
	cfg.CompileAutoloadRules()
	return cfg
}

func TestInspect_RedactionAndModes(t *testing.T) {
	cfg := buildInspectTestConfig(t)
	allSecrets := []string{
		"sk-super-secret-openai-99999",
		"org-secret-12345",
		"inline-secret-value-8888",
		"staging",
	}

	assertNoLeaks := func(t *testing.T, out string) {
		t.Helper()
		for _, sec := range allSecrets {
			if strings.Contains(out, sec) {
				t.Fatalf("SECURITY LEAK: inspect output contained plaintext secret %q:\n%s", sec, out)
			}
		}
	}

	t.Run("overview text", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect overview failed: %d stderr=%s", code, stderr.String())
		}
		out := stdout.String()
		assertNoLeaks(t, out)
		for _, want := range []string{"Vaults (1): secrets", "Envs (1): ai_env", "Templates (1): ai_cfg"} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in output:\n%s", want, out)
			}
		}
	})

	t.Run("inspect env text and json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"env", "ai_env"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect env failed: %d stderr=%s", code, stderr.String())
		}
		out := stdout.String()
		assertNoLeaks(t, out)
		for _, want := range []string{"API_KEY=" + runner.RedactedPlaceholder, "ORG_ID=" + runner.RedactedPlaceholder} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in output:\n%s", want, out)
			}
		}

		stdout.Reset()
		stderr.Reset()
		if code := Inspect([]string{"env", "ai_env", "-o", "json"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect env json failed: %d stderr=%s", code, stderr.String())
		}
		assertNoLeaks(t, stdout.String())
		var rep InspectEnvReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		if rep.Env["API_KEY"] != runner.RedactedPlaceholder || rep.Env["ORG_ID"] != runner.RedactedPlaceholder {
			t.Errorf("unexpected redacted env map: %+v", rep.Env)
		}
	})

	t.Run("inspect template yaml", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"template", "ai_cfg", "-o", "yaml"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect template failed: %d stderr=%s", code, stderr.String())
		}
		out := stdout.String()
		assertNoLeaks(t, out)
		for _, want := range []string{"driver: yaml", runner.RedactedPlaceholder} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in output:\n%s", want, out)
			}
		}
	})

	t.Run("inspect run json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"run", "-o", "json", "--", "litellm", "--port", "4000"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect run failed: %d stderr=%s", code, stderr.String())
		}
		assertNoLeaks(t, stdout.String())
		var rep InspectRunReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		if strings.Join(rep.Command, " ") != "litellm-bin --port 4000" {
			t.Errorf("Command = %v, want [litellm-bin --port 4000]", rep.Command)
		}
		if rep.Env["API_KEY"] != runner.RedactedPlaceholder || rep.Env["INLINE_KEY"] != runner.RedactedPlaceholder {
			t.Errorf("unexpected env redaction: %+v", rep.Env)
		}
		if len(rep.Templates) != 1 || rep.Templates[0].EnvPath != "LITELLM_CONFIG_PATH" || rep.Templates[0].Driver != "yaml" {
			t.Errorf("unexpected template delivery report: %+v", rep.Templates)
		}
		wantPath := "/tmp/litellm-" + runner.RedactedPlaceholder + ".yaml"
		if rep.Templates[0].Path != wantPath {
			t.Errorf("Template Path = %q, want %q", rep.Templates[0].Path, wantPath)
		}
	})

	t.Run("inspect -o json run without -- preserves child flags", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"-o", "json", "run", "litellm", "--port", "4000"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect -o json run failed: %d stderr=%s", code, stderr.String())
		}
		assertNoLeaks(t, stdout.String())
		var rep InspectRunReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		if strings.Join(rep.Command, " ") != "litellm-bin --port 4000" {
			t.Errorf("Command = %v, want [litellm-bin --port 4000]", rep.Command)
		}
	})

	t.Run("shorthand target resolves uniquely", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"ai_env"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect shorthand failed: %d stderr=%s", code, stderr.String())
		}
		assertNoLeaks(t, stdout.String())
		if !strings.Contains(stdout.String(), "Env: ai_env") {
			t.Errorf("expected Env: ai_env, got:\n%s", stdout.String())
		}
	})

	t.Run("rejects --raw flag unconditionally", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"--raw", "env", "ai_env"}, cfg, &stdout, &stderr); code == 0 {
			t.Fatalf("expected non-zero exit for --raw flag, got 0 (stdout=%s)", stdout.String())
		}
		if !strings.Contains(stderr.String(), "unknown flag: --raw") {
			t.Errorf("expected unknown flag error for --raw, got stderr=%q", stderr.String())
		}
	})

	t.Run("help flag prints usage", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"--help"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect --help exit = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "cloakenv inspect") || !strings.Contains(stdout.String(), "<REDACTED>") {
			t.Errorf("unexpected inspect help output:\n%s", stdout.String())
		}
	})
}

func TestInspectRunRedactsShortAndTransformedSecretsInPath(t *testing.T) {
	t.Setenv("TINY_SECRET", "xy")
	t.Setenv("LONG_SECRET", "s3cr3tTokenVal")

	cfg := &config.Config{
		Envs: map[string][]config.VaultSourceConfig{
			"app": {
				{
					Vault: "env",
					Rules: []config.RuleConfig{
						{Type: "pass", Include: []string{"TINY_SECRET", "LONG_SECRET"}},
					},
				},
			},
		},
		Templates: map[string]config.TemplateConfig{
			"out": {
				Driver: "json",
				Vaults: []config.VaultSourceConfig{
					{
						Vault: "env",
						Rules: []config.RuleConfig{
							{Type: "pass", Include: []string{"TINY_SECRET", "LONG_SECRET"}},
						},
					},
				},
			},
		},
		Autoload: []config.AutoloadRule{
			{
				Match: "mytool",
				Envs:  []config.AutoloadEnvItem{{Name: "app"}},
				Templates: []config.AutoloadTemplateConfig{
					{
						Template: "out",
						Path:     `/tmp/{{ .TINY_SECRET }}-{{ upper .LONG_SECRET }}-{{ printf "%.6s" .LONG_SECRET }}.json`,
					},
				},
			},
		},
	}

	for _, format := range []string{"text", "json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Inspect([]string{"run", "-o", format, "--", "mytool"}, cfg, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("Inspect failed (code=%d): %s", code, stderr.String())
			}
			out := stdout.String()
			for _, forbidden := range []string{"xy", "s3cr3t", "S3CR3T", "TokenVal", "TOKENVAL"} {
				if strings.Contains(out, forbidden) {
					t.Errorf("format=%s leaked secret fragment %q in output:\n%s", format, forbidden, out)
				}
			}
			if !strings.Contains(out, runner.RedactedPlaceholder) {
				t.Errorf("format=%s expected %q in output:\n%s", format, runner.RedactedPlaceholder, out)
			}
		})
	}
}

func TestInspect_ExecPreviewNeverExecutesAndEmitsWarnings(t *testing.T) {
	tempDir := t.TempDir()
	markerFile := filepath.Join(tempDir, "exec-ran.txt")
	counterName := "counter-cli"
	if runtime.GOOS == "windows" {
		counterName += ".exe"
	}
	counterBin := filepath.Join(tempDir, counterName)
	if err := os.WriteFile(counterBin, []byte("#!/bin/sh\necho ran >> "+markerFile+"\necho real-secret-token\n"), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SEED_VAR", "seed")
	cfg := &config.Config{
		Exec: config.ExecConfig{
			Enabled: true,
			Allow:   []string{counterBin},
		},
		Envs: map[string][]config.VaultSourceConfig{
			"exec_env": {
				{
					Vault: "env",
					Rules: []config.RuleConfig{
						{Type: "pass", Include: []string{"SEED_VAR"}},
						{Type: "set", Values: map[string]string{
							"CLI_TOKEN": `{{ exec "` + filepath.ToSlash(counterBin) + `" "arg1" }}`,
						}},
					},
				},
			},
		},
		Templates: map[string]config.TemplateConfig{
			"exec_tpl": {
				Driver:   "template",
				Template: `token={{ exec "` + filepath.ToSlash(counterBin) + `" "arg1" }}`,
			},
			"exec_json_tpl": {
				Driver:   "template",
				Template: `{{ (exec "` + filepath.ToSlash(counterBin) + `" "arg1" | fromJSON).tok }}`,
			},
		},
		Autoload: []config.AutoloadRule{
			{
				Match: "^myexecapp$",
				Envs: []config.AutoloadEnvItem{
					config.NamedEnvItem("exec_env"),
					config.InlineEnvItem(map[string]string{
						"INLINE_CLI": `{{ exec "` + filepath.ToSlash(counterBin) + `" "arg1" }}`,
					}),
				},
				Templates: []config.AutoloadTemplateConfig{
					{Template: "exec_tpl", Env: "TPL_ENV"},
				},
			},
		},
	}
	cfg.CompileAutoloadRules()

	t.Run("inspect env never executes exec and records warning", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"env", "exec_env", "-o", "json"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect env failed (%d): %s", code, stderr.String())
		}
		var rep InspectEnvReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.Env["CLI_TOKEN"] != runner.RedactedPlaceholder {
			t.Fatalf("CLI_TOKEN = %q, want %q", rep.Env["CLI_TOKEN"], runner.RedactedPlaceholder)
		}
		if len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "<REDACTED:exec>") {
			t.Fatalf("expected preview warning in InspectEnvReport, got %v", rep.Warnings)
		}
	})

	t.Run("inspect template never executes exec and records warning", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"template", "exec_tpl"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect template failed (%d): %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "Warnings:") || !strings.Contains(stdout.String(), "<REDACTED:exec>") {
			t.Fatalf("expected preview warning in inspect template output:\n%s", stdout.String())
		}
	})

	t.Run("inspect template with fromJSON fails with clear preview error without executing", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"template", "exec_json_tpl"}, cfg, &stdout, &stderr); code == 0 {
			t.Fatalf("expected non-zero exit for fromJSON on preview sentinel")
		}
		if !strings.Contains(stderr.String(), "preview mode") {
			t.Fatalf("expected preview error message, got: %s", stderr.String())
		}
	})

	t.Run("inspect run never executes exec and records warning", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"run", "-o", "json", "--", "myexecapp"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect run failed (%d): %s", code, stderr.String())
		}
		var rep InspectRunReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.Env["INLINE_CLI"] != runner.RedactedPlaceholder || rep.Env["CLI_TOKEN"] != runner.RedactedPlaceholder {
			t.Fatalf("unexpected redacted env: %+v", rep.Env)
		}
		if len(rep.Warnings) == 0 {
			t.Fatalf("expected preview warnings in InspectRunReport")
		}
	})

	if _, err := os.Stat(markerFile); err == nil {
		t.Fatalf("SECURITY VIOLATION: inspect executed external exec binary!")
	}
}

func TestInspect_DynamicRefsTraceViaAndRedaction(t *testing.T) {
	t.Setenv("DYN_API_SECRET", "sk-dynamic-secret-value-498")
	t.Setenv("DYN_DB_PASS", "db-dynamic-pass-498")

	tempDir := t.TempDir()
	counterBin := filepath.Join(tempDir, "dyn-helper")
	markerFile := filepath.Join(tempDir, "dyn-exec-marker")
	if err := os.WriteFile(counterBin, []byte("#!/bin/sh\ntouch "+markerFile+"\necho leaked-exec-token\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Exec: config.ExecConfig{
			Enabled: true,
			Allow:   []string{counterBin},
		},
		Templating: config.TemplatingConfig{
			DynamicRefs: config.DynamicRefsConfig{
				Enabled: true,
				Allow: config.DynamicRefsAllowConfig{
					Envs:      []string{"dyn_env"},
					Templates: []string{"base_json"},
					Vaults:    []string{"env"},
				},
			},
		},
		Envs: map[string][]config.VaultSourceConfig{
			"dyn_env": {{
				Vault: "env",
				Rules: []config.RuleConfig{{Type: "pass", Include: []string{"DYN_API_SECRET"}}},
			}},
		},
		Templates: map[string]config.TemplateConfig{
			"base_json": {
				Driver: "template",
				Vaults: []config.VaultSourceConfig{{
					Vault: "env",
					Rules: []config.RuleConfig{{Type: "pass", Include: []string{"DYN_DB_PASS"}}},
				}},
				Template: `{"db": "{{ (index .entries 0).DYN_DB_PASS }}", "cli": "{{ exec "` + filepath.ToSlash(counterBin) + `" }}"}`,
			},
			"main_tpl": {
				Driver:   "template",
				Template: `{{ (resolveEnv "dyn_env").DYN_API_SECRET }}|{{ (index (resolveVault "env") 0).DYN_DB_PASS }}|{{ resolveTemplate "base_json" }}`,
			},
		},
		Autoload: []config.AutoloadRule{{
			Match: "^dynapp$",
			Envs:  []config.AutoloadEnvItem{config.NamedEnvItem("dyn_env")},
			Templates: []config.AutoloadTemplateConfig{{
				Template: "main_tpl",
				Env:      "MAIN_CFG",
			}},
		}},
	}
	cfg.CompileAutoloadRules()

	secrets := []string{"sk-dynamic-secret-value-498", "db-dynamic-pass-498", "leaked-exec-token"}
	assertRedacted := func(t *testing.T, out string) {
		t.Helper()
		for _, sec := range secrets {
			if strings.Contains(out, sec) {
				t.Fatalf("SECURITY LEAK: inspect output contained secret %q:\n%s", sec, out)
			}
		}
	}

	t.Run("inspect template json and text show ResolutionTrace and Via without leaks", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"template", "main_tpl", "-o", "json"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect template json failed (%d): %s", code, stderr.String())
		}
		assertRedacted(t, stdout.String())

		var rep InspectTemplateReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if len(rep.ResolutionTrace) != 3 {
			t.Fatalf("expected 3 resolution trace steps, got %+v", rep.ResolutionTrace)
		}
		hasViaBase := false
		for _, s := range rep.Sources {
			if s.Via == `template "base_json"` {
				hasViaBase = true
			}
		}
		if !hasViaBase {
			t.Fatalf("expected Sources entry with Via='template \"base_json\"', got %+v", rep.Sources)
		}
		if len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "<REDACTED:exec>") {
			t.Fatalf("expected preview exec warning from nested template, got %v", rep.Warnings)
		}

		stdout.Reset()
		stderr.Reset()
		if code := Inspect([]string{"template", "main_tpl"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect template text failed (%d): %s", code, stderr.String())
		}
		out := stdout.String()
		assertRedacted(t, out)
		if !strings.Contains(out, "Resolution trace:") || !strings.Contains(out, `via=template "base_json"`) {
			t.Fatalf("expected Resolution trace and via label in text output:\n%s", out)
		}
	})

	t.Run("inspect run json includes ResolutionTrace and Sources", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := Inspect([]string{"run", "-o", "json", "--", "dynapp"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("Inspect run failed (%d): %s", code, stderr.String())
		}
		assertRedacted(t, stdout.String())
		var rep InspectRunReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if len(rep.ResolutionTrace) != 3 {
			t.Fatalf("expected 3 trace steps in inspect run, got %+v", rep.ResolutionTrace)
		}
	})

	if _, err := os.Stat(markerFile); err == nil {
		t.Fatalf("SECURITY VIOLATION: inspect executed nested exec binary!")
	}
}
