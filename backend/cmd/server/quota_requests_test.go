package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestQuotaRequestWorkflow(t *testing.T) {
	env := newAccountEnv(t)
	const password = "reader-web-password"
	if env.createAccount("reader", 64, password) != 201 {
		t.Fatal("create reader")
	}
	reader := env.login("reader", password)
	call := func(method, path, body string, cookie *http.Cookie, want int) map[string]any {
		t.Helper()
		status, response, raw := env.do(method, path, body, cookie)
		if status != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, status, want, raw)
		}
		return response
	}
	const submit = "/api/v1/me/quota-requests"
	const inbox = "/api/v1/admin/quota-requests"
	const form = `{"target_bytes":256,"reason":"资料同步"}`
	call("POST", submit, form, nil, 401)
	call("POST", submit, form, reader, 201)
	call("POST", submit, form, reader, 409)
	call("GET", inbox, "", reader, 403)
	call("POST", inbox+"/1", `{"status":"approved","granted_bytes":256}`, reader, 403)
	if got := call("GET", "/api/v1/me", "", env.admin, 200)["data"].(map[string]any)["quota_request"]; got != nil {
		t.Fatalf("request leaked: %v", got)
	}
	rows := call("GET", inbox, "", env.admin, 200)["data"].([]any)
	if len(rows) != 1 {
		t.Fatalf("pending %d", len(rows))
	}
	path := inbox + "/" + itoaStr(int64(rows[0].(map[string]any)["id"].(float64)))
	creds := call("POST", "/api/v1/me/dav-password", "", reader, 200)["data"].(map[string]any)
	put := func(name string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "PUT", env.server.URL+"/dav/reader/zotero/"+name, strings.NewReader(strings.Repeat("x", 80)))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("reader", creds["dav_password"].(string))
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("PUT %s: %d want %d", name, resp.StatusCode, want)
		}
	}
	put("ABCD1234.zip", 507)
	statuses := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			code, _, _ := env.do("POST", path, `{"status":"approved","granted_bytes":200}`, env.admin)
			statuses <- code
		}()
	}
	a, b := <-statuses, <-statuses
	if !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatalf("concurrent reviews %d %d", a, b)
	}
	put("ABCD1234.zip", 201)
	put("ABCD1234.prop", 201)
	data := call("GET", "/api/v1/me", "", reader, 200)["data"].(map[string]any)
	transfer := data["last_transfer"].(map[string]any)
	if data["quota_bytes"] != float64(200) || transfer["method"] != "PUT" || transfer["bytes"] != float64(80) {
		t.Fatal(data)
	}
	call("POST", submit, form, reader, 201)
	call("PATCH", "/api/v1/users/"+itoaStr(env.userID("reader")), `{"quota_bytes":512}`, env.admin, 200)
	rows = call("GET", inbox, "", env.admin, 200)["data"].([]any)
	path = inbox + "/" + itoaStr(int64(rows[0].(map[string]any)["id"].(float64)))
	call("POST", path, `{"status":"approved","granted_bytes":256}`, env.admin, 409)
	call("POST", path, `{"status":"rejected","note":"已手动扩容"}`, env.admin, 200)
	data = call("GET", "/api/v1/me", "", reader, 200)["data"].(map[string]any)
	if data["quota_bytes"] != float64(512) || data["quota_request"].(map[string]any)["note"] != "已手动扩容" {
		t.Fatal(data)
	}
}
