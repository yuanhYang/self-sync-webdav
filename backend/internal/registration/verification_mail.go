package registration

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strings"
	"time"
)

//go:embed verification.html
var verificationHTML string

var verificationTemplate = template.Must(template.New("verification").Parse(verificationHTML))

func verificationMessage(from, email, code string, purpose mailPurpose) ([]byte, error) {
	data := struct {
		Code          string
		Purpose       mailPurpose
		ExpiryMinutes int
	}{Code: code, Purpose: purpose, ExpiryMinutes: int(codeLifetime / time.Minute)}

	var html bytes.Buffer
	if err := verificationTemplate.Execute(&html, data); err != nil {
		return nil, fmt.Errorf("render verification email: %w", err)
	}
	plain := fmt.Sprintf("你的%s验证码是 %s，%d 分钟内有效。\r\n验证码仅可使用一次，请勿转发。\r\n如果你没有申请%s，可以忽略这封邮件。\r\n",
		purpose, data.Code, data.ExpiryMinutes, purpose)

	var message bytes.Buffer
	body := multipart.NewWriter(&message)
	subject := mime.QEncoding.Encode("UTF-8", "Zotero 同步服务"+string(purpose)+"验证码")
	domain := from[strings.LastIndexByte(from, '@')+1:]
	fmt.Fprintf(&message, "Message-ID: <%s@%s>\r\n", rand.Text(), domain)
	contentType := mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": body.Boundary()})
	fmt.Fprintf(&message, "From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: %s\r\n\r\n",
		from, email, subject, time.Now().UTC().Format(time.RFC1123Z), contentType)

	for _, part := range []struct {
		mediaType string
		content   string
	}{
		{"text/plain; charset=UTF-8", plain},
		{"text/html; charset=UTF-8", html.String()},
	} {
		headers := textproto.MIMEHeader{}
		headers.Set("Content-Type", part.mediaType)
		headers.Set("Content-Transfer-Encoding", "quoted-printable")
		writer, err := body.CreatePart(headers)
		if err != nil {
			return nil, err
		}
		encoder := quotedprintable.NewWriter(writer)
		if _, err := io.WriteString(encoder, part.content); err != nil {
			return nil, err
		}
		if err := encoder.Close(); err != nil {
			return nil, err
		}
	}
	if err := body.Close(); err != nil {
		return nil, err
	}
	return message.Bytes(), nil
}
