package registration

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestVerificationEmailAlternatives(t *testing.T) {
	const code = "012345"
	content, err := verificationMessage("sender@example.test", "member@example.test", code, signupMail)
	if err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if message.Header.Get("To") != "<member@example.test>" {
		t.Fatal("missing recipient")
	}
	if id := message.Header.Get("Message-ID"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.test>") {
		t.Fatalf("invalid message ID: %q", id)
	}
	mediaType, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" || params["boundary"] == "" {
		t.Fatalf("invalid MIME container: %q (%v)", mediaType, err)
	}
	reader := multipart.NewReader(message.Body, params["boundary"])
	expiry := fmt.Sprintf("%d 分钟", codeLifetime/time.Minute)
	for _, expected := range []struct {
		mediaType string
		marker    string
	}{
		{"text/plain", "你的注册验证码"},
		{"text/html", "#175D79"},
	} {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		mediaType, params, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil || mediaType != expected.mediaType || params["charset"] != "UTF-8" {
			t.Fatalf("invalid MIME part: %q, %v (%v)", mediaType, params, err)
		}
		body, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{expected.marker, code, expiry} {
			if !strings.Contains(string(body), fragment) {
				t.Errorf("%s body missing %q", mediaType, fragment)
			}
		}
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected end of message: %v", err)
	}
}
