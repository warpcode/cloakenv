package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	tempDir := t.TempDir()
	dummyDb := filepath.Join(tempDir, "test.kdbx")
	if err := os.WriteFile(dummyDb, []byte("fake kdbx"), 0600); err != nil {
		t.Fatalf("failed to write dummy db: %v", err)
	}
	dummyTmpl := filepath.Join(tempDir, "test.tmpl")
	if err := os.WriteFile(dummyTmpl, []byte("{{ range .entries }}{{ .API_KEY }}{{ end }}"), 0600); err != nil {
		t.Fatalf("failed to write dummy tmpl: %v", err)
	}

	validYAML := `vaults:
  work:
    provider: keepass
    vault_path: ` + filepath.ToSlash(dummyDb) + `
    resolve_references: true

envs:
  litellm_env:
    - vault: work
      query: '{{ hasTag "litellm" .tags }}'
      rules:
        - type: pass
          include: ["*"]
          exclude: ["notes"]
          key_format: env
        - type: match
          match: "^(OPENAI|ANTHROPIC)_KEY$"
          key: "LLM_$1"
        - type: set
          values:
            APP_ENV: "prod"
    - vault: env
      rules:
        - type: pass
          include: ["HTTP_PROXY"]

templates:
  app:
    driver: template
    path: ` + filepath.ToSlash(dummyTmpl) + `
    vaults:
      - vault: work
  export_json:
    driver: json
    vaults:
      - vault: work
  export_yaml:
    driver: yaml
    vaults:
      - vault: work
  dotenv_cfg:
    driver: dotenv
    from_env: litellm_env

autoload:
  - match: "^aws"`
	validConfig := filepath.Join(tempDir, "valid.yaml")
	if err := os.WriteFile(validConfig, []byte(validYAML), 0600); err != nil {
		t.Fatalf("failed to write valid config: %v", err)
	}

	t.Run("valid configuration passes", func(t *testing.T) {
		res, err := Validate(validConfig, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected valid config, got errors: %v", res.Errors)
		}
		if len(res.Warnings) != 0 {
			t.Fatalf("expected zero warnings, got: %v", res.Warnings)
		}
	})

	t.Run("missing vault file fails validation", func(t *testing.T) {
		missingVaultYAML := `vaults:
  missing:
    provider: keepass
    vault_path: /path/does/not/exist.kdbx`
		cfgPath := filepath.Join(tempDir, "missing_vault.yaml")
		_ = os.WriteFile(cfgPath, []byte(missingVaultYAML), 0600)
		res, err := Validate(cfgPath, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.IsValid() {
			t.Fatal("expected validation failure for missing vault path, but passed")
		}
	})

	t.Run("invalid regex in autoload fails validation", func(t *testing.T) {
		badRegexYAML := `autoload:
  - match: "[unclosed regex"`
		cfgPath := filepath.Join(tempDir, "bad_regex.yaml")
		_ = os.WriteFile(cfgPath, []byte(badRegexYAML), 0600)
		res, err := Validate(cfgPath, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.IsValid() {
			t.Fatal("expected validation failure for bad regex, but passed")
		}
	})

	t.Run("invalid template syntax fails validation", func(t *testing.T) {
		badTmplYAML := `templates:
  bad:
    template: "{{ .foo | unknownFunc }}"`
		cfgPath := filepath.Join(tempDir, "bad_tmpl.yaml")
		_ = os.WriteFile(cfgPath, []byte(badTmplYAML), 0600)
		res, err := Validate(cfgPath, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.IsValid() {
			t.Fatal("expected validation failure for bad template syntax, but passed")
		}
	})

	t.Run("strict mode flags unknown fields", func(t *testing.T) {
		unknownFieldYAML := `vaults:
  work:
    provider: keepass
    vault_path: ` + filepath.ToSlash(dummyDb) + `
    unexpected_random_key: 123`
		cfgPath := filepath.Join(tempDir, "unknown_field.yaml")
		_ = os.WriteFile(cfgPath, []byte(unknownFieldYAML), 0600)
		res, err := Validate(cfgPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.IsValid() {
			t.Fatal("expected strict validation to flag unknown field, but passed")
		}
	})

	t.Run("empty config file passes in strict mode", func(t *testing.T) {
		cfgPath := filepath.Join(tempDir, "empty.yaml")
		_ = os.WriteFile(cfgPath, []byte(""), 0600)
		res, err := Validate(cfgPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatal("expected empty config to pass in strict mode")
		}
	})

	t.Run("unsupported vault output keys are rejected", func(t *testing.T) {
		for _, unsupportedField := range []string{
			`include_fields: ["*"]`,
			`exclude_fields: ["notes"]`,
			`key_format: env`,
			`mapping: [{match: "^Password$", key: "SECRET"}]`,
			`attributes: {foo: bar}`,
		} {
			yamlData := "vaults:\n  work:\n    provider: keepass\n    vault_path: " + filepath.ToSlash(dummyDb) + "\n    " + unsupportedField + "\n"
			cfgPath := filepath.Join(tempDir, "unsupported_"+strings.Split(unsupportedField, ":")[0]+".yaml")
			if err := os.WriteFile(cfgPath, []byte(yamlData), 0600); err != nil {
				t.Fatalf("failed to write config: %v", err)
			}
			res, err := Validate(cfgPath, false)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.IsValid() {
				t.Fatalf("expected validation failure for unsupported key %s, but passed", unsupportedField)
			}
			if !strings.Contains(strings.Join(res.Errors, "\n"), "unsupported key") {
				t.Errorf("expected unsupported key error message for %s, got: %v", unsupportedField, res.Errors)
			}
		}
	})

	t.Run("invalid drivers, rule types, regexes, templates, and missing references fail validation", func(t *testing.T) {
		badYAML := `vaults:
  work:
    provider: keepass
    vault_path: ` + filepath.ToSlash(dummyDb) + `

envs:
  bad_env:
    - vault: nonexistent_vault
      query: "{{ .tags | unknownFunc }}"
      rules:
        - type: unknown_rule
        - type: pass
          key_format: camelCase
          include: ["[bad-glob"]
        - type: match
          match: "[unclosed"
          value_match: "[unclosed2"
          key: "{{ .bad | missingFunc }}"
          value: "{{ .bad | missingFunc }}"
        - type: set
          values:
            "{{ .bad | missingFunc }}": "{{ .x | missingFunc }}"

templates:
  bad_driver:
    driver: xml
  bad_from_env:
    driver: dotenv
    from_env: missing_env_ref`
		cfgPath := filepath.Join(tempDir, "bad_pipeline.yaml")
		_ = os.WriteFile(cfgPath, []byte(badYAML), 0600)
		res, err := Validate(cfgPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.IsValid() {
			t.Fatal("expected validation errors, got none")
		}
		joined := strings.Join(res.Errors, "\n")
		for _, want := range []string{
			`unknown vault "nonexistent_vault"`,
			"template syntax error",
			`unknown rule type "unknown_rule"`,
			`invalid key_format "camelCase"`,
			"invalid include glob pattern",
			"invalid match regex",
			"invalid value_match regex",
			`invalid driver "xml"`,
			`unknown env "missing_env_ref"`,
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected errors to contain %q, got:\n%s", want, joined)
			}
		}
	})

	t.Run("implicit env and keyring vaults pass without explicit declaration", func(t *testing.T) {
		implicitYAML := `envs:
  local:
    - vault: env
      rules:
        - type: pass
          include: ["API_*"]
    - vault: keyring
      rules:
        - type: pass
          include: ["TOKEN"]`
		cfgPath := filepath.Join(tempDir, "implicit_vaults.yaml")
		_ = os.WriteFile(cfgPath, []byte(implicitYAML), 0600)
		res, err := Validate(cfgPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected implicit env and keyring vaults to pass validation, got errors: %v", res.Errors)
		}
	})

	t.Run("builtin pass, env, and keyring providers pass validation", func(t *testing.T) {
		builtinProvidersYAML := `vaults:
  pass_store:
    provider: pass
    vault_path: ~/.password-store
  proc_env:
    provider: env
  os_kr:
    provider: keyring`
		cfgPath := filepath.Join(tempDir, "builtin_providers.yaml")
		if err := os.WriteFile(cfgPath, []byte(builtinProvidersYAML), 0600); err != nil {
			t.Fatalf("failed to write builtin providers config: %v", err)
		}
		res, err := Validate(cfgPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected env, keyring, and pass providers to be valid, got errors: %v", res.Errors)
		}
	})

	t.Run("autoload wildcard glob pattern passes validation while broken regex fails", func(t *testing.T) {
		validGlobYAML := `autoload:
  - match: "*.sh"
    envs:
      - FOO: "bar"
  - match: "npm run *"
    envs:
      - BAR: "baz"`
		cfgPath := filepath.Join(tempDir, "autoload_glob.yaml")
		if err := os.WriteFile(cfgPath, []byte(validGlobYAML), 0600); err != nil {
			t.Fatalf("failed to write autoload glob config: %v", err)
		}
		res, err := Validate(cfgPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected wildcard glob autoload patterns to be valid, got errors: %v", res.Errors)
		}

		invalidRegexYAML := `autoload:
  - match: "^(aws"
    envs:
      - FOO: "bar"`
		badPath := filepath.Join(tempDir, "autoload_bad_regex.yaml")
		if err := os.WriteFile(badPath, []byte(invalidRegexYAML), 0600); err != nil {
			t.Fatalf("failed to write invalid regex config: %v", err)
		}
		badRes, err := Validate(badPath, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if badRes.IsValid() {
			t.Fatal("expected validation failure for malformed regex autoload pattern")
		}
	})
}

func TestValidate_ReviewRegressionCoverage(t *testing.T) {
	tempDir := t.TempDir()

	t.Run("all 12 unsupported vault keys are rejected with replacement hints", func(t *testing.T) {
		unsupportedCases := []struct {
			key  string
			yaml string
		}{
			{"include_fields", "include_fields: [\"*\"]"},
			{"exclude_fields", "exclude_fields: [\"Notes\"]"},
			{"mapping", "mapping:\n      - match: \"(.*)\"\n        to: \"$1\""},
			{"key_format", "key_format: env"},
			{"attributes", "attributes:\n      A: \"b\""},
			{"entities", "entities:\n      e1:\n        attributes:\n          A: \"b\""},
			{"single_entity", "single_entity: true"},
			{"entity_name", "entity_name: main"},
			{"entities_root_key", "entities_root_key: secrets"},
			{"searchable", "searchable: true"},
			{"resolve_values", "resolve_values: true"},
			{"source_vaults", "source_vaults: [env]"},
		}
		if len(unsupportedCases) != len(unsupportedVaultKeys) {
			t.Fatalf("test covers %d unsupported keys, want %d", len(unsupportedCases), len(unsupportedVaultKeys))
		}
		for _, tc := range unsupportedCases {
			t.Run(tc.key, func(t *testing.T) {
				cfgYAML := "vaults:\n  v:\n    provider: env\n    " + tc.yaml + "\n"
				p := filepath.Join(tempDir, "unsupported_"+tc.key+".yaml")
				if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
					t.Fatal(err)
				}
				res, err := Validate(p, false)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if res.IsValid() {
					t.Fatalf("expected unsupported key %q to fail validation", tc.key)
				}
				found := false
				for _, e := range res.Errors {
					if strings.Contains(e, tc.key) && strings.Contains(e, "unsupported key") && strings.Contains(e, "(") {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected replacement hint for %q, got errors: %v", tc.key, res.Errors)
				}
			})
		}
	})

	t.Run("strict mode rejects unknown fields inside templates.<name>", func(t *testing.T) {
		cfgYAML := `templates:
  bad_tmpl:
    driver: dotenv
    from_envs: app_env
    vault: env
`
		p := filepath.Join(tempDir, "strict_tmpl_unknown.yaml")
		if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		joined := strings.Join(res.Errors, "\n")
		if !strings.Contains(joined, `unknown field "from_envs"`) || !strings.Contains(joined, `unknown field "vault"`) {
			t.Fatalf("expected strict unknown field errors for from_envs and vault, got: %v", res.Errors)
		}
	})

	t.Run("driver template missing path/empty template aggregates with other errors", func(t *testing.T) {
		cfgYAML := `templates:
  empty_tmpl:
    driver: template
    vaults:
      - vault: env
        rules:
          - type: pass
            include: ["FOO"]
  missing_file_tmpl:
    driver: template
    path: does-not-exist.tmpl
    vaults:
      - vault: env
        rules:
          - type: pass
            include: ["FOO"]
  bad_dotenv:
    driver: dotenv
    from_env: nonexistent_env
`
		p := filepath.Join(tempDir, "aggregate_tmpl_errors.yaml")
		if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		joined := strings.Join(res.Errors, "\n")
		for _, want := range []string{
			`template "empty_tmpl": driver`,
			`template "missing_file_tmpl": file does not exist`,
			`template "bad_dotenv": from_env references unknown env "nonexistent_env"`,
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected aggregated error containing %q, got:\n%s", want, joined)
			}
		}
	})

	t.Run("driver validation error branches", func(t *testing.T) {
		cases := []struct {
			name    string
			yaml    string
			wantErr string
		}{
			{
				name:    "from_env rejected on template driver",
				yaml:    "envs:\n  e:\n    - vault: env\ntemplates:\n  t:\n    driver: template\n    template: \"ok\"\n    from_env: e\n",
				wantErr: "'from_env' is only valid when driver is `dotenv`",
			},
			{
				name:    "from_env rejected on json driver",
				yaml:    "envs:\n  e:\n    - vault: env\ntemplates:\n  t:\n    driver: json\n    from_env: e\n",
				wantErr: "'from_env' is only valid when driver is `dotenv`",
			},
			{
				name:    "from_env rejected on yaml driver",
				yaml:    "envs:\n  e:\n    - vault: env\ntemplates:\n  t:\n    driver: yaml\n    from_env: e\n",
				wantErr: "'from_env' is only valid when driver is `dotenv`",
			},
			{
				name:    "template rejected on json driver",
				yaml:    "templates:\n  t:\n    driver: json\n    template: \"hi\"\n",
				wantErr: "'template' and 'path' cannot be used with driver \"json\"",
			},
			{
				name:    "path rejected on yaml driver",
				yaml:    "templates:\n  t:\n    driver: yaml\n    path: foo.tmpl\n",
				wantErr: "'template' and 'path' cannot be used with driver \"yaml\"",
			},
			{
				name:    "template rejected on dotenv driver",
				yaml:    "templates:\n  t:\n    driver: dotenv\n    template: \"hi\"\n",
				wantErr: "'template' and 'path' cannot be used with driver `dotenv`",
			},
			{
				name:    "match rule missing match and value_match",
				yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          key: FOO\n",
				wantErr: "match rule requires 'match' or 'value_match'",
			},
			{
				name:    "match rule missing key",
				yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          match: \"^FOO$\"\n",
				wantErr: "match rule missing 'key'",
			},
			{
				name:    "set rule empty values",
				yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: set\n",
				wantErr: "set rule requires non-empty 'values'",
			},
			{
				name:    "invalid pass exclude glob",
				yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: pass\n          exclude: [\"[bad\"]\n",
				wantErr: "invalid exclude glob pattern",
			},
			{
				name:    "missing source vault",
				yaml:    "envs:\n  e:\n    - query: \"true\"\n",
				wantErr: "missing required field 'vault'",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := filepath.Join(tempDir, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
				if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
					t.Fatal(err)
				}
				res, err := Validate(p, true)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				joined := strings.Join(res.Errors, "\n")
				if !strings.Contains(joined, tc.wantErr) {
					t.Errorf("expected error containing %q, got:\n%s", tc.wantErr, joined)
				}
			})
		}
	})

	t.Run("wildcard pass warning fires for implicit and explicit env and keyring vaults", func(t *testing.T) {
		cfgYAML := `vaults:
  proc_env:
    provider: env
  os_kr:
    provider: keyring
envs:
  e_implicit:
    - vault: env
    - vault: keyring
      rules:
        - type: pass
  e_explicit:
    - vault: proc_env
    - vault: os_kr
      rules:
        - type: pass
`
		p := filepath.Join(tempDir, "flat_warnings.yaml")
		if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected valid config with warnings, got errors: %v", res.Errors)
		}
		if len(res.Warnings) != 4 {
			t.Fatalf("expected 4 wildcard pass warnings (implicit + explicit env/keyring), got %d: %v", len(res.Warnings), res.Warnings)
		}
	})
}

func TestValidatePR484ReviewFixes(t *testing.T) {
	tempDir := t.TempDir()
	emptyFile := filepath.Join(tempDir, "empty.tmpl")
	if err := os.WriteFile(emptyFile, []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	validFile := filepath.Join(tempDir, "valid.tmpl")
	if err := os.WriteFile(validFile, []byte("{{ .entries }}"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "strict unknown key in template vault source",
			yaml:    "templates:\n  t:\n    driver: json\n    vaults:\n      - vault: env\n        bogus_src: true\n",
			wantErr: `unknown field "bogus_src"`,
		},
		{
			name:    "strict unknown key in template vault rule",
			yaml:    "templates:\n  t:\n    driver: json\n    vaults:\n      - vault: env\n        rules:\n          - type: pass\n            bogus_rule: true\n",
			wantErr: `unknown field "bogus_rule"`,
		},
		{
			name:    "strict unknown key in vault cache mapping",
			yaml:    "vaults:\n  v:\n    provider: env\n    cache:\n      ttl: 5m\n      bogus_cache: true\n",
			wantErr: `unknown field "bogus_cache"`,
		},
		{
			name:    "builtin env vault name with mismatched provider",
			yaml:    "vaults:\n  env:\n    provider: keyring\n",
			wantErr: `built-in vault name "env" must use provider "env"`,
		},
		{
			name:    "builtin keyring vault name with mismatched provider",
			yaml:    "vaults:\n  keyring:\n    provider: env\n",
			wantErr: `built-in vault name "keyring" must use provider "keyring"`,
		},
		{
			name:    "template driver combining template and path",
			yaml:    "templates:\n  t:\n    driver: template\n    template: \"hello\"\n    path: \"" + filepath.ToSlash(validFile) + "\"\n",
			wantErr: "cannot specify both 'template' and 'path'",
		},
		{
			name:    "template driver with empty file at path",
			yaml:    "templates:\n  t:\n    driver: template\n    path: \"" + filepath.ToSlash(emptyFile) + "\"\n",
			wantErr: "is empty",
		},
		{
			name:    "template null scalar is not literal null",
			yaml:    "templates:\n  foo: null\n",
			wantErr: "requires 'template' or 'path'",
		},
		{
			name:    "pass rule with match field",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: pass\n          match: '^A'\n",
			wantErr: "pass rule cannot specify match/value_match/key/value fields",
		},
		{
			name:    "pass rule with values field",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: pass\n          values:\n            K: V\n",
			wantErr: "pass rule cannot specify 'values' field",
		},
		{
			name:    "match rule with include field",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          match: '^A'\n          key: 'B'\n          include: ['*']\n",
			wantErr: "match rule cannot specify include/exclude/key_format fields",
		},
		{
			name:    "match rule with values field",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          match: '^A'\n          key: 'B'\n          values:\n            K: V\n",
			wantErr: "match rule cannot specify 'values' field",
		},
		{
			name:    "set rule with key_format field",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: set\n          key_format: env\n          values:\n            K: V\n",
			wantErr: "set rule cannot specify include/exclude/key_format fields",
		},
		{
			name:    "set rule with match field",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: set\n          match: '^A'\n          values:\n            K: V\n",
			wantErr: "set rule cannot specify match/value_match/key/value fields",
		},
		{
			name:    "unsupported vault keys via YAML anchor alias",
			yaml:    "vaults:\n  base: &base_vault\n    provider: env\n    include_fields:\n      - FOO\n  aliased: *base_vault\n",
			wantErr: `vault "aliased": unsupported key "include_fields" (`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tempDir, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := Validate(p, true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			joined := strings.Join(res.Errors, "\n")
			if !strings.Contains(joined, tc.wantErr) {
				t.Errorf("expected error containing %q, got:\n%s", tc.wantErr, joined)
			}
		})
	}
}

func TestValidate_MatchRuleCapturePlaceholdersInTemplates(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "secrets.kdbx")
	if err := os.WriteFile(dbPath, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("accepts $N and ${N} capture placeholders in match key and value templates", func(t *testing.T) {
		cfgYAML := `vaults:
  work:
    provider: keepass
    vault_path: ` + dbPath + `
envs:
  mapped:
    - vault: work
      rules:
        - type: match
          match: "^env:(.*)$"
          key: "{{ upper $1 }}"
          value: "prefix-{{ lower ${1} }}-{{ .value }}"
        - type: match
          match: "^svc_([a-z]+)_([a-z]+)$"
          key: "{{ upper ${1} }}_{{ upper $2 }}"
        - type: match
          value_match: "^token:(.*)$"
          key: "TOKEN_{{ upper $1 }}"
          value: "{{ lower ${1} }}"
`
		p := filepath.Join(tempDir, "valid_captures.yaml")
		if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected valid config for capture placeholders in templates, got errors: %v", res.Errors)
		}
	})

	t.Run("rejects out-of-range capture placeholder and invalid template syntax", func(t *testing.T) {
		cfgYAML := `vaults:
  work:
    provider: keepass
    vault_path: ` + dbPath + `
envs:
  bad_captures:
    - vault: work
      rules:
        - type: match
          match: "^env:(.*)$"
          key: "{{ upper $2 }}"
        - type: match
          match: "^env:(.*)$"
          key: "{{ upper $1"
`
		p := filepath.Join(tempDir, "invalid_captures.yaml")
		if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.IsValid() {
			t.Fatal("expected validation errors for out-of-range capture and unclosed template")
		}
		joined := strings.Join(res.Errors, "\n")
		if !strings.Contains(joined, `$2`) {
			t.Errorf("expected out-of-range $2 error, got:\n%s", joined)
		}
		if !strings.Contains(joined, "template syntax error") {
			t.Errorf("expected template syntax error, got:\n%s", joined)
		}
	})
}

func TestValidate_AutoloadEnvsAndTemplates(t *testing.T) {
	tempDir := t.TempDir()

	validYAML := `envs:
  my_env:
    - vault: env
      rules:
        - type: pass
          include: ["FOO"]

templates:
  my_tmpl:
    driver: json
    vaults:
      - vault: env
        rules:
          - type: pass
            include: ["FOO"]

autoload:
  - match: "^app"
    envs:
      - "my_env"
      - LOG_LEVEL: "INFO"
        COMBINED: "{{ .FOO }}-ok"
    templates:
      - template: "my_tmpl"
        env_path: "APP_CFG"
        path: "/tmp/{{ .LOG_LEVEL }}.json"`
	validPath := filepath.Join(tempDir, "valid_autoload.yaml")
	_ = os.WriteFile(validPath, []byte(validYAML), 0600)
	res, err := Validate(validPath, true)
	if err != nil {
		t.Fatalf("Validate error: %v", err)
	}
	if !res.IsValid() {
		t.Fatalf("expected valid autoload config, got errors: %v", res.Errors)
	}

	invalidYAML := `envs:
  my_env:
    - vault: env
      rules:
        - type: pass
          include: ["FOO"]
templates:
  my_tmpl:
    driver: json
    vaults:
      - vault: env
        rules:
          - type: pass
            include: ["FOO"]
autoload:
  - match: "^app"
    envs:
      - "missing_env"
      - BAD: "{{ .bad | missingFunc }}"
    templates:
      - template: "missing_tmpl"
        env: "RAW"
        env_path: "CONFLICT"
      - template: "my_tmpl"
      - template: "my_tmpl"
        path: "{{ .bad | missingFunc }}"`
	badPath := filepath.Join(tempDir, "bad_autoload.yaml")
	_ = os.WriteFile(badPath, []byte(invalidYAML), 0600)
	badRes, err := Validate(badPath, true)
	if err != nil {
		t.Fatalf("Validate error: %v", err)
	}
	if badRes.IsValid() {
		t.Fatal("expected autoload validation errors, got none")
	}
	joined := strings.Join(badRes.Errors, "\n")
	for _, want := range []string{
		`unknown env "missing_env"`,
		`unknown template "missing_tmpl"`,
		`cannot combine 'env' with 'env_path' or 'path'`,
		`must set at least one of 'env', 'env_path', or 'path'`,
		`template syntax error`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected errors to contain %q, got:\n%s", want, joined)
		}
	}
}

func TestAutoloadEnvItem_AliasesAndJSONNullAndWhitespaceValidation(t *testing.T) {
	t.Run("YAML anchor and alias in autoload envs", func(t *testing.T) {
		yamlData := `
x_shared_inline: &shared_inline
  APP_ENV: "prod"
x_shared_name: &shared_name "base_env"
envs:
  base_env:
    - vault: env
      rules:
        - type: pass
          include: ["FOO"]
autoload:
  - match: "^deploy"
    envs:
      - *shared_name
      - *shared_inline
`
		tmp := filepath.Join(t.TempDir(), "alias.yaml")
		if err := os.WriteFile(tmp, []byte(yamlData), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(tmp)
		if err != nil {
			t.Fatalf("Load failed with YAML alias: %v", err)
		}
		if len(cfg.Autoload) != 1 || len(cfg.Autoload[0].Envs) != 2 {
			t.Fatalf("unexpected autoload envs: %#v", cfg.Autoload)
		}
		if cfg.Autoload[0].Envs[0].Name != "base_env" {
			t.Errorf("alias scalar Name = %q, want base_env", cfg.Autoload[0].Envs[0].Name)
		}
		if cfg.Autoload[0].Envs[1].Inline["APP_ENV"] != "prod" {
			t.Errorf("alias map APP_ENV = %q, want prod", cfg.Autoload[0].Envs[1].Inline["APP_ENV"])
		}
	})

	t.Run("JSON null rejected by AutoloadEnvItem.UnmarshalJSON", func(t *testing.T) {
		var item AutoloadEnvItem
		if err := item.UnmarshalJSON([]byte("null")); err == nil {
			t.Fatal("expected error unmarshaling JSON null into AutoloadEnvItem")
		}
		if err := item.UnmarshalJSON([]byte("  null  ")); err == nil {
			t.Fatal("expected error unmarshaling padded JSON null into AutoloadEnvItem")
		}
	})

	t.Run("validation rejects blank/invalid inline env keys and whitespace-only template targets", func(t *testing.T) {
		yamlData := `
templates:
  t1:
    driver: json
    vaults:
      - vault: env
        rules:
          - type: pass
            include: ["FOO"]
autoload:
  - match: "^run-app"
    envs:
      - "   ": "blank_key"
        "BAD=KEY": "has_equals"
    templates:
      - template: "   "
        env: "   "
        env_path: "  "
        path: "  "
`
		tmp := filepath.Join(t.TempDir(), "ws_bad.yaml")
		if err := os.WriteFile(tmp, []byte(yamlData), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(tmp, true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		joined := strings.Join(res.Errors, "\n")
		for _, want := range []string{
			"inline env key cannot be empty or whitespace",
			`inline env key "BAD=KEY" cannot contain '='`,
			"missing required field 'template'",
			"must set at least one of 'env', 'env_path', or 'path'",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("expected error containing %q, got:\n%s", want, joined)
			}
		}
	})
}

func TestValidateAutoloadTemplateReviewFixes(t *testing.T) {
	tempDir := t.TempDir()
	base := "templates:\n  cfg:\n    driver: json\n    vaults:\n      - vault: env\n        rules:\n          - type: pass\n            include: [\"A\"]\n"

	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "padded template name rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: \" cfg \"\n        env: APP_CFG\n",
			wantErr: "must not have leading or trailing whitespace",
		},
		{
			name:    "whitespace-only env with path rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        env: \"   \"\n        path: /tmp/out.json\n",
			wantErr: "invalid 'env' variable name",
		},
		{
			name:    "env with equals sign rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        env: \"FOO=BAR\"\n",
			wantErr: "invalid 'env' variable name",
		},
		{
			name:    "env_path with whitespace rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        env_path: \" CFG_PATH \"\n",
			wantErr: "invalid 'env_path' variable name",
		},
		{
			name:    "path with leading trailing whitespace rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        path: \" /tmp/out.json \"\n",
			wantErr: "invalid 'path'",
		},
		{
			name:    "persist true with env rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        env: APP_CFG\n        persist: true\n",
			wantErr: "'persist: true' cannot be combined with 'env'",
		},
		{
			name:    "duplicate env target rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        env: APP_CFG\n      - template: cfg\n        env: APP_CFG\n",
			wantErr: `duplicate environment variable target "APP_CFG"`,
		},
		{
			name:    "duplicate env and env_path target rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        env: APP_CFG\n      - template: cfg\n        env_path: APP_CFG\n",
			wantErr: `duplicate environment variable target "APP_CFG"`,
		},
		{
			name:    "duplicate literal path target rejected",
			yaml:    base + "autoload:\n  - match: app\n    templates:\n      - template: cfg\n        path: /tmp/out.json\n      - template: cfg\n        path: /tmp/./out.json\n",
			wantErr: "duplicate literal path target",
		},
		{
			name:    "padded inline env key rejected",
			yaml:    base + "autoload:\n  - match: app\n    envs:\n      - \" FOO \": bar\n",
			wantErr: "cannot contain whitespace",
		},
		{
			name:    "inline env key with internal whitespace rejected",
			yaml:    base + "autoload:\n  - match: app\n    envs:\n      - \"FOO BAR\": baz\n",
			wantErr: "cannot contain whitespace",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tempDir, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := Validate(p, true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			joined := strings.Join(res.Errors, "\n")
			if !strings.Contains(joined, tc.wantErr) {
				t.Errorf("expected error containing %q, got:\n%s", tc.wantErr, joined)
			}
		})
	}
}

func TestValidate_ExecPolicyAndContexts(t *testing.T) {
	tempDir := t.TempDir()
	workDir := filepath.Join(tempDir, "cwd")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	notADir := filepath.Join(tempDir, "not_a_dir.txt")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	helperName := "my-helper"
	if runtime.GOOS == "windows" {
		helperName += ".exe"
	}
	helperBin := filepath.Join(tempDir, helperName)
	if err := os.WriteFile(helperBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("valid exec config passes strict validation", func(t *testing.T) {
		yamlCfg := "exec:\n  enabled: true\n  timeout: 10s\n  max_output_bytes: 2048\n  inherit_env: false\n  cwd: " + filepath.ToSlash(workDir) + "\n  env:\n    CUSTOM_VAR: ok\n  allow:\n    - " + filepath.ToSlash(helperBin) + "\n  mask_output: false\n  allow_args:\n    " + filepath.ToSlash(helperBin) + ":\n      - [\"auth\", \"token\"]\nenvs:\n  app:\n    - vault: env\n      rules:\n        - type: set\n          values:\n            TOK: '{{ exec \"" + filepath.ToSlash(helperBin) + "\" \"auth\" \"token\" }}'\ntemplates:\n  tpl:\n    driver: template\n    template: '{{ exec (list \"" + filepath.ToSlash(helperBin) + "\" \"auth\" \"token\") }}'\nautoload:\n  - match: app\n    envs:\n      - INLINE_TOK: '{{ exec \"" + filepath.ToSlash(helperBin) + "\" \"auth\" \"token\" }}'\n    templates:\n      - template: tpl\n        path: '/tmp/{{ exec \"" + filepath.ToSlash(helperBin) + "\" \"auth\" \"token\" }}.cfg'\n"
		p := filepath.Join(tempDir, "valid_exec.yaml")
		if err := os.WriteFile(p, []byte(yamlCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("Validate failed: %v", err)
		}
		if !res.IsValid() || len(res.Warnings) != 0 {
			t.Fatalf("expected valid exec config with 0 warnings, got errors=%v warnings=%v", res.Errors, res.Warnings)
		}
	})

	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "non-bool enabled rejected",
			yaml:    "exec:\n  enabled: \"yes\"\n",
			wantErr: "exec.enabled: must be a boolean",
		},
		{
			name:    "unknown exec field rejected in strict mode",
			yaml:    "exec:\n  enabled: false\n  bogus_field: true\n",
			wantErr: "schema validation error",
		},
		{
			name:    "empty allow when enabled rejected",
			yaml:    "exec:\n  enabled: true\n",
			wantErr: "exec.allow: must be non-empty when exec is enabled",
		},
		{
			name:    "zero timeout rejected",
			yaml:    "exec:\n  enabled: false\n  timeout: 0s\n",
			wantErr: "exec.timeout: must be greater than zero",
		},
		{
			name:    "timeout over 60s rejected",
			yaml:    "exec:\n  enabled: false\n  timeout: 61s\n",
			wantErr: "exceeds maximum",
		},
		{
			name:    "invalid timeout rejected",
			yaml:    "exec:\n  enabled: false\n  timeout: nope\n",
			wantErr: "exec.timeout: invalid duration",
		},
		{
			name:    "zero max_output_bytes rejected",
			yaml:    "exec:\n  enabled: false\n  max_output_bytes: 0\n",
			wantErr: "exec.max_output_bytes: must be greater than zero",
		},
		{
			name:    "max_output_bytes over 16MiB rejected",
			yaml:    "exec:\n  enabled: false\n  max_output_bytes: 16777217\n",
			wantErr: "exceeds maximum",
		},
		{
			name:    "glob in allow rejected",
			yaml:    "exec:\n  enabled: true\n  allow: [\"/usr/bin/*\"]\n",
			wantErr: "globs are not allowed",
		},
		{
			name:    "relative path in allow rejected",
			yaml:    "exec:\n  enabled: true\n  allow: [\"./gh\"]\n",
			wantErr: "relative path",
		},
		{
			name:    "allow_args key missing from allow rejected",
			yaml:    "exec:\n  enabled: true\n  allow: [\"" + filepath.ToSlash(helperBin) + "\"]\n  allow_args:\n    other:\n      - [\"read\"]\n",
			wantErr: "is not present in exec.allow",
		},
		{
			name:    "empty prefix in allow_args rejected",
			yaml:    "exec:\n  enabled: true\n  allow: [\"" + filepath.ToSlash(helperBin) + "\"]\n  allow_args:\n    " + filepath.ToSlash(helperBin) + ":\n      - []\n",
			wantErr: "prefix must be non-empty",
		},
		{
			name:    "invalid env key rejected",
			yaml:    "exec:\n  enabled: false\n  env:\n    \"BAD=KEY\": val\n",
			wantErr: "invalid environment variable name",
		},
		{
			name:    "non-existent cwd rejected",
			yaml:    "exec:\n  enabled: false\n  cwd: /path/does/not/exist/exec_cwd\n",
			wantErr: "exec.cwd:",
		},
		{
			name:    "file as cwd rejected",
			yaml:    "exec:\n  enabled: false\n  cwd: " + filepath.ToSlash(notADir) + "\n",
			wantErr: "not a directory",
		},
		{
			name:    "exec in query rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      query: '{{ eq (exec \"id\") \"0\" }}'\n",
			wantErr: "exec is not allowed in query context",
		},
		{
			name:    "exec in pass rule rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: pass\n          include: ['{{ exec \"id\" }}']\n",
			wantErr: "exec is not allowed in pass rule context",
		},
		{
			name:    "exec in match key rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          match: \"^A$\"\n          key: '{{ exec \"id\" }}'\n",
			wantErr: "exec is not allowed in match key context",
		},
		{
			name:    "exec in match value rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          match: \"^A$\"\n          key: \"A\"\n          value: '{{ exec \"id\" }}'\n",
			wantErr: "exec is not allowed in match value context",
		},
		{
			name:    "exec in set key rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: set\n          values:\n            '{{ exec \"id\" }}': \"val\"\n",
			wantErr: "exec is not allowed in set key context",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tempDir, "exec_"+strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := Validate(p, true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			joined := strings.Join(res.Errors, "\n")
			if !strings.Contains(joined, tc.wantErr) {
				t.Errorf("expected error containing %q, got errors:\n%s", tc.wantErr, joined)
			}
		})
	}

	t.Run("missing binary in allow produces warning and fails strict doctor", func(t *testing.T) {
		p := filepath.Join(tempDir, "missing_bin.yaml")
		if err := os.WriteFile(p, []byte("exec:\n  enabled: true\n  allow: [\"definitely-missing-binary-xyz\"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("Validate failed: %v", err)
		}
		if !res.IsValid() {
			t.Fatalf("expected warning (not error) for missing binary, got errors: %v", res.Errors)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "definitely-missing-binary-xyz") {
			t.Fatalf("expected warning for missing binary, got: %v", res.Warnings)
		}
	})
}

func TestValidate_DynamicRefsPolicyAndQueryPurity(t *testing.T) {
	tempDir := t.TempDir()

	t.Run("valid dynamic_refs config passes strict validation", func(t *testing.T) {
		yamlCfg := `
vaults:
  work:
    provider: env
envs:
  app_env:
    - vault: work
      rules:
        - type: pass
          include: ["FOO"]
templates:
  base:
    driver: template
    template: '{{ resolveEnv "app_env" }}'
  main:
    driver: template
    template: '{{ resolveTemplate "base" }} {{ resolveVault "env" }} {{ resolveVault "keyring" }}'
templating:
  dynamic_refs:
    enabled: true
    allow:
      envs: ["app_env"]
      templates: ["*"]
      vaults: ["work", "env", "keyring"]
    max_depth: 64
`
		p := filepath.Join(tempDir, "valid_dyn.yaml")
		if err := os.WriteFile(p, []byte(yamlCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Validate(p, true)
		if err != nil {
			t.Fatalf("Validate failed: %v", err)
		}
		if !res.IsValid() || len(res.Warnings) != 0 {
			t.Fatalf("expected valid config with no warnings, got errors=%v warnings=%v", res.Errors, res.Warnings)
		}
	})

	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "non-bool enabled rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: \"yes\"\n",
			wantErr: "templating.dynamic_refs.enabled: must be a boolean",
		},
		{
			name:    "unknown dynamic_refs field rejected in strict mode",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: false\n    bogus: true\n",
			wantErr: "schema validation error",
		},
		{
			name:    "max_depth below 1 rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: true\n    max_depth: 0\n",
			wantErr: "templating.dynamic_refs.max_depth: must be at least 1",
		},
		{
			name:    "max_depth above 128 rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: true\n    max_depth: 129\n",
			wantErr: "exceeds maximum 128",
		},
		{
			name:    "unknown env in allow rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: true\n    allow:\n      envs: [\"missing_env\"]\n",
			wantErr: `unknown env "missing_env"`,
		},
		{
			name:    "unknown template in allow rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: true\n    allow:\n      templates: [\"missing_tmpl\"]\n",
			wantErr: `unknown template "missing_tmpl"`,
		},
		{
			name:    "unknown vault in allow rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: true\n    allow:\n      vaults: [\"missing_vault\"]\n",
			wantErr: `unknown vault "missing_vault"`,
		},
		{
			name:    "glob pattern in allow rejected",
			yaml:    "templating:\n  dynamic_refs:\n    enabled: true\n    allow:\n      envs: [\"app_*\"]\n",
			wantErr: "globs are not allowed",
		},
		{
			name:    "resolveEnv in query rejected even in untaken branch",
			yaml:    "envs:\n  e:\n    - vault: env\n      query: '{{ if false }}{{ resolveEnv \"e\" }}{{ end }}true'\n",
			wantErr: "resolveEnv is not allowed in query context",
		},
		{
			name:    "resolveVault in query rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      query: '{{ resolveVault \"env\" }}'\n",
			wantErr: "resolveVault is not allowed in query context",
		},
		{
			name:    "resolveTemplate in query rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      query: '{{ resolveTemplate \"t\" }}'\n",
			wantErr: "resolveTemplate is not allowed in query context",
		},
		{
			name:    "resolveEnv in set key rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: set\n          values:\n            '{{ resolveEnv \"e\" }}': \"val\"\n",
			wantErr: "resolveEnv is not allowed in set key context",
		},
		{
			name:    "resolveTemplate in match value rejected",
			yaml:    "envs:\n  e:\n    - vault: env\n      rules:\n        - type: match\n          match: \"^A$\"\n          key: \"A\"\n          value: '{{ resolveTemplate \"t\" }}'\n",
			wantErr: "resolveTemplate is not allowed in match value context",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tempDir, "dyn_"+strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := Validate(p, true)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			joined := strings.Join(res.Errors, "\n")
			if !strings.Contains(joined, tc.wantErr) {
				t.Errorf("expected error containing %q, got errors:\n%s", tc.wantErr, joined)
			}
		})
	}
}

func TestBuildStaticReferenceGraph_EdgesDynamicAndCycles(t *testing.T) {
	cfg := &Config{
		Envs: map[string][]VaultSourceConfig{
			"env_b": {
				{
					Vault: "env",
					Rules: []RuleConfig{
						{
							Type: "set",
							Values: map[string]string{
								"FROM_T": `{{ resolveTemplate "tmpl_a" }}`,
							},
						},
					},
				},
			},
		},
		Templates: map[string]TemplateConfig{
			"tmpl_a": {
				Driver:   "template",
				Template: `{{ resolveEnv "env_b" }}{{ resolveVault "work" }}{{ resolveEnv .dyn_name }}`,
			},
			"tmpl_missing": {
				Driver: "template",
				Path:   filepath.Join(t.TempDir(), "does-not-exist.tmpl"),
			},
		},
	}

	graph := BuildStaticReferenceGraph(cfg)
	if len(graph.Edges) != 3 {
		t.Fatalf("expected 3 static edges, got %+v", graph.Edges)
	}
	if len(graph.DynamicRefs) != 1 || graph.DynamicRefs[0].TargetKind != "env" {
		t.Fatalf("expected 1 dynamic env ref, got %+v", graph.DynamicRefs)
	}
	if len(graph.Cycles) != 1 {
		t.Fatalf("expected 1 static cycle, got %+v", graph.Cycles)
	}
	if len(graph.MissingTemplatePaths) != 1 || graph.MissingTemplatePaths[0].Template != "tmpl_missing" {
		t.Fatalf("expected 1 missing template path, got %+v", graph.MissingTemplatePaths)
	}
}
