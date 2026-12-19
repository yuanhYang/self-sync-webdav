package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestWebDAVRejectsCrossAccountLinks(t *testing.T) {
	const name = "ABCD2345.zip"
	const path = "/zotero/" + name
	const original = "alice2's attachment"

	for _, tc := range []struct {
		name       string
		collection bool
	}{
		{name: "attachment link"},
		{name: "collection link", collection: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := configureDAVTest(t, 1*mib, 2*mib)
			app, err := openApplication(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if app != nil {
					checkClose(t, app)
				}
			}()
			server := httptest.NewServer(app.handler)
			defer server.Close()
			second := zoteroClient{t: t, ctx: t.Context(), user: "alice2", pass: davTestPassword, base: server.URL + "/dav/alice2", server: server}
			first := zoteroClient{t: t, ctx: t.Context(), user: "alice", pass: davTestPassword, base: server.URL + "/dav/alice", server: server}
			second.do(http.MethodPut, path, []byte(original), nil, http.StatusCreated)

			firstCollection := filepath.Join(dir, "alice", "zotero")
			secondCollection := filepath.Join(dir, "alice2", "zotero")
			link, target := filepath.Join(firstCollection, name), filepath.Join(secondCollection, name)
			listingPath := path
			if tc.collection {
				if err := os.Remove(firstCollection); err != nil {
					t.Fatal(err)
				}
				link, target = firstCollection, secondCollection
				listingPath = "/zotero/"
			}
			if err := os.Symlink(target, link); err != nil {
				// Windows requires Developer Mode or the symbolic-link privilege.
				if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
					t.Skipf("symbolic links unavailable: %v", err)
				}
				t.Fatal(err)
			}

			first.do("PROPFIND", listingPath, nil, map[string]string{"Depth": "1"}, http.StatusNotFound, http.StatusMethodNotAllowed)
			first.do(http.MethodHead, path, nil, nil, http.StatusNotFound)
			_, _, body := first.do(http.MethodGet, path, nil, nil, http.StatusNotFound)
			if strings.Contains(string(body), original) {
				t.Fatal("another account's attachment appeared in a rejected response")
			}
			first.do(http.MethodPut, path, []byte("replacement"), nil, http.StatusForbidden, http.StatusConflict, http.StatusInternalServerError)
			first.do(http.MethodDelete, path, nil, nil, http.StatusNotFound, http.StatusMethodNotAllowed)
			_, _, body = second.do(http.MethodGet, path, nil, nil, http.StatusOK)
			if string(body) != original {
				t.Fatalf("the owning account read %q, want %q", body, original)
			}
			if actual, err := os.Readlink(link); err != nil || actual != target {
				t.Fatalf("the rejected requests changed the link: target %q, error %v", actual, err)
			}

			server.Close()
			err = app.Close()
			app = nil
			if err != nil {
				t.Fatal(err)
			}
			restarted, err := openApplication(t.Context())
			if restarted != nil {
				checkClose(t, restarted)
			}
			if err == nil || !strings.Contains(err.Error(), `reconcile account "alice"`) {
				t.Fatalf("startup with a cross-account link = %v, want reconciliation rejection", err)
			}
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			app, err = openApplication(t.Context())
			if err != nil {
				t.Fatalf("startup after removing the link: %v", err)
			}
			if used, err := app.store.UsedBytes("alice"); err != nil || used != 0 {
				t.Fatalf("usage after reconciliation = %d, error %v, want 0", used, err)
			}
		})
	}
}
