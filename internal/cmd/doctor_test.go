package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/warpcode/cloakenv/internal/config"
)

func TestDoctorCmd(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tmpDir)
	t.Setenv("HOME", tmpDir)
	t.Setenv("LocalAppData", tmpDir)

	// Create dummy vault file
	vaultPath := filepath.Join(tmpDir, "vault.kdbx")
	err := os.WriteFile(vaultPath, []byte("dummy"), 0600)
	if err != nil {
		t.Fatalf("Failed to create vault file: %v", err)
	}

	cfg := &config.Config{
		ConfigPath: filepath.Join(tmpDir, "config.yaml"),
		Vaults: map[string]config.VaultConfig{
			"valid_keepass": {
				Provider:  "keepass",
				VaultPath: vaultPath,
			},
			"invalid_keepass": {
				Provider:  "keepass",
				VaultPath: filepath.Join(tmpDir, "does-not-exist.kdbx"),
			},
		},
	}

	var stdout, stderr bytes.Buffer
	exitCode := DoctorCmd([]string{}, cfg, &stdout, &stderr)

	if exitCode != 1 {
		t.Errorf("Expected exit code 1 due to invalid_keepass, got %d", exitCode)
	}

	outStr := stdout.String()
	if !strings.Contains(outStr, "Cloakenv Doctor Diagnostic Report") {
		t.Errorf("Expected report header, got: %s", outStr)
	}

	if !strings.Contains(outStr, "[OK] Vault file exists and is accessible") {
		t.Errorf("Expected OK for valid_keepass, got: %s", outStr)
	}

	if !strings.Contains(outStr, "[ERROR] Vault file not accessible") {
		t.Errorf("Expected ERROR for invalid_keepass, got: %s", outStr)
	}
}

func TestDoctorCmd_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cfg := &config.Config{}

	exitCode := DoctorCmd([]string{"--help"}, cfg, &stdout, &stderr)

	if exitCode != 0 {
		t.Errorf("Expected exit code 0 for help, got %d", exitCode)
	}

	outStr := stdout.String()
	if !strings.Contains(outStr, "Usage:\n  cloakenv doctor [--strict]") {
		t.Errorf("Expected doctor usage output, got: %s", outStr)
	}
	if !strings.Contains(outStr, "--strict") {
		t.Errorf("Expected --strict flag documented in help output, got: %s", outStr)
	}
}

func TestDoctorCmd_ConfigValidationAndStrict(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	t.Setenv("LocalAppData", tempDir)

	validYAML := `
cache:
  default_ttl: "10m"
keyring:
  prefix: "test"
`
	validPath := filepath.Join(tempDir, "config.yaml")
	if err := os.WriteFile(validPath, []byte(validYAML), 0600); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	unknownKeyYAML := `
cache:
  default_ttl: "10m"
unknown_key: "error"
`
	unknownKeyPath := filepath.Join(tempDir, "unknown_key.yaml")
	if err := os.WriteFile(unknownKeyPath, []byte(unknownKeyYAML), 0600); err != nil {
		t.Fatalf("failed to write unknown-key config: %v", err)
	}

	warningYAML := `
envs:
  empty_env: []
`
	warningPath := filepath.Join(tempDir, "warning.yaml")
	if err := os.WriteFile(warningPath, []byte(warningYAML), 0600); err != nil {
		t.Fatalf("failed to write warning config: %v", err)
	}

	badSyntaxYAML := "invalid: yaml: :"
	badSyntaxPath := filepath.Join(tempDir, "bad_syntax.yaml")
	if err := os.WriteFile(badSyntaxPath, []byte(badSyntaxYAML), 0600); err != nil {
		t.Fatalf("failed to write bad syntax config: %v", err)
	}

	tests := []struct {
		name       string
		args       []string
		cfgPath    string
		wantExit   int
		wantOut    string
		wantErrOut string
	}{
		{
			name:     "valid config passes",
			args:     []string{},
			cfgPath:  validPath,
			wantExit: 0,
			wantOut:  "Configuration is valid.",
		},
		{
			name:     "valid config passes in strict mode",
			args:     []string{"--strict"},
			cfgPath:  validPath,
			wantExit: 0,
			wantOut:  "Configuration is valid.",
		},
		{
			name:     "non-strict with unknown key passes",
			args:     []string{},
			cfgPath:  unknownKeyPath,
			wantExit: 0,
			wantOut:  "Configuration is valid.",
		},
		{
			name:       "strict with unknown key fails",
			args:       []string{"--strict"},
			cfgPath:    unknownKeyPath,
			wantExit:   1,
			wantErrOut: "schema validation error",
		},
		{
			name:     "non-strict with validation warning passes",
			args:     []string{},
			cfgPath:  warningPath,
			wantExit: 0,
			wantOut:  "[WARN]",
		},
		{
			name:     "strict with validation warning fails",
			args:     []string{"--strict"},
			cfgPath:  warningPath,
			wantExit: 1,
			wantOut:  "strict mode enabled",
		},
		{
			name:       "invalid yaml syntax fails",
			args:       []string{},
			cfgPath:    badSyntaxPath,
			wantExit:   1,
			wantErrOut: "yaml syntax error",
		},
		{
			name:       "unexpected positional argument fails",
			args:       []string{"foobar"},
			cfgPath:    validPath,
			wantExit:   1,
			wantErrOut: "Unexpected arguments for 'doctor': [foobar]",
		},
		{
			name:       "unknown flag fails",
			args:       []string{"--bogus"},
			cfgPath:    validPath,
			wantExit:   1,
			wantErrOut: "unknown flag: --bogus",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := config.Load(tt.cfgPath)
			if err != nil {
				cfg = &config.Config{ConfigPath: tt.cfgPath}
			}
			var stdout, stderr bytes.Buffer
			code := DoctorCmd(tt.args, cfg, &stdout, &stderr)
			if code != tt.wantExit {
				t.Fatalf("DoctorCmd(%v) exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s",
					tt.args, code, tt.wantExit, stdout.String(), stderr.String())
			}
			if tt.wantOut != "" && !strings.Contains(stdout.String(), tt.wantOut) {
				t.Errorf("expected stdout to contain %q, got:\n%s", tt.wantOut, stdout.String())
			}
			if tt.wantErrOut != "" && !strings.Contains(stderr.String(), tt.wantErrOut) {
				t.Errorf("expected stderr to contain %q, got:\n%s", tt.wantErrOut, stderr.String())
			}
		})
	}
}

func TestDoctorCmd_PassProviderDependencyCheck(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	t.Setenv("LocalAppData", tempDir)
	t.Setenv("PATH", t.TempDir())

	storeDir := filepath.Join(tempDir, ".password-store")
	if err := os.MkdirAll(storeDir, 0700); err != nil {
		t.Fatalf("failed to create pass store dir: %v", err)
	}

	cfgPath := filepath.Join(tempDir, "config.yaml")
	cfgYAML := "vaults:\n  pass_store:\n    provider: \"pass\"\n    vault_path: " + filepath.ToSlash(storeDir) + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0600); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("failed to load config: %v", err)
	}

	// Non-strict warns when gpg is missing from PATH and returns 0
	var stdout, stderr bytes.Buffer
	if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 0 {
		t.Fatalf("expected exit 0 when gpg missing without --strict, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "[OK] Password store directory exists and is accessible") {
		t.Errorf("expected OK pass store dir message, got:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "[WARN] 'gpg' binary not found in PATH") {
		t.Errorf("expected WARN for missing gpg binary, got:\n%s", stdout.String())
	}

	// Strict fails on the missing gpg binary warning
	stdout.Reset()
	stderr.Reset()
	if code := DoctorCmd([]string{"--strict"}, cfg, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1 when gpg missing with --strict, got %d\nstdout:\n%s", code, stdout.String())
	}
}

func TestDoctorCmd_PassProviderTildeExpansion(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	t.Setenv("USERPROFILE", tempDir)
	t.Setenv("LocalAppData", tempDir)
	t.Setenv("PATH", t.TempDir())

	envStoreDir := filepath.Join(tempDir, "env-pass-store")
	if err := os.MkdirAll(envStoreDir, 0700); err != nil {
		t.Fatalf("failed to create env pass store dir: %v", err)
	}
	vaultStoreDir := filepath.Join(tempDir, "vault-pass-store")
	if err := os.MkdirAll(vaultStoreDir, 0700); err != nil {
		t.Fatalf("failed to create vault pass store dir: %v", err)
	}

	cfgPath := filepath.Join(tempDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("vaults: {}\n"), 0600); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	t.Run("PASSWORD_STORE_DIR with tilde prefix", func(t *testing.T) {
		t.Setenv("PASSWORD_STORE_DIR", "~/env-pass-store")
		cfg := &config.Config{
			ConfigPath: cfgPath,
			Vaults: map[string]config.VaultConfig{
				"env_pass": {Provider: "pass"},
			},
		}
		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "[OK] Password store directory exists and is accessible") {
			t.Errorf("expected OK pass store dir message, got:\n%s", stdout.String())
		}
	})

	t.Run("in-memory VaultPath with tilde prefix", func(t *testing.T) {
		cfg := &config.Config{
			ConfigPath: cfgPath,
			Vaults: map[string]config.VaultConfig{
				"vault_pass": {
					Provider:  "pass",
					VaultPath: "~/vault-pass-store",
				},
			},
		}
		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "[OK] Password store directory exists and is accessible") {
			t.Errorf("expected OK pass store dir message, got:\n%s", stdout.String())
		}
	})
}

func TestDoctorCmd_StaleEphemeralFiles(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	t.Setenv("LocalAppData", tempDir)

	cfgPath := filepath.Join(tempDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("vaults: {}\n"), 0600); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}
	cfg := &config.Config{ConfigPath: cfgPath}

	oldFinder := findStaleEphemeralFiles
	defer func() { findStaleEphemeralFiles = oldFinder }()

	t.Run("no stale files reports OK", func(t *testing.T) {
		findStaleEphemeralFiles = func() []string { return nil }
		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{"--strict"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "[OK] No stale ephemeral files found") {
			t.Errorf("expected OK stale ephemeral files line, got:\n%s", stdout.String())
		}
	})

	t.Run("stale file warns and fails strict mode", func(t *testing.T) {
		stalePath := filepath.Join(tempDir, "cloakenv-ephemeral-leftover")
		findStaleEphemeralFiles = func() []string { return []string{stalePath} }

		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0 without --strict, got %d\nstdout:\n%s", code, stdout.String())
		}
		if !strings.Contains(stdout.String(), "[WARN] Stale ephemeral file found: "+stalePath) {
			t.Errorf("expected stale file warning, got:\n%s", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		if code := DoctorCmd([]string{"--strict"}, cfg, &stdout, &stderr); code != 1 {
			t.Fatalf("expected exit 1 with --strict on stale ephemeral file, got %d\nstdout:\n%s", code, stdout.String())
		}
	})
}

func TestDoctorCmd_ExecPolicyChecksWithoutExecuting(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	t.Setenv("LocalAppData", tempDir)

	markerFile := filepath.Join(tempDir, "executed.marker")
	helperName := "allow-tool"
	if runtime.GOOS == "windows" {
		helperName += ".exe"
	}
	helperBin := filepath.Join(tempDir, helperName)
	if err := os.WriteFile(helperBin, []byte("#!/bin/sh\ntouch "+markerFile+"\n"), 0755); err != nil {
		t.Fatal(err)
	}

	t.Run("reports resolved path and allowlisted status without executing", func(t *testing.T) {
		cfgPath := filepath.Join(tempDir, "config.yaml")
		cfgYAML := "exec:\n  enabled: true\n  allow:\n    - " + filepath.ToSlash(helperBin) + "\n"
		if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{"--strict"}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "Exec Policy:") || !strings.Contains(out, "(allowlisted=true)") || !strings.Contains(out, filepath.ToSlash(helperBin)) {
			t.Fatalf("expected resolved allowlisted binary in doctor output:\n%s", out)
		}
		if _, err := os.Stat(markerFile); err == nil {
			t.Fatalf("doctor executed allowlisted binary!")
		}
	})

	t.Run("warns on missing binary and fails strict mode", func(t *testing.T) {
		cfgPath := filepath.Join(tempDir, "missing.yaml")
		cfgYAML := "exec:\n  enabled: true\n  allow:\n    - no-such-exec-binary-xyz\n"
		if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0 without strict, got %d\nstdout:\n%s", code, stdout.String())
		}
		if !strings.Contains(stdout.String(), "[WARN]") || !strings.Contains(stdout.String(), "no-such-exec-binary-xyz") {
			t.Fatalf("expected warning for missing allowlisted binary:\n%s", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		if code := DoctorCmd([]string{"--strict"}, cfg, &stdout, &stderr); code != 1 {
			t.Fatalf("expected exit 1 with --strict, got %d\nstdout:\n%s", code, stdout.String())
		}
	})
}

func TestDoctorCmd_DynamicRefsGraphCyclesAndMissingTemplatePath(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tempDir)
	t.Setenv("HOME", tempDir)
	t.Setenv("LocalAppData", tempDir)

	t.Run("reports static graph, dynamic ref info, and cycle warning", func(t *testing.T) {
		cfgPath := filepath.Join(tempDir, "cycle.yaml")
		cfgYAML := `
templating:
  dynamic_refs:
    enabled: true
    allow:
      envs: ["env_b"]
      templates: ["tpl_a"]
      vaults: ["env"]
envs:
  env_b:
    - vault: env
      rules:
        - type: set
          values:
            FROM_A: '{{ resolveTemplate "tpl_a" }}'
templates:
  tpl_a:
    driver: template
    template: '{{ resolveEnv "env_b" }}{{ resolveVault "env" }}{{ resolveEnv .dyn }}'
`
		if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 0 {
			t.Fatalf("expected exit 0 without --strict, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{
			"Dynamic References:",
			"Static reference graph:",
			`template "tpl_a" -> env "env_b"`,
			`template "tpl_a" -> vault "env"`,
			`env "env_b" -> template "tpl_a"`,
			"contains dynamic resolveEnv reference (runtime check only)",
			"[WARN] Static reference cycle detected:",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in doctor output:\n%s", want, out)
			}
		}

		stdout.Reset()
		stderr.Reset()
		if code := DoctorCmd([]string{"--strict"}, cfg, &stdout, &stderr); code != 1 {
			t.Fatalf("expected exit 1 with --strict on static cycle warning, got %d\nstdout:\n%s", code, stdout.String())
		}
	})

	t.Run("reports missing template path even though config.Load succeeded", func(t *testing.T) {
		cfgPath := filepath.Join(tempDir, "missing_tpl.yaml")
		cfgYAML := `
templates:
  broken:
    driver: template
    path: "./does-not-exist.tmpl"
`
		if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			t.Fatalf("expected config.Load to succeed lazily, got: %v", err)
		}
		var stdout, stderr bytes.Buffer
		if code := DoctorCmd([]string{}, cfg, &stdout, &stderr); code != 1 {
			t.Fatalf("expected exit 1 for missing template file in doctor, got %d\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "file does not exist") {
			t.Errorf("expected missing template file error in stderr, got: %s", stderr.String())
		}
	})
}
