package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/snokelabs/socivai-cli/internal/spec"
)

const testKey = "sv_test_" + "abcdefghijabcdefghijabcdefghijabcdefghij"

// tAPI stands in for SociVai's API: it keeps every request and answers the envelope, or what a test sets.
type tAPI struct {
	mu     sync.Mutex
	got    []tRequest
	answer func(r *http.Request, body []byte) (int, any)
	srv    *httptest.Server
}

type tRequest struct {
	Method, Path, Query, Auth, Idem, Agent string
	Body                                   map[string]any
}

func newAPI(t *testing.T) *tAPI {
	a := &tAPI{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		a.mu.Lock()
		a.got = append(a.got, tRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"),
			Idem: r.Header.Get("Idempotency-Key"), Agent: r.Header.Get("User-Agent"), Body: body})
		answer := a.answer
		a.mu.Unlock()
		code, out := 200, any(map[string]any{"success": true, "message": "ok", "data": map[string]any{"ok": true}})
		if answer != nil {
			code, out = answer(r, b)
		}
		if raw, ok := out.([]byte); ok {
			w.WriteHeader(code)
			_, _ = w.Write(raw)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *tAPI) last() tRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.got[len(a.got)-1]
}

// run is one command line against the stand-in, signed in with testKey.
func run(t *testing.T, a *tAPI, args ...string) (int, string, string) {
	t.Helper()
	var out, errs bytes.Buffer
	env := &TEnv{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errs, ConfigDir: t.TempDir(), Client: a.srv.Client(),
		Getenv: func(k string) string {
			switch k {
			case "SOCIVAI_API_URL":
				return a.srv.URL + "/v1"
			case "SOCIVAI_API_KEY":
				return testKey
			}
			return ""
		}}
	code := Run(args, env)
	return code, out.String(), errs.String()
}

// sample is a value of a schema's type (the --flag's text).
func sample(kind string) string {
	switch kind {
	case "integer", "number":
		return "2"
	case "boolean":
		return "true"
	case "array":
		return "a,b"
	case "object":
		return `{"kind":"now"}`
	}
	return "00000000-0000-4000-8000-000000000001"
}

// 6.7: every command is one of the API's tools, and runs against the API as its OpenAPI file says: its method and path
// (each path parameter in place), its query, its body with every required field, the key, a fresh Idempotency-Key on a
// write and none on a read, the CLI's User-Agent.
func TestEveryCommandCallsItsOperation(t *testing.T) {
	doc, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Ops) < 25 {
		t.Fatalf("only %d operations", len(doc.Ops))
	}
	a := newAPI(t)
	param := regexp.MustCompile(`\{[a-z_]+\}`)
	for _, op := range doc.Ops {
		args := []string{op.Name}
		for _, f := range op.Flags() {
			if f.Required {
				args = append(args, "--"+strings.ReplaceAll(f.Name, "_", "-"), sample(f.Kind))
			}
		}
		code, _, errs := run(t, a, args...)
		if code != 0 {
			t.Errorf("%s: exit %d: %s", op.Name, code, errs)
			continue
		}
		got := a.last()
		want := "/v1" + param.ReplaceAllString(op.Path, "00000000-0000-4000-8000-000000000001")
		if got.Method != op.Method || got.Path != want {
			t.Errorf("%s: %s %s, want %s %s", op.Name, got.Method, got.Path, op.Method, want)
		}
		if got.Auth != "Bearer "+testKey || !strings.HasPrefix(got.Agent, "socivai-cli/") {
			t.Errorf("%s: auth %q agent %q", op.Name, got.Auth, got.Agent)
		}
		if (op.Method == http.MethodGet) != (got.Idem == "") {
			t.Errorf("%s: Idempotency-Key %q on a %s", op.Name, got.Idem, op.Method)
		}
		for _, f := range op.Flags() {
			if f.Required && f.In == "body" {
				if _, ok := got.Body[f.Name]; !ok {
					t.Errorf("%s: the body lacks %s: %v", op.Name, f.Name, got.Body)
				}
			}
		}
	}
}

// Flags are typed by the tool's schema; --json gives the body whole; a flag the tool doesn't take, or a missing one, is
// said in words before anything is sent.
func TestFlagsAreTypedAndChecked(t *testing.T) {
	a := newAPI(t)
	code, _, _ := run(t, a, "slots_next", "--networks", "facebook,threads", "--count", "3")
	if q := a.last().Query; code != 0 || q != "count=3&networks=facebook%2Cthreads" {
		t.Fatalf("slots: %d %q", code, q)
	}
	code, _, _ = run(t, a, "post-create", "--caption", "Hi", "--client-key", "press-123456", "--account-ids", "x,y",
		"--when", `{"kind":"time","date":"2026-12-30","time":"10:00"}`)
	body := a.last().Body
	if code != 0 || body["caption"] != "Hi" || len(body["account_ids"].([]any)) != 2 || body["when"].(map[string]any)["kind"] != "time" {
		t.Fatalf("post_create: %d %v", code, body)
	}
	file := filepath.Join(t.TempDir(), "post.json")
	_ = os.WriteFile(file, []byte(`{"caption":"From a file","client_key":"press-file-01"}`), 0o600)
	if code, _, _ := run(t, a, "post_create", "--json", "@"+file); code != 0 || a.last().Body["caption"] != "From a file" {
		t.Fatalf("--json @file: %d %v", code, a.last().Body)
	}
	n := len(a.got)
	if code, _, errs := run(t, a, "slots_next", "--colour", "blue"); code != 2 || !strings.Contains(errs, "takes no --colour") {
		t.Fatalf("an unknown flag: %d %s", code, errs)
	}
	if code, _, errs := run(t, a, "post_get"); code != 2 || !strings.Contains(errs, "needs --id") {
		t.Fatalf("a missing flag: %d %s", code, errs)
	}
	if code, _, errs := run(t, a, "slots_next", "--count", "ten"); code != 2 || !strings.Contains(errs, "isn't a number") {
		t.Fatalf("a number that isn't: %d %s", code, errs)
	}
	if len(a.got) != n {
		t.Fatal("a refused command line reached the API")
	}
}

// The API's failure is its code and words, with the field and the wait; the exit code is 1.
func TestAnAPIErrorIsSaid(t *testing.T) {
	a := newAPI(t)
	a.answer = func(*http.Request, []byte) (int, any) {
		return 429, map[string]any{"success": false, "code": "RATE_LIMITED", "message": "Too many requests from this key.",
			"error_sources": []map[string]string{{"path": "key", "message": "limit"}}}
	}
	code, _, errs := run(t, a, "plan_usage")
	if code != 1 || !strings.Contains(errs, "RATE_LIMITED: Too many requests from this key. (key: limit)") {
		t.Fatalf("%d %s", code, errs)
	}
}

// login keeps a key that worked, readable by its owner only; a key that didn't work is not kept.
func TestLoginKeepsAWorkingKey(t *testing.T) {
	a := newAPI(t)
	dir := t.TempDir()
	login := func(key string) (int, string) {
		var out, errs bytes.Buffer
		env := &TEnv{Stdin: strings.NewReader(key + "\n"), Stdout: &out, Stderr: &errs, ConfigDir: dir, Client: a.srv.Client(),
			Getenv: func(k string) string {
				if k == "SOCIVAI_API_URL" {
					return a.srv.URL + "/v1"
				}
				return ""
			}}
		return Run([]string{"login"}, env), out.String() + errs.String()
	}
	a.answer = func(r *http.Request, _ []byte) (int, any) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			return 401, map[string]any{"success": false, "code": "API_KEY_INVALID", "message": "That API key isn't valid."}
		}
		return 200, map[string]any{"success": true, "data": map[string]any{}}
	}
	if code, out := login("sv_live_" + strings.Repeat("z", 40)); code != 1 || !strings.Contains(out, "API_KEY_INVALID") {
		t.Fatalf("a bad key: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err == nil {
		t.Fatal("a bad key was kept")
	}
	if code, out := login(testKey); code != 0 || !strings.Contains(out, "test") || !strings.Contains(out, "ghij") {
		t.Fatalf("login: %d %s", code, out)
	}
	st, err := os.Stat(filepath.Join(dir, "config.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the config: %v %v", st, err)
	}
	if code, out := login("not-a-key"); code != 1 || !strings.Contains(out, "isn't a SociVai API key") {
		t.Fatalf("not a key: %d %s", code, out)
	}
}

// media upload: a small file in one PUT, a large one in parts with their ETags, then complete; the storage address
// never gets the API key.
func TestMediaUploadSendsTheBytes(t *testing.T) {
	a := newAPI(t)
	var stored sync.Map
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(400)
			return
		}
		stored.Store(r.URL.Path, b)
		w.Header().Set("ETag", fmt.Sprintf(`"etag-%s"`, strings.TrimPrefix(r.URL.Path, "/")))
	}))
	defer storage.Close()
	parts := false
	a.answer = func(r *http.Request, b []byte) (int, any) {
		ok := func(data any) (int, any) { return 200, map[string]any{"success": true, "data": data} }
		switch {
		case strings.HasSuffix(r.URL.Path, "/media/uploads"):
			if parts {
				return ok(map[string]any{"upload": map[string]any{"id": "u2"}, "parts": map[string]any{"size": 4, "count": 3}})
			}
			return ok(map[string]any{"upload": map[string]any{"id": "u1"}, "put": map[string]any{"url": storage.URL + "/whole",
				"headers": map[string]string{"Content-Type": "image/png"}}})
		case strings.HasSuffix(r.URL.Path, "/parts"):
			return ok(map[string]any{"parts": []map[string]any{{"number": 1, "url": storage.URL + "/1"}, {"number": 2, "url": storage.URL + "/2"},
				{"number": 3, "url": storage.URL + "/3"}}})
		}
		return ok(map[string]any{"id": "done", "state": "checking"})
	}
	dir := t.TempDir()
	small := filepath.Join(dir, "a.png")
	_ = os.WriteFile(small, []byte("PNGDATA"), 0o600)
	if code, out, errs := run(t, a, "media", "upload", small); code != 0 || !strings.Contains(out, `"checking"`) {
		t.Fatalf("a small file: %d %s %s", code, out, errs)
	}
	if b, _ := stored.Load("/whole"); string(b.([]byte)) != "PNGDATA" || a.got[0].Body["mime"] != "image/png" || a.got[0].Body["bytes"] != float64(7) {
		t.Fatalf("the bytes: %v %v", b, a.got[0].Body)
	}
	parts = true
	large := filepath.Join(dir, "b.mp4")
	_ = os.WriteFile(large, []byte("0123456789"), 0o600)
	if code, _, errs := run(t, a, "media", "upload", large); code != 0 {
		t.Fatalf("a large file: %d %s", code, errs)
	}
	for n, want := range map[string]string{"/1": "0123", "/2": "4567", "/3": "89"} {
		if b, _ := stored.Load(n); string(b.([]byte)) != want {
			t.Fatalf("part %s: %q", n, b)
		}
	}
	done := a.last()
	if !strings.HasSuffix(done.Path, "/media/uploads/u2/complete") || len(done.Body["parts"].([]any)) != 3 ||
		done.Body["parts"].([]any)[2].(map[string]any)["etag"] != `"etag-3"` {
		t.Fatalf("complete: %s %v", done.Path, done.Body)
	}
}

// webhooks verify checks the pinned vector (the API's kit/webhooksig, worked out apart), a wrong secret and an old call.
func TestWebhooksVerify(t *testing.T) {
	body := []byte(`{"id":"evt_1","type":"post.published"}`)
	const header = "t=1765065600,v1=00b647bd6962e28480585f2fab608dd1159a64fcf1f0351a8ebca029239ca035"
	at := time.Unix(1765065600, 0)
	if err := Verify(header, body, "whsec_test_vector_secret", at.Add(time.Minute)); err != nil {
		t.Fatalf("the vector: %v", err)
	}
	if err := Verify(header, body, "whsec_other", at); err == nil {
		t.Fatal("another secret passed")
	}
	if err := Verify(header, body, "whsec_test_vector_secret", at.Add(6*time.Minute)); err == nil {
		t.Fatal("an old call passed")
	}
	file := filepath.Join(t.TempDir(), "body.json")
	_ = os.WriteFile(file, body, 0o600)
	a := newAPI(t)
	if code, out, _ := run(t, a, "webhooks", "verify", "--secret", "whsec_test_vector_secret", "--signature", header, "--body-file", file,
		"--now", "1765065660"); code != 0 || !strings.Contains(out, "good") {
		t.Fatalf("the command: %d %s", code, out)
	}
}

// help lists every tool, and each command's own help its flags.
func TestHelpNamesEveryTool(t *testing.T) {
	doc, _ := spec.Load()
	a := newAPI(t)
	_, out, _ := run(t, a, "help")
	for _, op := range doc.Ops {
		if !strings.Contains(out, " "+op.Name+" ") {
			t.Errorf("help lacks %s", op.Name)
		}
	}
	_, out, _ = run(t, a, "post_create", "--help")
	if !strings.Contains(out, "--client-key") || !strings.Contains(out, "(required)") || !strings.Contains(out, "POST /posts") {
		t.Fatalf("post_create's help: %s", out)
	}
	if len(a.got) != 0 {
		t.Fatal("help called the API")
	}
}
