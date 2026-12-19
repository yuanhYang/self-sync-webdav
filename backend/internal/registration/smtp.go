package registration

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type mailPurpose string

const (
	signupMail mailPurpose = "注册"
	resetMail  mailPurpose = "重置网页密码"
)

type Sender func(ctx context.Context, email, code string, purpose mailPurpose) error

// SMTPFromEnv returns a nil sender when SMTP_HOST is unset.
func SMTPFromEnv(getenv func(string) string) (Sender, error) {
	host := strings.TrimSpace(getenv("SMTP_HOST"))
	if host == "" {
		return nil, nil
	}
	from := strings.TrimSpace(getenv("SMTP_FROM"))
	if !validEmail(from) {
		return nil, errors.New("SMTP_FROM must be a plain email address")
	}
	port := getenv("SMTP_PORT")
	if port == "" {
		port = "587"
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return nil, errors.New("SMTP_PORT must be between 1 and 65535")
	}
	mode := getenv("SMTP_TLS_MODE")
	if mode == "" {
		mode = "starttls"
	}
	if mode != "starttls" && mode != "tls" {
		return nil, errors.New("SMTP_TLS_MODE must be starttls or tls")
	}
	user, password := getenv("SMTP_USERNAME"), getenv("SMTP_PASSWORD")
	if (user == "") != (password == "") {
		return nil, errors.New("SMTP_USERNAME and SMTP_PASSWORD must be set together")
	}
	config := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	address := net.JoinHostPort(host, port)

	return func(ctx context.Context, email, code string, purpose mailPurpose) error {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		dialer := &net.Dialer{}
		var conn net.Conn
		var err error
		if mode == "tls" {
			conn, err = (&tls.Dialer{NetDialer: dialer, Config: config}).DialContext(ctx, "tcp", address)
		} else {
			conn, err = dialer.DialContext(ctx, "tcp", address)
		}
		if err != nil {
			return fmt.Errorf("connect SMTP: %w", err)
		}
		defer conn.Close()
		deadline, _ := ctx.Deadline()
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()

		client, err := smtp.NewClient(conn, host)
		if err != nil {
			return err
		}
		defer client.Close()
		if mode == "starttls" {
			if err := client.StartTLS(config); err != nil {
				return err
			}
		}
		if user != "" {
			if err := client.Auth(smtp.PlainAuth("", user, password, host)); err != nil {
				return err
			}
		}
		if err := client.Mail(from); err != nil {
			return err
		}
		if err := client.Rcpt(email); err != nil {
			return err
		}
		message, err := verificationMessage(from, email, code, purpose)
		if err != nil {
			return err
		}
		writer, err := client.Data()
		if err != nil {
			return err
		}
		if _, err := writer.Write(message); err != nil {
			return err
		}
		return writer.Close()
	}, nil
}

func validEmail(email string) bool {
	if len(email) > 254 || strings.ContainsAny(email, "<>\r\n") {
		return false
	}
	for i := range len(email) {
		if email[i] <= ' ' || email[i] >= 127 {
			return false
		}
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email
}
