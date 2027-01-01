package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const runMainEnv = "TEST_RUN_MAIN"

// The test binary works as the helper itself when the variable is set, so that
// the tests can start it from git.
func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeGitHub struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func (f *fakeGitHub) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func newFakeGitHub(t *testing.T, lifetime time.Duration) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/app/installations", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "2" {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=2>; rel="next"`, r.Host, r.URL.Path))
			fmt.Fprint(w, `[{"id":111,"account":{"login":"org-a"}}]`)
			return
		}
		fmt.Fprint(w, `[{"id":222,"account":{"login":"Org-B"}}]`)
	})
	mux.HandleFunc("POST /api/v3/app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      fmt.Sprintf("token-%s-%d", r.PathValue("id"), f.count()),
			"expires_at": time.Now().Add(lifetime).UTC().Format(time.RFC3339),
		})
	})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

type env struct {
	t    *testing.T
	dir  string
	key  string
	vars []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "key.pem")
	b := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(keyFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, dir: dir, key: keyFile, vars: append(os.Environ(),
		runMainEnv+"=1", "HOME="+dir, "XDG_CACHE_HOME="+filepath.Join(dir, "cache"),
		"GORACE=atexit_sleep_ms=0", // otherwise each race-enabled process sleeps 1s
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0",
	)}
}

func (e *env) helper(stdin string, args ...string) (stdout, stderr string, err error) {
	e.t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-privatekey", e.key}, args...)...)
	cmd.Env, cmd.Dir, cmd.Stdin = e.vars, e.dir, strings.NewReader(stdin)
	var o, x strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &x
	err = cmd.Run()
	return o.String(), x.String(), err
}

// password returns the password that the helper prints.
func (e *env) password(stdin string, args ...string) string {
	e.t.Helper()
	out, stderr, err := e.helper(stdin, args...)
	if err != nil {
		e.t.Fatalf("helper %q: %v: %s", args, err, stderr)
	}
	_, pw, ok := strings.Cut(out, "password=")
	if !ok {
		e.t.Fatalf("helper %q: no password in %q", args, out)
	}
	return strings.TrimSpace(pw)
}

const github = "protocol=https\nhost=github.com\n"

func TestCacheIsSeparatedByTarget(t *testing.T) {
	for _, cache := range [][]string{nil, {"-cachefile", "shared-cache"}} {
		t.Run(strings.Join(cache, " "), func(t *testing.T) {
			api, e := newFakeGitHub(t, time.Hour), newEnv(t)
			base := append([]string{"-apibase", api.URL}, cache...)
			for _, tt := range []struct{ appID, flag, target, want string }{
				{"1", "-installationid", "111", "token-111-"},
				{"1", "-installationid", "222", "token-222-"},
				{"1", "-login", "org-a", "token-111-"},
				{"1", "-login", "org-b", "token-222-"}, // on the second page, another case
			} {
				args := append(base[:len(base):len(base)], "-appid", tt.appID, tt.flag, tt.target, "get")
				if got := e.password(github, args...); !strings.HasPrefix(got, tt.want) {
					t.Errorf("%s %s: got %s, want %s*", tt.flag, tt.target, got, tt.want)
				}
			}
			a := e.password(github, append(base[:len(base):len(base)], "-appid", "1", "-installationid", "111", "get")...)
			b := e.password(github, append(base[:len(base):len(base)], "-appid", "2", "-installationid", "111", "get")...)
			if a == b {
				t.Errorf("app 2 got the token of app 1: %s", a)
			}
		})
	}
}

func TestCacheIsUsed(t *testing.T) {
	api, e := newFakeGitHub(t, time.Hour), newEnv(t)
	args := []string{"-apibase", api.URL, "-appid", "1", "-login", "org-a", "-cachefile", "sub/cache", "get"}
	first := e.password(github, args...)
	n := api.count()
	if second := e.password(github, args...); second != first {
		t.Errorf("got %s, want the cached %s", second, first)
	}
	if api.count() != n {
		t.Errorf("the API was called with a valid cache: %v", api.requests[n:])
	}
	info, err := os.Stat(filepath.Join(e.dir, "sub/cache"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("cache permission is %o, want 600", perm)
	}
}

func TestTokenIsRenewed(t *testing.T) {
	t.Run("about to expire", func(t *testing.T) {
		api, e := newFakeGitHub(t, time.Minute), newEnv(t)
		args := []string{"-apibase", api.URL, "-appid", "1", "-installationid", "111", "get"}
		if a, b := e.password(github, args...), e.password(github, args...); a == b {
			t.Errorf("a token that expires in a minute was reused: %s", a)
		}
	})
	t.Run("broken cache", func(t *testing.T) {
		api, e := newFakeGitHub(t, time.Hour), newEnv(t)
		if err := os.WriteFile(filepath.Join(e.dir, "cache"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		e.password(github, "-apibase", api.URL, "-appid", "1", "-installationid", "111", "-cachefile", "cache", "get")
	})
	t.Run("erase", func(t *testing.T) {
		api, e := newFakeGitHub(t, time.Hour), newEnv(t)
		args := func(op string) []string {
			return []string{"-apibase", api.URL, "-appid", "1", "-installationid", "111", op}
		}
		first := e.password(github, args("get")...)
		for _, tt := range []struct {
			password string
			renewed  bool
		}{{"another", false}, {first, true}} {
			if out, stderr, err := e.helper(github+"password="+tt.password+"\n", args("erase")...); err != nil || out != "" {
				t.Fatalf("erase: %v, stdout %q, stderr %q", err, out, stderr)
			}
			if got := e.password(github, args("get")...); (got != first) != tt.renewed {
				t.Errorf("after erasing %s: got %s, first was %s", tt.password, got, first)
			}
		}
	})
}

func TestProtocol(t *testing.T) {
	api, e := newFakeGitHub(t, time.Hour), newEnv(t)
	args := []string{"-apibase", api.URL, "-appid", "1", "-installationid", "111"}
	for _, tt := range []struct{ name, stdin, op string }{
		{"other host", "protocol=https\nhost=gitlab.com\n", "get"},
		{"plain http", "protocol=http\nhost=github.com\n", "get"},
		{"store", github + "username=u\npassword=p\n", "store"},
		{"unknown operation", github, "something-new"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, stderr, err := e.helper(tt.stdin, append(args[:len(args):len(args)], tt.op)...)
			if err != nil || out != "" || stderr != "" {
				t.Errorf("want silence, got %v, stdout %q, stderr %q", err, out, stderr)
			}
		})
	}
	t.Run("hostname", func(t *testing.T) {
		out, _, err := e.helper("protocol=https\nhost=ghe.example.com\n", append(args[:len(args):len(args)], "-hostname", "ghe.example.com", "get")...)
		if err != nil || !strings.Contains(out, "host=ghe.example.com\n") {
			t.Errorf("got %v, %q", err, out)
		}
	})
	t.Run("error", func(t *testing.T) {
		out, stderr, err := e.helper(github, "-apibase", api.URL, "-appid", "1", "-login", "nobody", "get")
		if err == nil || out != "" || !strings.Contains(stderr, "nobody is not found") {
			t.Errorf("got %v, stdout %q, stderr %q", err, out, stderr)
		}
	})
}

func TestWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	api, e := newFakeGitHub(t, time.Hour), newEnv(t)
	helper := fmt.Sprintf("!'%s' -privatekey '%s' -apibase %s -appid 1 -installationid 111", os.Args[0], e.key, api.URL)
	next := "!f() { test \"$1\" = get && echo username=next && echo password=next; }; f"
	// What git sends when a server asks for authentication.
	const attrs = "capability[]=authtype\ncapability[]=state\npath=a/b\nwwwauth[]=Basic realm=\"GitHub\"\n"
	for host, want := range map[string]string{
		"github.com": "password=token-111-",
		"gitlab.com": "password=next",
	} {
		cmd := exec.Command("git", "-c", "credential.useHttpPath=true", "-c", "credential.helper="+helper, "-c", "credential.helper="+next, "credential", "fill")
		cmd.Env, cmd.Dir = e.vars, e.dir
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n" + attrs + "\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v, want %s in:\n%s", host, err, want, out)
		}
	}
}

func TestHelperPerOrganization(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	api, e := newFakeGitHub(t, time.Hour), newEnv(t)
	args := []string{}
	for _, org := range []string{"org-a", "org-b"} {
		args = append(args, "-c", fmt.Sprintf("credential.https://github.com/%s.helper=!'%s' -privatekey '%s' -apibase %s -appid 1 -login %s",
			org, os.Args[0], e.key, api.URL, org))
	}
	for org, want := range map[string]string{"org-a": "password=token-111-", "org-b": "password=token-222-"} {
		cmd := exec.Command("git", append(args, "credential", "fill")...)
		cmd.Env, cmd.Dir = e.vars, e.dir
		cmd.Stdin = strings.NewReader(github + "path=" + org + "/repo\n\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v, want %s in:\n%s", org, err, want, out)
		}
	}
}
