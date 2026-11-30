package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	texttemplate "text/template"
	"text/template/parse"
)

// StaticRefNode identifies a node in the static configuration reference graph.
type StaticRefNode struct {
	Kind string // "env", "template", "vault", "autoload"
	Name string
}

// String returns a canonical human-readable label such as `template "base"`.
func (n StaticRefNode) String() string {
	if n.Name == "" {
		return n.Kind
	}
	return fmt.Sprintf("%s %q", n.Kind, n.Name)
}

func (n StaticRefNode) key() string {
	return n.Kind + ":" + n.Name
}

// StaticRefEdge represents a static or dynamic-named reference from one resource to another.
type StaticRefEdge struct {
	From       StaticRefNode
	TargetKind string // "env", "template", "vault"
	TargetName string // empty when Dynamic is true
	Dynamic    bool
	ViaStatic  bool // true for static links such as dotenv from_env
}

// MissingTemplatePath records an unreadable or missing template file path.
type MissingTemplatePath struct {
	Template string
	Path     string
	Err      error
}

// StaticRefGraph summarizes static edges, dynamic-name calls, cycles, and missing paths.
type StaticRefGraph struct {
	Edges                []StaticRefEdge
	DynamicRefs          []StaticRefEdge
	Cycles               [][]StaticRefNode
	MissingTemplatePaths []MissingTemplatePath
}

// ExtractTemplateDynamicRefs parses tmplStr using StandardTemplateFuncs and returns
// every static or dynamic-name call to resolveEnv, resolveVault, or resolveTemplate.
func ExtractTemplateDynamicRefs(name, tmplStr string) ([]StaticRefEdge, error) {
	if !strings.Contains(tmplStr, "{{") {
		return nil, nil
	}
	t, err := texttemplate.New(name).Funcs(StandardTemplateFuncs()).Parse(tmplStr)
	if err != nil {
		return nil, err
	}
	var refs []StaticRefEdge
	for _, sub := range t.Templates() {
		if sub.Tree != nil && sub.Tree.Root != nil {
			collectDynamicRefsFromNode(sub.Tree.Root, &refs)
		}
	}
	return refs, nil
}

func collectDynamicRefsFromNode(node parse.Node, refs *[]StaticRefEdge) {
	if node == nil {
		return
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, child := range n.Nodes {
			collectDynamicRefsFromNode(child, refs)
		}
	case *parse.ActionNode:
		collectDynamicRefsFromNode(n.Pipe, refs)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, cmd := range n.Cmds {
			collectDynamicRefsFromNode(cmd, refs)
		}
	case *parse.CommandNode:
		if len(n.Args) > 0 {
			if ident, ok := n.Args[0].(*parse.IdentifierNode); ok {
				if targetKind := dynamicRefTargetKind(ident.Ident); targetKind != "" {
					edge := StaticRefEdge{
						TargetKind: targetKind,
						Dynamic:    true,
					}
					if len(n.Args) >= 2 {
						if strNode, ok := n.Args[1].(*parse.StringNode); ok {
							edge.TargetName = strNode.Text
							edge.Dynamic = false
						}
					}
					*refs = append(*refs, edge)
				}
			}
		}
		for _, arg := range n.Args {
			collectDynamicRefsFromNode(arg, refs)
		}
	case *parse.ChainNode:
		collectDynamicRefsFromNode(n.Node, refs)
	case *parse.IfNode:
		collectDynamicRefsFromNode(n.Pipe, refs)
		collectDynamicRefsFromNode(n.List, refs)
		collectDynamicRefsFromNode(n.ElseList, refs)
	case *parse.RangeNode:
		collectDynamicRefsFromNode(n.Pipe, refs)
		collectDynamicRefsFromNode(n.List, refs)
		collectDynamicRefsFromNode(n.ElseList, refs)
	case *parse.WithNode:
		collectDynamicRefsFromNode(n.Pipe, refs)
		collectDynamicRefsFromNode(n.List, refs)
		collectDynamicRefsFromNode(n.ElseList, refs)
	case *parse.TemplateNode:
		collectDynamicRefsFromNode(n.Pipe, refs)
	}
}

func dynamicRefTargetKind(fnName string) string {
	switch fnName {
	case "resolveEnv":
		return "env"
	case "resolveVault":
		return "vault"
	case "resolveTemplate":
		return "template"
	default:
		return ""
	}
}

// BuildStaticReferenceGraph constructs a deterministic static reference graph and
// detects cycles across configured envs, templates, and autoload rules.
func BuildStaticReferenceGraph(cfg *Config) StaticRefGraph {
	var graph StaticRefGraph
	if cfg == nil {
		return graph
	}

	baseDir := ""
	if cfg.ConfigPath != "" {
		baseDir = filepath.Dir(cfg.ConfigPath)
	}

	adj := make(map[string][]StaticRefNode)
	nodesByKey := make(map[string]StaticRefNode)
	seenEdges := make(map[string]struct{})
	seenDyn := make(map[string]struct{})

	addRefs := func(from StaticRefNode, label, tmplStr string) {
		refs, err := ExtractTemplateDynamicRefs(label, tmplStr)
		if err != nil {
			return
		}
		nodesByKey[from.key()] = from
		for _, ref := range refs {
			if ref.Dynamic {
				dynKey := from.key() + "->*" + ref.TargetKind
				if _, ok := seenDyn[dynKey]; !ok {
					seenDyn[dynKey] = struct{}{}
					graph.DynamicRefs = append(graph.DynamicRefs, StaticRefEdge{
						From:       from,
						TargetKind: ref.TargetKind,
						Dynamic:    true,
					})
				}
				continue
			}
			to := StaticRefNode{Kind: ref.TargetKind, Name: ref.TargetName}
			nodesByKey[to.key()] = to
			edgeKey := from.key() + "->" + to.key()
			if _, ok := seenEdges[edgeKey]; !ok {
				seenEdges[edgeKey] = struct{}{}
				graph.Edges = append(graph.Edges, StaticRefEdge{
					From:       from,
					TargetKind: to.Kind,
					TargetName: to.Name,
				})
				if to.Kind == "env" || to.Kind == "template" {
					adj[from.key()] = append(adj[from.key()], to)
				}
			}
		}
	}

	// 1. Inspect envs (set rule values)
	envNames := make([]string, 0, len(cfg.Envs))
	for name := range cfg.Envs {
		envNames = append(envNames, name)
	}
	slices.Sort(envNames)
	for _, envName := range envNames {
		from := StaticRefNode{Kind: "env", Name: envName}
		for sIdx, src := range cfg.Envs[envName] {
			for rIdx, rule := range src.Rules {
				if rule.Type != "set" || len(rule.Values) == 0 {
					continue
				}
				valKeys := make([]string, 0, len(rule.Values))
				for k := range rule.Values {
					valKeys = append(valKeys, k)
				}
				slices.Sort(valKeys)
				for _, k := range valKeys {
					addRefs(from, fmt.Sprintf("env.%s.%d.%d.%s", envName, sIdx, rIdx, k), rule.Values[k])
				}
			}
		}
	}

	// 2. Inspect templates (dotenv from_env, template body/path, and set rule values)
	tmplNames := make([]string, 0, len(cfg.Templates))
	for name := range cfg.Templates {
		tmplNames = append(tmplNames, name)
	}
	slices.Sort(tmplNames)
	for _, tmplName := range tmplNames {
		tmpl := cfg.Templates[tmplName]
		from := StaticRefNode{Kind: "template", Name: tmplName}
		nodesByKey[from.key()] = from
		driver := tmpl.EffectiveDriver()
		if driver == "dotenv" && tmpl.FromEnv != "" {
			to := StaticRefNode{Kind: "env", Name: tmpl.FromEnv}
			nodesByKey[to.key()] = to
			edgeKey := from.key() + "->" + to.key()
			if _, ok := seenEdges[edgeKey]; !ok {
				seenEdges[edgeKey] = struct{}{}
				graph.Edges = append(graph.Edges, StaticRefEdge{
					From:       from,
					TargetKind: "env",
					TargetName: tmpl.FromEnv,
					ViaStatic:  true,
				})
				adj[from.key()] = append(adj[from.key()], to)
			}
		}
		if driver == "template" {
			content := tmpl.Template
			if content == "" && tmpl.Path != "" {
				resolvedPath := expandHome(tmpl.Path)
				if !filepath.IsAbs(resolvedPath) && baseDir != "" {
					resolvedPath = filepath.Join(baseDir, resolvedPath)
				}
				resolvedPath = filepath.Clean(resolvedPath)
				data, err := os.ReadFile(resolvedPath) //nolint:gosec // operator-configured template path
				if err != nil {
					graph.MissingTemplatePaths = append(graph.MissingTemplatePaths, MissingTemplatePath{
						Template: tmplName,
						Path:     tmpl.Path,
						Err:      err,
					})
				} else {
					content = string(data)
				}
			}
			if content != "" {
				addRefs(from, "template."+tmplName, content)
			}
		}
		for sIdx, src := range tmpl.Vaults {
			for rIdx, rule := range src.Rules {
				if rule.Type != "set" || len(rule.Values) == 0 {
					continue
				}
				valKeys := make([]string, 0, len(rule.Values))
				for k := range rule.Values {
					valKeys = append(valKeys, k)
				}
				slices.Sort(valKeys)
				for _, k := range valKeys {
					addRefs(from, fmt.Sprintf("template.%s.%d.%d.%s", tmplName, sIdx, rIdx, k), rule.Values[k])
				}
			}
		}
	}

	// 3. Inspect autoload inline env and path templates
	for aIdx, rule := range cfg.Autoload {
		from := StaticRefNode{Kind: "autoload", Name: fmt.Sprintf("#%d", aIdx+1)}
		for eIdx, item := range rule.Envs {
			if len(item.Inline) == 0 {
				continue
			}
			ks := make([]string, 0, len(item.Inline))
			for k := range item.Inline {
				ks = append(ks, k)
			}
			slices.Sort(ks)
			for _, k := range ks {
				addRefs(from, fmt.Sprintf("autoload.%d.env.%d.%s", aIdx, eIdx, k), item.Inline[k])
			}
		}
		for tIdx, att := range rule.Templates {
			if att.Path != "" {
				addRefs(from, fmt.Sprintf("autoload.%d.template.%d.path", aIdx, tIdx), att.Path)
			}
		}
	}

	// Sort adjacency lists deterministically and detect cycles across env/template nodes.
	allKeys := make([]string, 0, len(nodesByKey))
	for k, n := range nodesByKey {
		if n.Kind == "env" || n.Kind == "template" {
			allKeys = append(allKeys, k)
		}
	}
	slices.Sort(allKeys)
	for _, k := range allKeys {
		slices.SortFunc(adj[k], func(a, b StaticRefNode) int {
			return strings.Compare(a.key(), b.key())
		})
	}

	state := make(map[string]int, len(allKeys)) // 0=unvisited, 1=visiting, 2=visited
	var stack []StaticRefNode
	seenCycles := make(map[string]struct{})

	var dfs func(key string)
	dfs = func(key string) {
		state[key] = 1
		node := nodesByKey[key]
		stack = append(stack, node)
		for _, next := range adj[key] {
			nKey := next.key()
			switch state[nKey] {
			case 1:
				startIdx := -1
				for i, s := range stack {
					if s.key() == nKey {
						startIdx = i
						break
					}
				}
				if startIdx >= 0 {
					cycle := make([]StaticRefNode, 0, len(stack)-startIdx+1)
					cycle = append(cycle, stack[startIdx:]...)
					cycle = append(cycle, next)
					sig := canonicalCycleSignature(cycle[:len(cycle)-1])
					if _, exists := seenCycles[sig]; !exists {
						seenCycles[sig] = struct{}{}
						graph.Cycles = append(graph.Cycles, cycle)
					}
				}
			case 0:
				dfs(nKey)
			}
		}
		stack = stack[:len(stack)-1]
		state[key] = 2
	}

	for _, k := range allKeys {
		if state[k] == 0 {
			dfs(k)
		}
	}

	return graph
}

func canonicalCycleSignature(cycle []StaticRefNode) string {
	if len(cycle) == 0 {
		return ""
	}
	minIdx := 0
	for i := 1; i < len(cycle); i++ {
		if cycle[i].key() < cycle[minIdx].key() {
			minIdx = i
		}
	}
	parts := make([]string, 0, len(cycle))
	for i := range len(cycle) {
		parts = append(parts, cycle[(minIdx+i)%len(cycle)].key())
	}
	return strings.Join(parts, "->")
}
