package client

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCLIRequests(t *testing.T) {
	t.Setenv("FQ_TOKEN", "test")
	for _, tc := range []struct{ args, path, body, key string }{
		{"records find candidates --fields id,title --limit 5 --eq state=open --eq owner=me --json", "/v1/records/search", `{"collection":"candidates","eq":{"owner":"me","state":"open"},"fields":["id","title"],"limit":5}`, ""},
		{"proposals create --dry-run", "/v1/proposals/preview", "{}", ""},
		{"jobs download J --part 2", "/v1/jobs/J/chunks?part=2", "", ""},
		{"changes pull --subscription AB --cursor a+b", "/v1/changes?cursor=a%2Bb&subscription=AB", "", ""},
		{"records claim X --idempotency-key K", "/v1/records/X/assignments", "{}", "K"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil || string(raw) != tc.body || r.URL.RequestURI() != tc.path || r.Header.Get("Idempotency-Key") != tc.key {
					t.Errorf("unexpected request %s %q: %v", r.URL, raw, err)
				}
				fmt.Fprint(w, "{}")
			}))
			defer srv.Close()
			t.Setenv("FQ_URL", srv.URL)
			if code := CLI(strings.Fields(tc.args)); code != 0 {
				t.Fatal(code)
			}
		})
	}
}

func TestCLIStatus(t *testing.T) {
	t.Setenv("FQ_TOKEN", "")
	if CLI([]string{"whoami"}) != 3 {
		t.Fatal("expected missing credential")
	}
	t.Setenv("FQ_TOKEN", "test")
	for status, want := range map[int]int{200: 0, 400: 2, 401: 3, 403: 3, 404: 4, 409: 5, 410: 6, 413: 2, 422: 2, 429: 7, 503: 7} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				fmt.Fprint(w, "{}")
			}))
			defer srv.Close()
			t.Setenv("FQ_URL", srv.URL)
			if code := CLI([]string{"whoami"}); code != want {
				t.Errorf("got %d, want %d", code, want)
			}
		})
	}
	for _, cmd := range []string{"nonsense", "whoami --dry-run", "records find x --eq broken", "records find x --bad flag", "records find x --fields"} {
		if code := CLI(strings.Fields(cmd)); code != 2 {
			t.Errorf("%s returned %d", cmd, code)
		}
	}
}
