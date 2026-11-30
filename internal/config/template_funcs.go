package config

import (
	"fmt"
	"strings"
	texttemplate "text/template"
	"text/template/parse"
)

// StandardTemplateFuncs returns a text/template FuncMap containing standard safe
// cloakenv helper functions for compile-time template syntax validation.
func StandardTemplateFuncs() texttemplate.FuncMap {
	shquotePlaceholder := func(s string) string { return fmt.Sprintf("'%s'", s) }
	return texttemplate.FuncMap{
		"hasTag":          func(tag string, tags any) bool { return false },
		"default":         func(fallback any, given ...any) any { return fallback },
		"coalesce":        func(vals ...any) string { return "" },
		"list":            func(items ...any) []any { return items },
		"toEnv":           func(m any) (string, error) { return "", nil },
		"toKv":            func(m any) (string, error) { return "", nil },
		"toJSON":          func(v any) (string, error) { return "", nil },
		"toJson":          func(v any) (string, error) { return "", nil },
		"json":            func(v any) (string, error) { return "", nil },
		"fromJSON":        func(str string) (any, error) { return nil, nil },
		"fromJson":        func(str string) (any, error) { return nil, nil },
		"toYAML":          func(v any) (string, error) { return "", nil },
		"toYaml":          func(v any) (string, error) { return "", nil },
		"yaml":            func(v any) (string, error) { return "", nil },
		"fromYAML":        func(str string) (any, error) { return nil, nil },
		"fromYaml":        func(str string) (any, error) { return nil, nil },
		"upper":           strings.ToUpper,
		"lower":           strings.ToLower,
		"env":             func(s string) string { return strings.ToUpper(s) },
		"snake":           func(s string) string { return strings.ToLower(s) },
		"kebab":           func(s string) string { return strings.ToLower(s) },
		"keys":            func(m any) ([]string, error) { return nil, nil },
		"values":          func(m any) ([]any, error) { return nil, nil },
		"join":            func(sep string, v any) (string, error) { return "", nil },
		"shquote":         shquotePlaceholder,
		"shellQuote":      shquotePlaceholder,
		"exec":            func(args ...any) (string, error) { return "", nil },
		"resolveEnv":      func(name any) (map[string]string, error) { return nil, nil },
		"resolveVault":    func(name any, query ...any) ([]map[string]any, error) { return nil, nil },
		"resolveTemplate": func(name any) (string, error) { return "", nil },
	}
}

// TemplateUsesFunc reports whether any template tree inside t invokes or references fnName.
func TemplateUsesFunc(t *texttemplate.Template, fnName string) bool {
	if t == nil || fnName == "" {
		return false
	}
	for _, sub := range t.Templates() {
		if sub.Tree != nil && sub.Tree.Root != nil && parseNodeUsesFunc(sub.Tree.Root, fnName) {
			return true
		}
	}
	return false
}

func parseNodeUsesFunc(node parse.Node, fnName string) bool {
	if node == nil {
		return false
	}
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return false
		}
		for _, child := range n.Nodes {
			if parseNodeUsesFunc(child, fnName) {
				return true
			}
		}
	case *parse.ActionNode:
		return parseNodeUsesFunc(n.Pipe, fnName)
	case *parse.PipeNode:
		if n == nil {
			return false
		}
		for _, cmd := range n.Cmds {
			if parseNodeUsesFunc(cmd, fnName) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if parseNodeUsesFunc(arg, fnName) {
				return true
			}
		}
	case *parse.IdentifierNode:
		return n.Ident == fnName
	case *parse.ChainNode:
		return parseNodeUsesFunc(n.Node, fnName)
	case *parse.IfNode:
		return parseNodeUsesFunc(n.Pipe, fnName) || parseNodeUsesFunc(n.List, fnName) || parseNodeUsesFunc(n.ElseList, fnName)
	case *parse.RangeNode:
		return parseNodeUsesFunc(n.Pipe, fnName) || parseNodeUsesFunc(n.List, fnName) || parseNodeUsesFunc(n.ElseList, fnName)
	case *parse.WithNode:
		return parseNodeUsesFunc(n.Pipe, fnName) || parseNodeUsesFunc(n.List, fnName) || parseNodeUsesFunc(n.ElseList, fnName)
	case *parse.TemplateNode:
		return parseNodeUsesFunc(n.Pipe, fnName)
	}
	return false
}
