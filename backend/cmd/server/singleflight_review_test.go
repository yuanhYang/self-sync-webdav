package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestDAVConcurrentPasswordChecks(t *testing.T) {
	for _, tc := range []struct {
		name     string
		users    []string
		requests int
	}{
		{"same account", []string{"alice"}, 32},
		{"distinct accounts", []string{"alice", "alice2"}, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureDAVTest(t, 64*mib, 64*mib)
			app, err := openApplication(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer checkClose(t, app)
			server := httptest.NewServer(app.handler)
			defer server.Close()

			start := make(chan struct{})
			results := make(chan int, tc.requests)
			var wg sync.WaitGroup
			for i := range tc.requests {
				user := tc.users[i%len(tc.users)]
				req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions,
					server.URL+"/dav/"+user+"/zotero/", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.SetBasicAuth(user, davTestPassword)
				wg.Go(func() {
					<-start
					resp, err := server.Client().Do(req)
					if err != nil {
						t.Error(err)
						return
					}
					defer checkClose(t, resp.Body)
					if _, err := io.Copy(io.Discard, resp.Body); err != nil {
						t.Error(err)
					}
					results <- resp.StatusCode
				})
			}
			close(start)
			wg.Wait()
			close(results)

			accepted := 0
			for status := range results {
				if status == http.StatusOK {
					accepted++
				} else if len(tc.users) == 1 || status != http.StatusServiceUnavailable {
					t.Errorf("unexpected OPTIONS status %d", status)
				}
			}
			if accepted == 0 {
				t.Error("no password check succeeded")
			}
		})
	}
}
