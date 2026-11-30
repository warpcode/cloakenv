package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/warpcode/cloakenv/internal/config"
	"github.com/warpcode/cloakenv/internal/runner"
	"github.com/warpcode/cloakenv/internal/utils"
)

var findStaleEphemeralFiles = runner.FindStaleEphemeralFiles

// PrintDoctorHelpTo prints usage help for the doctor subcommand to the provided writer.
func PrintDoctorHelpTo(w io.Writer) {
	fmt.Fprintln(w, `Usage:
  cloakenv doctor [--strict]

Description:
  Diagnose environment, configuration validity, and vault reachability.
  Validates YAML syntax, schema conformity, file existence, regexes, and templates,
  checks cache directory permissions (0700), and inspects provider dependencies and
  vault reachability without leaking secret values.

Flags:
  --strict    Enforce strict schema checking (reject unknown fields) and fail on warnings`)
}

// DoctorCmd handles "cloakenv doctor [--strict]".
func DoctorCmd(args []string, cfg *config.Config, stdout, stderr io.Writer) int {
	if utils.HasHelpFlag(args) {
		PrintDoctorHelpTo(stdout)
		return 0
	}

	var strict bool
	parser := NewFlagParser()
	parser.Bool([]string{"--strict"}, &strict)

	rem, err := parser.Parse(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	if len(rem) > 0 {
		fmt.Fprintf(stderr, "Unexpected arguments for 'doctor': %v\n", rem)
		return 1
	}

	if cfg == nil {
		cfg = &config.Config{}
	}

	hasErrors := false
	hasWarnings := false

	fmt.Fprintln(stdout, "Cloakenv Doctor Diagnostic Report")
	fmt.Fprintln(stdout, strings.Repeat("-", 40))

	// 1. Config path & full validation
	cfgPath := cfg.ConfigPath
	if cfgPath == "" {
		if defaultPath, pathErr := config.DefaultConfigPath(); pathErr == nil {
			cfgPath = defaultPath
		}
	}

	fmt.Fprintf(stdout, "Configuration Path: %s\n", cfgPath)
	validatedConfigFile := false
	if cfgPath == "" {
		fmt.Fprintln(stdout, "  [WARN] Configuration path could not be resolved")
		hasWarnings = true
	} else if _, statErr := os.Stat(cfgPath); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			fmt.Fprintf(stdout, "  [WARN] Configuration file does not exist: %s\n", cfgPath)
			hasWarnings = true
		} else {
			fmt.Fprintf(stderr, "  [FAIL] Cannot access configuration file %s: %v\n", cfgPath, statErr)
			hasErrors = true
		}
	} else {
		validatedConfigFile = true
		res, valErr := config.Validate(cfgPath, strict)
		if valErr != nil {
			fmt.Fprintf(stderr, "  [FAIL] Configuration check failed: %v\n", valErr)
			hasErrors = true
		} else {
			for _, w := range res.Warnings {
				fmt.Fprintf(stdout, "  [WARN] %s\n", w)
				hasWarnings = true
			}
			for _, e := range res.Errors {
				fmt.Fprintf(stderr, "  [FAIL] %s\n", e)
				hasErrors = true
			}
			if res.IsValid() {
				fmt.Fprintln(stdout, "  [OK] Configuration is valid.")
			}
		}
	}

	// 2. Check cache directory permissions (0700)
	prefix := cfg.KeyringPrefix()
	var cacheDir string
	if userCache, err := os.UserCacheDir(); err == nil {
		cacheDir = filepath.Join(userCache, prefix)
	} else if home, err := os.UserHomeDir(); err == nil {
		cacheDir = filepath.Join(home, ".cache", prefix)
	} else {
		cacheDir = prefix // fallback
	}

	fmt.Fprintf(stdout, "Cache Directory: %s\n", cacheDir)
	if info, err := os.Stat(cacheDir); err == nil {
		if info.Mode().Perm() == 0700 {
			fmt.Fprintln(stdout, "  [OK] Cache directory permissions are 0700")
		} else {
			fmt.Fprintf(stdout, "  [WARN] Cache directory permissions are %04o (expected 0700)\n", info.Mode().Perm())
			hasWarnings = true
		}
	} else if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(stdout, "  [INFO] Cache directory does not exist yet")
	} else {
		fmt.Fprintf(stdout, "  [ERROR] Cannot access cache directory: %v\n", err)
		hasErrors = true
	}

	// 3. Vault reachability & provider dependencies
	fmt.Fprintln(stdout, "\nVault Reachability:")
	if len(cfg.Vaults) == 0 {
		fmt.Fprintln(stdout, "  No vaults configured.")
	} else {
		vaultNames := make([]string, 0, len(cfg.Vaults))
		for name := range cfg.Vaults {
			vaultNames = append(vaultNames, name)
		}
		slices.Sort(vaultNames)

		for _, name := range vaultNames {
			vault := cfg.Vaults[name]
			fmt.Fprintf(stdout, "  Vault %q (provider: %s):\n", name, vault.Provider)

			switch vault.Provider {
			case "keepass":
				if vault.VaultPath != "" {
					if info, err := os.Stat(vault.VaultPath); err == nil {
						if info.IsDir() {
							fmt.Fprintf(stdout, "    [ERROR] Vault path %q is a directory, not a file\n", vault.VaultPath)
							hasErrors = true
						} else {
							fmt.Fprintln(stdout, "    [OK] Vault file exists and is accessible")
						}
					} else {
						fmt.Fprintf(stdout, "    [ERROR] Vault file not accessible: %v\n", err)
						hasErrors = true
					}
				} else {
					fmt.Fprintln(stdout, "    [ERROR] Missing vault_path")
					hasErrors = true
				}

				if vault.Provider == "keepass" && vault.KeyFile != "" {
					if info, err := os.Stat(vault.KeyFile); err == nil {
						if info.IsDir() {
							fmt.Fprintf(stdout, "    [ERROR] Key file %q is a directory, not a file\n", vault.KeyFile)
							hasErrors = true
						} else {
							fmt.Fprintln(stdout, "    [OK] Key file exists and is accessible")
						}
					} else {
						fmt.Fprintf(stdout, "    [ERROR] Key file not accessible: %v\n", err)
						hasErrors = true
					}
				}
			case "pass":
				storeDir := vault.VaultPath
				if storeDir == "" {
					storeDir = os.Getenv("PASSWORD_STORE_DIR")
				}
				if storeDir == "" {
					if home, err := os.UserHomeDir(); err == nil {
						storeDir = filepath.Join(home, ".password-store")
					}
				}
				if storeDir != "" {
					if strings.HasPrefix(storeDir, "~/") {
						if home, err := os.UserHomeDir(); err == nil {
							storeDir = filepath.Join(home, storeDir[2:])
						}
					}
					storeDir = filepath.Clean(storeDir)
				}
				if storeDir == "" {
					fmt.Fprintln(stdout, "    [ERROR] Cannot determine password store directory")
					hasErrors = true
				} else {
					info, err := os.Stat(storeDir) //nolint:gosec // operator-configured password store directory or env var
					if err == nil {
						if !info.IsDir() {
							fmt.Fprintf(stdout, "    [ERROR] Password store path %q is not a directory\n", storeDir)
							hasErrors = true
						} else {
							fmt.Fprintln(stdout, "    [OK] Password store directory exists and is accessible")
						}
					} else {
						fmt.Fprintf(stdout, "    [ERROR] Password store directory not accessible: %v\n", err)
						hasErrors = true
					}
				}

				if _, err := exec.LookPath("gpg"); err != nil {
					fmt.Fprintln(stdout, "    [WARN] 'gpg' binary not found in PATH (required to decrypt pass entries)")
					hasWarnings = true
				} else {
					fmt.Fprintln(stdout, "    [OK] 'gpg' binary available in PATH")
				}
			case "env":
				fmt.Fprintln(stdout, "    [OK] Process environment provider (in-memory)")
			case "keyring":
				fmt.Fprintln(stdout, "    [OK] OS keyring provider")
			case "vault":
				if vault.Address == "" {
					fmt.Fprintln(stdout, "    [ERROR] Missing Vault address")
					hasErrors = true
				} else {
					fmt.Fprintln(stdout, "    [OK] HashiCorp Vault configured (reachability check deferred to runtime)")
				}
			default:
				fmt.Fprintf(stdout, "    [ERROR] Unknown provider %q\n", vault.Provider)
				hasErrors = true
			}
		}
	}

	// 4. Exec Policy (non-executing allowlist resolution)
	fmt.Fprintln(stdout, "\nExec Policy:")
	if !cfg.Exec.Enabled {
		fmt.Fprintln(stdout, "  [INFO] Disabled (exec.enabled is false)")
	} else {
		if len(cfg.Exec.Allow) == 0 {
			fmt.Fprintln(stdout, "  [ERROR] exec.enabled is true but exec.allow is empty")
			hasErrors = true
		}
		if cfg.Exec.Cwd != "" {
			if info, statErr := os.Stat(cfg.Exec.Cwd); statErr != nil {
				fmt.Fprintf(stdout, "  [ERROR] exec.cwd %q is not accessible: %v\n", cfg.Exec.Cwd, statErr)
				hasErrors = true
			} else if !info.IsDir() {
				fmt.Fprintf(stdout, "  [ERROR] exec.cwd %q is not a directory\n", cfg.Exec.Cwd)
				hasErrors = true
			} else {
				fmt.Fprintf(stdout, "  [OK] exec.cwd %q is an accessible directory\n", cfg.Exec.Cwd)
			}
		}
		allowSet := make(map[string]bool, len(cfg.Exec.Allow))
		for _, allowEntry := range cfg.Exec.Allow {
			allowSet[allowEntry] = true
			trimmed := strings.TrimSpace(allowEntry)
			if trimmed == "" || allowEntry != trimmed || strings.ContainsRune(trimmed, 0) || strings.ContainsAny(trimmed, "\r\n") || strings.ContainsAny(trimmed, "*?[") || trimmed == "." || trimmed == ".." {
				fmt.Fprintf(stdout, "  [ERROR] %q is not a valid bare name or absolute path (allowlisted=true)\n", allowEntry)
				hasErrors = true
				continue
			}
			isAbs := filepath.IsAbs(trimmed)
			hasSep := strings.ContainsRune(trimmed, '/') || strings.ContainsRune(trimmed, filepath.Separator)
			if !isAbs && hasSep {
				fmt.Fprintf(stdout, "  [ERROR] %q is a relative path and is blocked (allowlisted=true)\n", allowEntry)
				hasErrors = true
				continue
			}
			resolved, lookErr := exec.LookPath(trimmed)
			if lookErr != nil {
				if errors.Is(lookErr, exec.ErrDot) {
					fmt.Fprintf(stdout, "  [ERROR] %q resolves via current directory (exec.ErrDot) (allowlisted=true, blocked)\n", allowEntry)
					hasErrors = true
				} else {
					fmt.Fprintf(stdout, "  [WARN] %q not found in PATH (allowlisted=true): %v\n", allowEntry, lookErr)
					hasWarnings = true
				}
				continue
			}
			absPath, absErr := filepath.Abs(resolved)
			if absErr != nil {
				absPath = resolved
			}
			fmt.Fprintf(stdout, "  [OK] %q -> %s (allowlisted=true)\n", allowEntry, absPath)
		}
		if len(cfg.Exec.AllowArgs) > 0 {
			argKeys := make([]string, 0, len(cfg.Exec.AllowArgs))
			for k := range cfg.Exec.AllowArgs {
				argKeys = append(argKeys, k)
			}
			slices.Sort(argKeys)
			for _, k := range argKeys {
				if !allowSet[k] {
					fmt.Fprintf(stdout, "  [ERROR] allow_args key %q is not allowlisted (allowlisted=false)\n", k)
					hasErrors = true
				}
			}
		}
	}

	// 5. Dynamic References & Static Reference Graph
	fmt.Fprintln(stdout, "\nDynamic References:")
	if !cfg.Templating.DynamicRefs.Enabled {
		fmt.Fprintln(stdout, "  [INFO] Disabled (templating.dynamic_refs.enabled is false)")
	} else {
		dynCfg := cfg.Templating.DynamicRefs
		fmt.Fprintf(stdout, "  [OK] Enabled (max_depth=%d, allow_envs=%v, allow_templates=%v, allow_vaults=%v)\n",
			dynCfg.EffectiveMaxDepth(), dynCfg.Allow.Envs, dynCfg.Allow.Templates, dynCfg.Allow.Vaults)
	}
	refGraph := config.BuildStaticReferenceGraph(cfg)
	if !validatedConfigFile {
		for _, mp := range refGraph.MissingTemplatePaths {
			fmt.Fprintf(stdout, "  [ERROR] template %q: file %q is not accessible: %v\n", mp.Template, mp.Path, mp.Err)
			hasErrors = true
		}
	}
	if len(refGraph.Edges) > 0 {
		fmt.Fprintln(stdout, "  Static reference graph:")
		for _, edge := range refGraph.Edges {
			fmt.Fprintf(stdout, "    - %s -> %s %q\n", edge.From.String(), edge.TargetKind, edge.TargetName)
		}
	}
	for _, dyn := range refGraph.DynamicRefs {
		fnName := "resolve" + strings.ToUpper(dyn.TargetKind[:1]) + dyn.TargetKind[1:]
		fmt.Fprintf(stdout, "  [INFO] %s contains dynamic %s reference (runtime check only)\n", dyn.From.String(), fnName)
	}
	for _, cycle := range refGraph.Cycles {
		parts := make([]string, len(cycle))
		for i, node := range cycle {
			parts[i] = node.String()
		}
		fmt.Fprintf(stdout, "  [WARN] Static reference cycle detected: %s\n", strings.Join(parts, " -> "))
		hasWarnings = true
	}

	// 6. Stale ephemeral template files
	fmt.Fprintln(stdout, "\nEphemeral Files:")
	staleFiles := findStaleEphemeralFiles()
	if len(staleFiles) == 0 {
		fmt.Fprintln(stdout, "  [OK] No stale ephemeral files found")
	} else {
		for _, sf := range staleFiles {
			fmt.Fprintf(stdout, "  [WARN] Stale ephemeral file found: %s (from an aborted run; remove manually if no cloakenv process is active)\n", sf)
			hasWarnings = true
		}
	}

	fmt.Fprintln(stdout, strings.Repeat("-", 40))
	if hasErrors {
		fmt.Fprintln(stdout, "Diagnostics completed with errors.")
		return 1
	}
	if strict && hasWarnings {
		fmt.Fprintln(stdout, "Diagnostics completed with warnings (strict mode enabled).")
		return 1
	}

	fmt.Fprintln(stdout, "Diagnostics completed successfully.")
	return 0
}
