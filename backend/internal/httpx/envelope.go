// Package httpx holds the HTTP response conventions shared by every API
// handler, so the envelope shape is defined once instead of per package.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Envelope is the body every /api/v1 response uses.
//
// The contract, taken from the development plan: a successful call carries
// code 0, a failure carries a non-zero code, and a business-level failure
// carries its own code in this top-level field rather than nested in data.
type Envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

// Business codes that differ from the HTTP status. The web client branches on
// these, so their values are part of the API contract.
const (
	// CodeQuotaBelowUsage means the requested quota is smaller than what the
	// account already stores.
	CodeQuotaBelowUsage = 40001
)

// Reply writes an envelope whose code mirrors the HTTP status for failures and is
// 0 for every success.
func Reply(w http.ResponseWriter, status int, message string, data any) {
	code := status
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		code = 0
	}
	Write(w, status, code, message, data)
}

// ReplyCode writes an envelope whose business code differs from the HTTP status.
func ReplyCode(w http.ResponseWriter, status, code int, message string, data any) {
	Write(w, status, code, message, data)
}

// Write encodes the envelope. Encoding errors are ignored: the status line is
// already committed by this point, so there is nothing left to report.
func Write(w http.ResponseWriter, status, code int, message string, data any) {
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Envelope{Code: code, Message: message, Data: data})
}

// DecodeJSON reads a bounded JSON body and rejects trailing content, so a
// request cannot smuggle a second document past the handler.
//
// A successful single-document decode leaves the second Decode returning io.EOF,
// which is the expected outcome and therefore not an error.
func DecodeJSON(w http.ResponseWriter, r *http.Request, limit int64, target any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return errTrailingContent
		}
		return err
	}
	return nil
}

// errTrailingContent reports a second JSON value after the first.
var errTrailingContent = errors.New("request body contains trailing content")
