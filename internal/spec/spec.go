// Package spec reads SociVai's OpenAPI file (embedded at build time from the API's /v1/openapi.json): each operation
// is one tool of the API's one tool list, so each is one command, named as MCP names it.
package spec

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed openapi.json
var raw []byte

// TSchema is the part of a JSON Schema the CLI reads.
type TSchema struct {
	Type        any                 `json:"type"`
	Description string              `json:"description"`
	Properties  map[string]*TSchema `json:"properties"`
	Required    []string            `json:"required"`
	Items       *TSchema            `json:"items"`
	Enum        []any               `json:"enum"`
}

// Kind is the schema's type, leaving out "null" (an optional field).
func (s *TSchema) Kind() string {
	if s == nil {
		return ""
	}
	switch t := s.Type.(type) {
	case string:
		return t
	case []any:
		for _, v := range t {
			if name, ok := v.(string); ok && name != "null" {
				return name
			}
		}
	}
	return ""
}

// Nullable says the schema takes null: a field that may be left out even when the schema lists it as required.
func (s *TSchema) Nullable() bool {
	if t, ok := s.Type.([]any); ok {
		return slices.Contains(t, any("null"))
	}
	return false
}

// TParam is a path or query parameter.
type TParam struct {
	Name        string   `json:"name"`
	In          string   `json:"in"`
	Required    bool     `json:"required"`
	Description string   `json:"description"`
	Schema      *TSchema `json:"schema"`
}

// TOp is one operation: one tool, one command.
type TOp struct {
	Name        string
	Method      string
	Path        string
	Summary     string
	Description string
	Group       string
	Scope       string
	LiveOnly    bool
	Params      []TParam
	Body        *TSchema
}

// TFlag is one of a command's flags: where it goes and its type.
type TFlag struct {
	Name, In, Kind, Description string
	Required                    bool
}

// Flags are the command's flags in order: the path's, the query's, then the body's.
func (o TOp) Flags() []TFlag {
	var out []TFlag
	for _, p := range o.Params {
		if p.In == "path" || p.In == "query" {
			out = append(out, TFlag{Name: p.Name, In: p.In, Kind: p.Schema.Kind(), Description: p.Description, Required: p.Required})
		}
	}
	if o.Body != nil {
		names := make([]string, 0, len(o.Body.Properties))
		for n := range o.Body.Properties {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			p := o.Body.Properties[n]
			out = append(out, TFlag{Name: n, In: "body", Kind: p.Kind(), Description: p.Description,
				Required: slices.Contains(o.Body.Required, n) && !p.Nullable()})
		}
	}
	return out
}

// TDoc is the whole file as the CLI reads it.
type TDoc struct {
	Title   string
	Servers []string
	Ops     []TOp
}

// Load reads the embedded file.
func Load() (*TDoc, error) { return Parse(raw) }

// Parse reads an OpenAPI file.
func Parse(b []byte) (*TDoc, error) {
	var doc struct {
		Info struct {
			Title string `json:"title"`
		} `json:"info"`
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
		Paths map[string]map[string]struct {
			OperationID string   `json:"operationId"`
			Summary     string   `json:"summary"`
			Description string   `json:"description"`
			Tags        []string `json:"tags"`
			Scope       string   `json:"x-scope"`
			LiveOnly    bool     `json:"x-live-only"`
			Parameters  []TParam `json:"parameters"`
			RequestBody *struct {
				Content map[string]struct {
					Schema *TSchema `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("the API description: %w", err)
	}
	out := &TDoc{Title: doc.Info.Title}
	for _, s := range doc.Servers {
		out.Servers = append(out.Servers, s.URL)
	}
	for path, ops := range doc.Paths {
		for method, o := range ops {
			op := TOp{Name: o.OperationID, Method: strings.ToUpper(method), Path: path, Summary: o.Summary, Description: o.Description,
				Scope: o.Scope, LiveOnly: o.LiveOnly, Params: o.Parameters}
			if len(o.Tags) > 0 {
				op.Group = o.Tags[0]
			}
			if o.RequestBody != nil {
				if c, ok := o.RequestBody.Content["application/json"]; ok {
					op.Body = c.Schema
				}
			}
			out.Ops = append(out.Ops, op)
		}
	}
	slices.SortFunc(out.Ops, func(a, b TOp) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Find is an operation by its name; dashes are taken for underscores ("post-create").
func (d *TDoc) Find(name string) (TOp, bool) {
	name = strings.ReplaceAll(name, "-", "_")
	i := slices.IndexFunc(d.Ops, func(o TOp) bool { return o.Name == name })
	if i < 0 {
		return TOp{}, false
	}
	return d.Ops[i], true
}
