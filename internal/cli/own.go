package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/snokelabs/socivai-cli/internal/spec"
)

// login keeps an API key (read without showing it, or --key) once it has worked.
func (r *tRun) login(args []string) int {
	key := r.key
	if !r.keyGiven {
		fmt.Fprint(r.env.Stderr, "Your SociVai API key (Settings, API and agents): ")
		read := r.env.ReadSecret
		if read == nil {
			read = func() (string, error) {
				line, err := bufio.NewReader(r.env.Stdin).ReadString('\n')
				if err != nil && line == "" {
					return "", err
				}
				return line, nil
			}
		}
		raw, err := read()
		fmt.Fprintln(r.env.Stderr)
		if err != nil {
			return r.fail(1, err)
		}
		key = strings.TrimSpace(raw)
	}
	if !strings.HasPrefix(key, "sv_live_") && !strings.HasPrefix(key, "sv_test_") {
		return r.fail(1, errors.New("that isn't a SociVai API key (they start sv_live_ or sv_test_)"))
	}
	r.key = key
	if _, err := r.call(http.MethodGet, r.api+"/plan", nil); err != nil {
		return r.fail(1, fmt.Errorf("the key didn't work: %w", err))
	}
	cfg := r.env.load()
	cfg.Key = key
	if r.api != DefaultAPI {
		cfg.API = r.api
	}
	if err := r.env.save(cfg); err != nil {
		return r.fail(1, err)
	}
	kind := "live"
	if strings.HasPrefix(key, "sv_test_") {
		kind = "test: it runs everything and publishes nothing"
	}
	fmt.Fprintf(r.env.Stdout, "Signed in with a %s key ending in %s.\n", kind, key[len(key)-4:])
	return 0
}

func (r *tRun) logout() int {
	cfg := r.env.load()
	cfg.Key = ""
	if err := r.env.save(cfg); err != nil {
		return r.fail(1, err)
	}
	fmt.Fprintln(r.env.Stdout, "The key is forgotten on this machine. Revoke it in Settings, API and agents if it is no longer needed.")
	return 0
}

// help lists every command by its group, each with its summary.
func (r *tRun) help() {
	w := r.env.Stdout
	fmt.Fprintf(w, "socivai %s: SociVai from the command line. Every command is one of the API's tools.\n\n", Version)
	fmt.Fprintln(w, "  socivai login                      keep an API key on this machine")
	fmt.Fprintln(w, "  socivai media upload <file>        upload a file (a large one in parts)")
	fmt.Fprintln(w, "  socivai webhooks verify ...        check a webhook's SociVai-Signature")
	ops := append([]spec.TOp(nil), r.doc.Ops...)
	sort.SliceStable(ops, func(i, j int) bool { return ops[i].Group < ops[j].Group })
	group := ""
	for _, op := range ops {
		if op.Group != group {
			group = op.Group
			fmt.Fprintf(w, "\n%s\n", group)
		}
		fmt.Fprintf(w, "  socivai %-26s %s\n", op.Name, op.Summary)
	}
	fmt.Fprintln(w, "\nsocivai help <command> shows its flags. --json '{...}' or --json @file gives the body whole.")
	fmt.Fprintln(w, "Globals: --key, --api, --idempotency-key, --raw (the whole answer). Env: SOCIVAI_API_KEY, SOCIVAI_API_URL.")
}

// helpFor is one command's words, scope and flags.
func (r *tRun) helpFor(name string) int {
	op, ok := r.doc.Find(name)
	if !ok {
		return r.fail(2, fmt.Errorf("no command %q", name))
	}
	w := r.env.Stdout
	fmt.Fprintf(w, "socivai %s: %s\n\n%s\n\n", op.Name, op.Summary, op.Description)
	fmt.Fprintf(w, "%s %s   needs a key that may: %s", op.Method, op.Path, op.Scope)
	if op.LiveOnly {
		fmt.Fprint(w, " (a live key: a test key can't change the workspace)")
	}
	fmt.Fprintln(w)
	flags := op.Flags()
	if len(flags) > 0 {
		fmt.Fprintln(w, "\nFlags:")
	}
	for _, f := range flags {
		need := ""
		if f.Required {
			need = " (required)"
		}
		kind := f.Kind
		if kind == "" {
			kind = "value"
		}
		fmt.Fprintf(w, "  --%-22s %s%s  %s\n", strings.ReplaceAll(f.Name, "_", "-"), kind, need, f.Description)
	}
	return 0
}

// upload sends a file: the upload link, its bytes (in parts for a large one), then complete.
func (r *tRun) upload(args []string) int {
	var file, purpose, folder string
	purpose = "library"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--purpose" && i+1 < len(args):
			purpose, i = args[i+1], i+1
		case args[i] == "--folder-id" && i+1 < len(args):
			folder, i = args[i+1], i+1
		case strings.HasPrefix(args[i], "--"):
			return r.fail(2, fmt.Errorf("media upload takes <file> [--purpose library|post] [--folder-id ID], not %s", args[i]))
		default:
			file = args[i]
		}
	}
	if file == "" {
		return r.fail(2, errors.New("media upload needs a file"))
	}
	f, err := os.Open(file)
	if err != nil {
		return r.fail(1, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return r.fail(1, fmt.Errorf("%s isn't a file", file))
	}
	kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(file)))
	if kind == "" {
		head := make([]byte, 512)
		n, _ := f.Read(head)
		kind = http.DetectContentType(head[:n])
	}
	kind, _, _ = strings.Cut(kind, ";")
	body := map[string]any{"name": filepath.Base(file), "mime": kind, "bytes": st.Size(), "purpose": purpose}
	if folder != "" {
		body["folder_id"] = folder
	}
	data, err := r.call(http.MethodPost, r.api+"/media/uploads", body)
	if err != nil {
		return r.fail(1, err)
	}
	var link struct {
		Upload struct {
			ID string `json:"id"`
		} `json:"upload"`
		Put *struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"put"`
		Parts *struct {
			Size  int64 `json:"size"`
			Count int   `json:"count"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(data, &link); err != nil {
		return r.fail(1, err)
	}
	id := link.Upload.ID
	complete := map[string]any{}
	switch {
	case link.Put != nil:
		if _, err := r.put(link.Put.URL, link.Put.Headers, io.NewSectionReader(f, 0, st.Size()), st.Size()); err != nil {
			return r.fail(1, err)
		}
	case link.Parts != nil:
		parts := []map[string]any{}
		for start := 1; start <= link.Parts.Count; start += 100 {
			numbers := []int{}
			for n := start; n < start+100 && n <= link.Parts.Count; n++ {
				numbers = append(numbers, n)
			}
			data, err := r.call(http.MethodPost, r.api+"/media/uploads/"+id+"/parts", map[string]any{"numbers": numbers})
			if err != nil {
				return r.fail(1, err)
			}
			var got struct {
				Parts []struct {
					Number int    `json:"number"`
					URL    string `json:"url"`
				} `json:"parts"`
			}
			if err := json.Unmarshal(data, &got); err != nil {
				return r.fail(1, err)
			}
			for _, p := range got.Parts {
				off := int64(p.Number-1) * link.Parts.Size
				size := min(link.Parts.Size, st.Size()-off)
				etag, err := r.put(p.URL, nil, io.NewSectionReader(f, off, size), size)
				if err != nil {
					return r.fail(1, fmt.Errorf("part %d: %w", p.Number, err))
				}
				parts = append(parts, map[string]any{"number": p.Number, "etag": etag})
				fmt.Fprintf(r.env.Stderr, "\rpart %d of %d", p.Number, link.Parts.Count)
			}
		}
		fmt.Fprintln(r.env.Stderr)
		complete["parts"] = parts
	default:
		return r.fail(1, errors.New("the API gave no way to send the bytes"))
	}
	data, err = r.call(http.MethodPost, r.api+"/media/uploads/"+id+"/complete", complete)
	if err != nil {
		return r.fail(1, err)
	}
	return r.print(data)
}

// put sends bytes to a presigned address (never with the API key) and answers its ETag.
func (r *tRun) put(target string, headers map[string]string, body io.Reader, size int64) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, body)
	if err != nil {
		return "", err
	}
	req.ContentLength = size
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := r.env.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		return "", fmt.Errorf("storage answered %d", res.StatusCode)
	}
	return res.Header.Get("ETag"), nil
}

// verify checks a webhook's SociVai-Signature the way a receiver does: one v1 is HMAC-SHA256(secret, "t.body"), and t
// is within five minutes (--now for a stored call).
func (r *tRun) verify(args []string) int {
	var secret, header, file, at string
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--secret":
			secret = args[i+1]
		case "--signature":
			header = args[i+1]
		case "--body-file":
			file = args[i+1]
		case "--now":
			at = args[i+1]
		default:
			return r.fail(2, fmt.Errorf("webhooks verify takes --secret, --signature, --body-file [--now UNIX], not %s", args[i]))
		}
	}
	if secret == "" || header == "" || file == "" {
		return r.fail(2, errors.New("webhooks verify needs --secret, --signature and --body-file"))
	}
	body, err := os.ReadFile(file)
	if err != nil {
		return r.fail(1, err)
	}
	now := time.Now()
	if at != "" {
		n, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			return r.fail(2, errors.New("--now is a Unix time"))
		}
		now = time.Unix(n, 0)
	}
	if err := Verify(header, body, secret, now); err != nil {
		return r.fail(1, err)
	}
	fmt.Fprintln(r.env.Stdout, "The signature is good: SociVai sent this body.")
	return 0
}

// Verify is a receiver's check of SociVai-Signature (the API's kit/webhooksig, the same pinned vector).
func Verify(header string, body []byte, secret string, now time.Time) error {
	t := int64(-1)
	var sigs []string
	for _, p := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return errors.New("the signature's time isn't a number")
			}
			t = n
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if t < 0 || len(sigs) == 0 {
		return errors.New("that isn't a SociVai-Signature header (t=…,v1=…)")
	}
	if d := now.Sub(time.Unix(t, 0)); d > 5*time.Minute || d < -5*time.Minute {
		return errors.New("the signature is more than five minutes old: a replayed call")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(t, 10) + "."))
	mac.Write(body)
	want := []byte(hex.EncodeToString(mac.Sum(nil)))
	for _, s := range sigs {
		if hmac.Equal([]byte(s), want) {
			return nil
		}
	}
	if bytes.Contains(body, []byte("\r\n")) {
		return errors.New("no signature matches (the body file's line endings may have changed)")
	}
	return errors.New("no signature matches: another secret, or the body changed")
}
