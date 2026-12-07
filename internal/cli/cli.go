// Package cli is the socivai command: every tool of SociVai's API is a command (its name as MCP names it), its flags
// the tool's input, its help the tool's own words, all read from the API's OpenAPI file. A few commands are the CLI's
// own: login and logout, media upload (a file's bytes in one go, large ones in parts), webhooks verify (a webhook's
// signature, checked on this machine).
package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/snokelabs/socivai-cli/internal/spec"
)

// Version is the CLI's version (set by the release).
var Version = "dev"

// DefaultAPI is SociVai's API.
const DefaultAPI = "https://api.socivai.com/v1"

// TEnv is what a run needs from the world (a test gives its own).
type TEnv struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	// ConfigDir holds config.json (the key, the API's address); empty: the user's config folder.
	ConfigDir string
	Client    *http.Client
	// ReadSecret reads a key without showing it (a terminal's); nil: a line from Stdin.
	ReadSecret func() (string, error)
}

type tConfig struct {
	API string `json:"api,omitempty"`
	Key string `json:"key,omitempty"`
}

func (e *TEnv) configPath() (string, error) {
	dir := e.ConfigDir
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "socivai")
	}
	return filepath.Join(dir, "config.json"), nil
}

func (e *TEnv) load() tConfig {
	var c tConfig
	if p, err := e.configPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &c)
		}
	}
	return c
}

// save writes the config readable by its owner only.
func (e *TEnv) save(c tConfig) error {
	p, err := e.configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, append(b, '\n'), 0o600)
}

// tRun is one run: the global flags read, the API's description loaded.
type tRun struct {
	env *TEnv
	doc *spec.TDoc
	api string
	key string
	// keyGiven: --key named the key on this line (login keeps it without asking).
	keyGiven bool
	raw      bool
	idem     string
}

// Run runs the command line and answers the exit code.
func Run(args []string, env *TEnv) int {
	doc, err := spec.Load()
	if err != nil {
		fmt.Fprintln(env.Stderr, err)
		return 2
	}
	r := &tRun{env: env, doc: doc}
	cfg := env.load()
	r.api, r.key = cfg.API, cfg.Key
	if v := env.Getenv("SOCIVAI_API_URL"); v != "" {
		r.api = v
	}
	if v := env.Getenv("SOCIVAI_API_KEY"); v != "" {
		r.key = v
	}
	if r.api == "" {
		r.api = DefaultAPI
	}
	// Global flags, anywhere on the line.
	var rest []string
	for i := 0; i < len(args); i++ {
		name, value, has := strings.Cut(strings.TrimPrefix(args[i], "--"), "=")
		global := strings.HasPrefix(args[i], "--") && (name == "api" || name == "key" || name == "idempotency-key")
		switch {
		case global && !has && i+1 < len(args):
			value = args[i+1]
			i++
			fallthrough
		case global:
			switch name {
			case "api":
				r.api = value
			case "key":
				r.key, r.keyGiven = value, true
			default:
				r.idem = value
			}
		case args[i] == "--raw":
			r.raw = true
		default:
			rest = append(rest, args[i])
		}
	}
	r.api = strings.TrimRight(r.api, "/")
	if len(rest) == 0 || rest[0] == "help" || rest[0] == "--help" || rest[0] == "-h" {
		if len(rest) > 1 {
			return r.helpFor(rest[1])
		}
		r.help()
		return 0
	}
	switch rest[0] {
	case "version", "--version":
		fmt.Fprintln(env.Stdout, "socivai "+Version)
		return 0
	case "login":
		return r.login(rest[1:])
	case "logout":
		return r.logout()
	case "media":
		if len(rest) > 1 && rest[1] == "upload" {
			return r.upload(rest[2:])
		}
	case "webhooks":
		if len(rest) > 1 && rest[1] == "verify" {
			return r.verify(rest[2:])
		}
	}
	op, ok := doc.Find(rest[0])
	if !ok {
		fmt.Fprintf(env.Stderr, "socivai: no command %q. See: socivai help\n", rest[0])
		return 2
	}
	if slices(rest[1:], "--help", "-h") {
		return r.helpFor(op.Name)
	}
	return r.tool(op, rest[1:])
}

func slices(list []string, any ...string) bool {
	for _, a := range list {
		for _, b := range any {
			if a == b {
				return true
			}
		}
	}
	return false
}

// value turns a flag's text into its schema's type.
func value(kind, text string) (any, error) {
	switch kind {
	case "integer", "number":
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("%q isn't a number", text)
		}
		return n, nil
	case "boolean":
		return strconv.ParseBool(text)
	case "array":
		if strings.HasPrefix(strings.TrimSpace(text), "[") {
			var v []any
			if err := json.Unmarshal([]byte(text), &v); err != nil {
				return nil, fmt.Errorf("%q isn't a JSON list", text)
			}
			return v, nil
		}
		out := []any{}
		for _, s := range strings.Split(text, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out, nil
	case "object":
		var v map[string]any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			return nil, fmt.Errorf("%q isn't a JSON object", text)
		}
		return v, nil
	}
	return text, nil
}

// readJSON is --json's value: an object, or @file.
func readJSON(text string) (map[string]any, error) {
	b := []byte(text)
	if name, ok := strings.CutPrefix(text, "@"); ok {
		var err error
		if b, err = os.ReadFile(name); err != nil {
			return nil, err
		}
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, errors.New("--json takes a JSON object, or @file")
	}
	return v, nil
}

// tool runs one tool: its flags into the path, the query and the body, then the call.
func (r *tRun) tool(op spec.TOp, args []string) int {
	flags := map[string]spec.TFlag{}
	for _, f := range op.Flags() {
		flags[f.Name] = f
	}
	path, query, body := op.Path, url.Values{}, map[string]any{}
	given := map[string]bool{}
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "--") {
			return r.fail(2, fmt.Errorf("%q: flags start with --. See: socivai help %s", args[i], op.Name))
		}
		name, text, has := strings.Cut(strings.TrimPrefix(args[i], "--"), "=")
		name = strings.ReplaceAll(name, "-", "_")
		if name == "json" {
			if !has && i+1 < len(args) {
				text, i = args[i+1], i+1
			}
			v, err := readJSON(text)
			if err != nil {
				return r.fail(2, err)
			}
			for k, x := range v {
				body[k], given[k] = x, true
			}
			continue
		}
		f, ok := flags[name]
		if !ok {
			return r.fail(2, fmt.Errorf("%s takes no --%s. See: socivai help %s", op.Name, strings.ReplaceAll(name, "_", "-"), op.Name))
		}
		if !has {
			if f.Kind == "boolean" && (i+1 >= len(args) || strings.HasPrefix(args[i+1], "--")) {
				text = "true"
			} else if i+1 < len(args) {
				text, i = args[i+1], i+1
			}
		}
		v, err := value(f.Kind, text)
		if err != nil {
			return r.fail(2, fmt.Errorf("--%s: %w", name, err))
		}
		given[name] = true
		switch f.In {
		case "path":
			path = strings.ReplaceAll(path, "{"+name+"}", url.PathEscape(text))
		case "query":
			if list, ok := v.([]any); ok {
				parts := make([]string, len(list))
				for i, x := range list {
					parts[i] = fmt.Sprint(x)
				}
				text = strings.Join(parts, ",")
			}
			query.Set(name, text)
		default:
			body[name] = v
		}
	}
	for _, f := range op.Flags() {
		if f.Required && !given[f.Name] {
			return r.fail(2, fmt.Errorf("%s needs --%s. See: socivai help %s", op.Name, strings.ReplaceAll(f.Name, "_", "-"), op.Name))
		}
	}
	target := r.api + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var payload any
	if op.Method != http.MethodGet && (op.Body != nil || len(body) > 0) {
		payload = body
	}
	data, err := r.call(op.Method, target, payload)
	if err != nil {
		return r.fail(1, err)
	}
	return r.print(data)
}

// TAPIError is an answer of the API's that failed: its code and its words.
type TAPIError struct {
	Status        int
	Code, Message string
	Sources       []struct{ Path, Message string }
	RetryAfter    string
}

func (e *TAPIError) Error() string {
	msg := e.Code + ": " + e.Message
	for _, s := range e.Sources {
		msg += fmt.Sprintf(" (%s: %s)", s.Path, s.Message)
	}
	if e.RetryAfter != "" {
		msg += " Try again in " + e.RetryAfter + " s."
	}
	return msg
}

// call sends one request with the key (a write with its Idempotency-Key) and answers the envelope's data.
func (r *tRun) call(method, target string, payload any) (json.RawMessage, error) {
	if r.key == "" {
		return nil, errors.New("no API key: run socivai login, or set SOCIVAI_API_KEY")
	}
	var rd io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "socivai-cli/"+Version)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		idem := r.idem
		if idem == "" {
			idem = newKey()
		}
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := r.env.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var env struct {
		Success bool            `json:"success"`
		Message string          `json:"message"`
		Code    string          `json:"code"`
		Data    json.RawMessage `json:"data"`
		Sources []struct {
			Path    string `json:"path"`
			Message string `json:"message"`
		} `json:"error_sources"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("the API answered %d, not JSON", res.StatusCode)
	}
	if !env.Success {
		e := &TAPIError{Status: res.StatusCode, Code: env.Code, Message: env.Message, RetryAfter: res.Header.Get("Retry-After")}
		for _, s := range env.Sources {
			e.Sources = append(e.Sources, struct{ Path, Message string }{s.Path, s.Message})
		}
		return nil, e
	}
	if r.raw {
		return b, nil
	}
	return env.Data, nil
}

// newKey is an Idempotency-Key: a retry of the same command line by hand is a new request, the CLI's own is not.
func newKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "cli-" + hex.EncodeToString(b)
}

func (r *tRun) print(data json.RawMessage) int {
	if len(data) == 0 {
		return 0
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, data, "", "  "); err != nil {
		buf.Write(data)
	}
	buf.WriteByte('\n')
	_, _ = r.env.Stdout.Write(buf.Bytes())
	return 0
}

func (r *tRun) fail(code int, err error) int {
	fmt.Fprintln(r.env.Stderr, "socivai: "+err.Error())
	return code
}
