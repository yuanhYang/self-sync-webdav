package dav

import (
	"net/http/httptest"
	"testing"
)

func TestAuditScopeNeedsReturnedMarkerAndMatchingAccount(t *testing.T) {
	key := []byte("test-only-key")
	req := httptest.NewRequest("OPTIONS", "/dav/alice/", nil)
	first := httptest.NewRecorder()
	scope := auditScope(first, req, key, "alice")
	if scope == "" || auditScope(httptest.NewRecorder(), req, key, "alice") == scope {
		t.Fatal("independent requests must not share a scope")
	}
	cookie := first.Result().Cookies()[0]
	req.AddCookie(cookie)
	if auditScope(httptest.NewRecorder(), req, key, "alice") != scope ||
		auditScope(httptest.NewRecorder(), req, key, "bob") == scope {
		t.Fatal("returned marker should link only the same target account")
	}
	req.Header.Del("Cookie")
	cookie.Value += "x"
	req.AddCookie(cookie)
	if auditScope(httptest.NewRecorder(), req, key, "alice") == scope {
		t.Fatal("accepted a tampered marker")
	}
}
