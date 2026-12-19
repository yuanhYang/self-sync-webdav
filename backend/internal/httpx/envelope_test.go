package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReplyUsesZeroCodeOnSuccess(t *testing.T) {
	rec := httptest.NewRecorder()
	Reply(rec, http.StatusOK, "ok", map[string]int{"a": 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var envelope Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 0 || envelope.Message != "ok" {
		t.Fatalf("envelope = %+v", envelope)
	}
}

func TestReplyZeroesCodeForEverySuccess(t *testing.T) {
	for _, status := range []int{
		http.StatusOK,
		http.StatusCreated,
		http.StatusNoContent,
		http.StatusAccepted,
	} {
		rec := httptest.NewRecorder()
		Reply(rec, status, "ok", map[string]string{"a": "b"})
		if rec.Code != status {
			t.Errorf("HTTP status = %d, want %d", rec.Code, status)
		}
		if status == http.StatusNoContent {
			if rec.Body.Len() != 0 {
				t.Fatal("204 response has a body")
			}
			continue
		}
		var envelope Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("status %d: decode %v", status, err)
		}
		if envelope.Code != 0 {
			t.Errorf("status %d: code = %d, want 0", status, envelope.Code)
		}
	}
}

// TestReplyKeepsStatusForFailures covers the other side: a refusal must not be
// flattened to zero.
func TestReplyKeepsStatusForFailures(t *testing.T) {
	for _, status := range []int{
		http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusConflict,
		http.StatusServiceUnavailable,
	} {
		rec := httptest.NewRecorder()
		Reply(rec, status, "failed", nil)
		var envelope Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("status %d: decode %v", status, err)
		}
		if envelope.Code != status {
			t.Errorf("status %d: code = %d, want the status", status, envelope.Code)
		}
	}
}

func TestReplyCodeCarriesBusinessCode(t *testing.T) {
	rec := httptest.NewRecorder()
	ReplyCode(rec, http.StatusConflict, CodeQuotaBelowUsage, "below usage", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d", rec.Code)
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	// The contract puts the business code at the top level, with null data.
	if int(raw["code"].(float64)) != CodeQuotaBelowUsage {
		t.Errorf("code = %v, want %d", raw["code"], CodeQuotaBelowUsage)
	}
	if raw["data"] != nil {
		t.Errorf("data = %v, want null", raw["data"])
	}
}

func TestDecodeJSONRejectsTrailingContent(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1}{"b":2}`))
	rec := httptest.NewRecorder()
	var target map[string]any
	if err := DecodeJSON(rec, req, 4096, &target); err == nil {
		t.Fatal("trailing JSON was accepted")
	}
}

func TestDecodeJSONRejectsUnknownField(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1,"nope":2}`))
	rec := httptest.NewRecorder()
	var target struct{ A int }
	if err := DecodeJSON(rec, req, 4096, &target); err == nil {
		t.Fatal("an unknown field was accepted")
	}
}

func TestDecodeJSONAcceptsSingleDocument(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1}`))
	rec := httptest.NewRecorder()
	var target struct{ A int }
	if err := DecodeJSON(rec, req, 4096, &target); err != nil {
		t.Fatalf("valid document rejected: %v", err)
	}
	if target.A != 1 {
		t.Fatalf("decoded %+v", target)
	}
}
