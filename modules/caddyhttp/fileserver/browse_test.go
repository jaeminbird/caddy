// Copyright 2015 Matthew Holt and The Caddy Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package fileserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func TestBrowsePlainTimeFormat(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "example.txt")
	if err := os.WriteFile(filename, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	modTime := time.Date(2024, time.January, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(filename, modTime, modTime); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name        string
		layout      string
		wantModTime string
	}{
		{
			name:        "default",
			wantModTime: "January 2, 2024 at 03:04:05",
		},
		{
			name:        "custom",
			layout:      "2006-01-02T15:04:05Z07:00",
			wantModTime: "2024-01-02T03:04:05Z",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsrv := FileServer{
				Root: root,
				Browse: &Browse{
					PlainTimeFormat: tc.layout,
				},
			}
			ctx, _ := caddy.NewContext(caddy.Context{Context: context.Background()})
			if err := fsrv.Provision(ctx); err != nil {
				t.Fatal(err)
			}

			req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
			req.Header.Set("Accept", "text/plain")
			originalReq := *req
			reqCtx := context.WithValue(req.Context(), caddy.ReplacerCtxKey, caddy.NewReplacer())
			reqCtx = context.WithValue(reqCtx, caddyhttp.OriginalRequestCtxKey, originalReq)
			req = req.WithContext(reqCtx)

			w := httptest.NewRecorder()
			if err := fsrv.ServeHTTP(w, req, nil); err != nil {
				t.Fatal(err)
			}
			if got := w.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
				t.Fatalf("Content-Type = %q, want %q", got, "text/plain; charset=utf-8")
			}
			if !strings.Contains(w.Body.String(), tc.wantModTime) {
				t.Fatalf("response body does not contain modification time %q:\n%s", tc.wantModTime, w.Body.String())
			}
		})
	}
}

func TestBrowseVaryCookie(t *testing.T) {
	root := t.TempDir()
	modTime := time.Date(2024, time.January, 2, 3, 4, 5, 0, time.UTC)
	for name, size := range map[string]int{"a-small.txt": 1, "b-big.txt": 100} {
		filename := filepath.Join(root, name)
		if err := os.WriteFile(filename, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filename, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	fsrv := FileServer{Root: root, Browse: &Browse{}}
	ctx, _ := caddy.NewContext(caddy.Context{Context: context.Background()})
	if err := fsrv.Provision(ctx); err != nil {
		t.Fatal(err)
	}

	serve := func(t *testing.T, cookies []*http.Cookie, ifModifiedSince string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
		req.Header.Set("Accept", "text/plain")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		if ifModifiedSince != "" {
			req.Header.Set("If-Modified-Since", ifModifiedSince)
		}
		originalReq := *req
		reqCtx := context.WithValue(req.Context(), caddy.ReplacerCtxKey, caddy.NewReplacer())
		reqCtx = context.WithValue(reqCtx, caddyhttp.OriginalRequestCtxKey, originalReq)
		req = req.WithContext(reqCtx)
		w := httptest.NewRecorder()
		if err := fsrv.ServeHTTP(w, req, nil); err != nil {
			t.Fatal(err)
		}
		return w
	}
	varyHasCookie := func(h http.Header) bool {
		for _, v := range h.Values("Vary") {
			for _, field := range strings.Split(v, ",") {
				if strings.EqualFold(strings.TrimSpace(field), "Cookie") {
					return true
				}
			}
		}
		return false
	}

	// the same URL gives a different listing depending on the cookies
	plain := serve(t, nil, "")
	bySize := serve(t, []*http.Cookie{{Name: "sort", Value: "size"}, {Name: "order", Value: "desc"}}, "")
	if plain.Body.String() == bySize.Body.String() {
		t.Fatal("expected the sort cookies to change the listing")
	}
	for name, w := range map[string]*httptest.ResponseRecorder{"no cookies": plain, "sort cookies": bySize} {
		if !varyHasCookie(w.Header()) {
			t.Errorf("%s: Vary = %q, want it to include Cookie", name, w.Header().Values("Vary"))
		}
	}

	// a 304 must carry the Vary a 200 would have sent (RFC 9110 15.4.5)
	notModified := serve(t, nil, plain.Header().Get("Last-Modified"))
	if notModified.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want %d", notModified.Code, http.StatusNotModified)
	}
	if !varyHasCookie(notModified.Header()) {
		t.Errorf("304: Vary = %q, want it to include Cookie", notModified.Header().Values("Vary"))
	}
}
