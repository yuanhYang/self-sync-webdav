package registration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
)

type registrationTest struct {
	t       *testing.T
	handler http.Handler
	dir     string
	store   *storage.Store
	users   *repository.Accounts
	admin   *http.Cookie
	mu      sync.Mutex
	codes   map[string]string
}

func newRegistrationTest(t *testing.T, mailEnabled bool) *registrationTest {
	t.Helper()
	dir := t.TempDir()
	users, err := repository.Open(filepath.Join(dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = users.Close() })
	store, err := storage.Open(t.Context(), storage.Config{
		Directory: dir, TotalBytes: 4_000_000_000, AvailableBytes: func() (uint64, error) { return 4_000_000_000, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	adminID, err := users.CreateUser(t.Context(), repository.CreateUserParams{
		Username: "admin", Role: "admin", Quota: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	token := "test-admin-session"
	digest := sha256.Sum256([]byte(token))
	if err := users.SaveSession(t.Context(), adminID, digest[:], time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	fixture := &registrationTest{
		t: t, dir: dir, store: store, users: users, codes: make(map[string]string),
		admin: &http.Cookie{Name: auth.CookieName, Value: token},
	}
	var sender Sender
	if mailEnabled {
		sender = func(_ context.Context, email, code string, _ mailPurpose) error {
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			fixture.codes[email] = code
			return nil
		}
	}
	guard := httpguard.New(false)
	mux := http.NewServeMux()
	auth.Handlers{Accounts: users, Guard: guard}.Mount(mux)
	New(users, store, guard, sender, DefaultQuotaBytes).Mount(mux, auth.Middleware{Accounts: users})
	fixture.handler = auth.GuardHTTPS(guard, mux)
	return fixture
}

const (
	publicStatusPath = "/api/v1/auth/registration"
	sendCodePath     = "/api/v1/auth/registration/code"
	registerPath     = "/api/v1/auth/register"
	settingsPath     = "/api/v1/admin/registration"
	invitesPath      = settingsPath + "/invites"
	testPassword     = "a-long-test-password"
)

func (f *registrationTest) request(method, path string, form any, cookie *http.Cookie) *httptest.ResponseRecorder {
	f.t.Helper()
	body, err := json.Marshal(form)
	if err != nil {
		f.t.Error(err)
	}
	req := httptest.NewRequest(method, "https://sync.example.test"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	result := httptest.NewRecorder()
	f.handler.ServeHTTP(result, req)
	return result
}

func (f *registrationTest) call(method, path string, form any, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
	f.t.Helper()
	result := f.request(method, path, form, cookie)
	if result.Code != want {
		f.t.Fatalf("%s %s = %d, want %d (%s)", method, path, result.Code, want, result.Body)
	}
	return result
}

func readData[T any](t *testing.T, result *httptest.ResponseRecorder) T {
	t.Helper()
	var envelope struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func (f *registrationTest) issueInvite() (int64, string) {
	f.t.Helper()
	result := f.call(http.MethodPost, invitesPath, nil, f.admin, http.StatusCreated)
	invite := readData[struct {
		ID   int64  `json:"id"`
		Code string `json:"code"`
	}](f.t, result)
	if len(invite.Code) != 32 || result.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatal("invalid or cacheable invite response")
	}
	return invite.ID, invite.Code
}

func (f *registrationTest) sentCode(email string) string {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	code := f.codes[email]
	if len(code) != 6 {
		f.t.Fatalf("expected six digits for %s", email)
	}
	return code
}

func formFor(email, username, invite, code string) registerForm {
	return registerForm{
		emailForm: emailForm{Email: email, InviteCode: invite},
		Username:  username, Password: testPassword, Code: code,
	}
}

func TestRegistrationWithInviteAndEmail(t *testing.T) {
	f := newRegistrationTest(t, true)
	result := f.call(http.MethodGet, publicStatusPath, nil, nil, http.StatusOK)
	if got := readData[status](t, result); !got.Enabled || !got.InviteRequired {
		t.Fatalf("default settings = %+v", got)
	}
	f.call(http.MethodPatch, settingsPath, map[string]bool{"invite_required": false}, nil, http.StatusUnauthorized)
	f.call(http.MethodPost, sendCodePath, emailForm{Email: "alice@example.test"}, nil, http.StatusBadRequest)
	_, invite := f.issueInvite()
	email := emailForm{Email: "Alice@Example.Test", InviteCode: invite}
	f.call(http.MethodPost, sendCodePath, email, nil, http.StatusOK)
	result = f.call(http.MethodPost, sendCodePath, email, nil, http.StatusTooManyRequests)
	if result.Header().Get("Retry-After") == "" {
		t.Fatal("missing resend retry time")
	}
	code := f.sentCode("Alice@example.test")
	f.call(http.MethodPost, registerPath, formFor("alice@example.test", "alice", invite, code), nil, http.StatusBadRequest)
	f.call(http.MethodPost, registerPath, formFor("Alice@EXAMPLE.TEST", "alice", invite, "invalid"), nil, http.StatusBadRequest)
	f.call(http.MethodPost, registerPath, formFor("Alice@EXAMPLE.TEST", "alice", invite, code), nil, http.StatusCreated)
	f.call(http.MethodPost, registerPath, formFor("Alice@example.test", "alice2", invite, code), nil, http.StatusBadRequest)
	f.call(http.MethodPost, sendCodePath, emailForm{Email: "bob@example.test", InviteCode: invite}, nil, http.StatusBadRequest)

	if info, err := os.Stat(filepath.Join(f.dir, "alice", "zotero")); err != nil || !info.IsDir() {
		t.Fatalf("missing WebDAV directory: %v", err)
	}
	usage := f.store.Usage().Accounts
	if len(usage) != 1 || usage[0].QuotaBytes != 2_000_000_000 {
		t.Fatalf("new account storage quota = %+v", usage)
	}
	result = f.call(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "alice", "password": testPassword}, nil, http.StatusOK)
	cookie := result.Result().Cookies()[0]
	f.call(http.MethodGet, settingsPath, nil, cookie, http.StatusForbidden)
	invites, err := f.users.RegistrationInvites(t.Context())
	if err != nil || len(invites) != 0 {
		t.Fatalf("available invites = %d (%v)", len(invites), err)
	}
}

func TestOptionalInviteAndLivePolicy(t *testing.T) {
	f := newRegistrationTest(t, true)
	requireInvite := func(required bool) {
		f.call(http.MethodPatch, settingsPath, map[string]bool{"invite_required": required}, f.admin, http.StatusOK)
	}
	requireInvite(false)
	const email = "bob@example.test"
	f.call(http.MethodPost, sendCodePath, emailForm{Email: email}, nil, http.StatusOK)
	code := f.sentCode(email)
	signup := formFor(email, "bob", "", code)
	requireInvite(true)
	f.call(http.MethodPost, registerPath, signup, nil, http.StatusBadRequest)
	requireInvite(false)
	_, revoked := f.issueInvite()
	result := f.call(http.MethodGet, settingsPath, nil, f.admin, http.StatusOK)
	config := readData[settings](t, result)
	if config.InviteRequired || len(config.Invites) != 1 || bytes.Contains(result.Body.Bytes(), []byte(revoked)) {
		t.Fatalf("invalid administrator result: %s", result.Body)
	}
	f.call(http.MethodDelete, invitesPath+"/"+strconv.FormatInt(config.Invites[0].ID, 10), nil, f.admin, http.StatusOK)
	signup.InviteCode = revoked
	f.call(http.MethodPost, registerPath, signup, nil, http.StatusBadRequest)
	signup.InviteCode = ""
	f.call(http.MethodPost, registerPath, signup, nil, http.StatusCreated)
}

func TestInviteRejectionsPreserveVerificationAttempts(t *testing.T) {
	f := newRegistrationTest(t, true)
	_, invite := f.issueInvite()
	revokedID, revoked := f.issueInvite()
	f.call(http.MethodDelete, invitesPath+"/"+strconv.FormatInt(revokedID, 10), nil, f.admin, http.StatusOK)
	const email = "member@example.test"
	f.call(http.MethodPost, sendCodePath, emailForm{Email: email, InviteCode: invite}, nil, http.StatusOK)
	for i := range maxAttempts {
		badInvite := ""
		if i%2 == 0 {
			badInvite = revoked
		}
		f.call(http.MethodPost, registerPath, formFor(email, "member", badInvite, "wrong"), nil, http.StatusBadRequest)
	}
	f.call(http.MethodPost, registerPath, formFor(email, "member", invite, f.sentCode(email)), nil, http.StatusCreated)
}

func TestGlobalMailLimitPreservesAddressState(t *testing.T) {
	const email = "member@example.test"
	now := time.Now()
	entry := &challenge{code: "012345", expires: now.Add(codeLifetime), attempts: 2}
	codes := challenges{entries: map[string]*challenge{email: entry}}
	denied := func() time.Duration { return 3 * time.Second }
	for _, address := range []string{email, "new@example.test"} {
		if got, wait := codes.startSend(address, now, denied); got != nil || wait != 3*time.Second {
			t.Fatalf("unexpected global throttling outcome for %s: %v", address, wait)
		}
	}
	if len(codes.entries) != 1 || !entry.nextSend.IsZero() || entry.code != "012345" || entry.attempts != 2 || entry.busy {
		t.Fatal("global refusal modified the address state")
	}
	allow := func() time.Duration { return 0 }
	if got, wait := codes.startSend(email, now.Add(3*time.Second), allow); got != entry || wait != 0 {
		t.Fatalf("address still blocked after global retry interval: %v", wait)
	}
}

func TestConcurrentInviteRedemptionAndOrphanIsolation(t *testing.T) {
	f := newRegistrationTest(t, true)
	_, invite := f.issueInvite()
	forms := []registerForm{
		formFor("alice@example.test", "alice", invite, ""),
		formFor("bob@example.test", "bob", invite, ""),
	}
	for i := range forms {
		f.call(http.MethodPost, sendCodePath, forms[i].emailForm, nil, http.StatusOK)
		forms[i].Code = f.sentCode(forms[i].Email)
	}
	// An existing attachment directory without a database account is private.
	conflict := filepath.Join(f.dir, "alice", "zotero")
	if err := os.MkdirAll(conflict, 0o700); err != nil {
		t.Fatal(err)
	}
	f.call(http.MethodPost, registerPath, forms[0], nil, http.StatusConflict)
	forms[0].Username = "alice-new"

	var wg sync.WaitGroup
	results := make(chan int, len(forms))
	for _, form := range forms {
		wg.Go(func() { results <- f.request(http.MethodPost, registerPath, form, nil).Code })
	}
	wg.Wait()
	close(results)
	count := map[int]int{}
	for code := range results {
		count[code]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusBadRequest] != 1 {
		t.Fatalf("concurrent redemption statuses = %v", count)
	}
}

func TestRegistrationDisabledWithoutSMTP(t *testing.T) {
	f := newRegistrationTest(t, false)
	result := f.call(http.MethodGet, publicStatusPath, nil, nil, http.StatusOK)
	if config := readData[status](t, result); config.Enabled {
		t.Fatal("registration enabled without SMTP")
	}
	f.call(http.MethodPost, sendCodePath, emailForm{Email: "alice@example.test"}, nil, http.StatusServiceUnavailable)
	f.call(http.MethodPost, registerPath, formFor("alice@example.test", "alice", "", "123456"), nil, http.StatusServiceUnavailable)
}

func TestUniqueRegistrationEmail(t *testing.T) {
	f := newRegistrationTest(t, true)
	if err := f.users.SetRegistrationInviteRequired(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob"} {
		_, err := f.users.RegisterUser(t.Context(), repository.CreateUserParams{Username: name, Quota: 1}, "alice@example.test", nil)
		if name == "alice" && err != nil || name == "bob" && !errors.Is(err, repository.ErrRegistrationConflict) {
			t.Fatalf("register %s: %v", name, err)
		}
	}
}

func TestAccountRollbackReleasesInvite(t *testing.T) {
	f := newRegistrationTest(t, true)
	_, invite := f.issueInvite()
	digest := sha256.Sum256([]byte(invite))
	id, err := f.users.RegisterUser(t.Context(), repository.CreateUserParams{Username: "alice", Quota: 1}, "alice@example.test", digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := f.users.DeleteUserRow(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	valid, err := f.users.AvailableRegistrationInvite(t.Context(), digest[:])
	if err != nil || !valid {
		t.Fatalf("invite after account rollback = %t (%v)", valid, err)
	}
}

func TestVerificationAttemptLimitAndExpiry(t *testing.T) {
	now := time.Now()
	codes := challenges{entries: map[string]*challenge{
		"alice@example.test": {code: "012345", expires: now.Add(codeLifetime)},
		"bob@example.test":   {code: "012345", expires: now},
	}}
	if entry, _ := codes.claim("bob@example.test", "012345", now); entry != nil {
		t.Fatal("accepted expired code")
	}
	for range maxAttempts {
		if entry, _ := codes.claim("alice@example.test", "654321", now); entry != nil {
			t.Fatal("accepted incorrect code")
		}
	}
	if entry, _ := codes.claim("alice@example.test", "012345", now); entry != nil {
		t.Fatal("accepted code after too many incorrect guesses")
	}
}

func TestEmailPasswordRecovery(t *testing.T) {
	f := newRegistrationTest(t, true)
	const email = "Owner@example.test"
	_, invite := f.issueInvite()
	f.call("POST", sendCodePath, emailForm{Email: email, InviteCode: invite}, nil, 200)
	signupCode := f.sentCode(email)
	f.call("POST", registerPath, formFor(email, "owner", invite, signupCode), nil, 201)
	f.call("POST", "/api/v1/auth/login", map[string]string{"username": "owner", "password": testPassword}, nil, 200)
	id, _, err := f.users.RecoveryAccount(t.Context(), email)
	if err != nil || id == 0 {
		t.Fatalf("missing recovery account: %v", err)
	}
	const reset = "/api/v1/auth/password-reset"
	payload := map[string]string{"email": "Owner@EXAMPLE.TEST", "password": "different-web-password", "code": signupCode}
	f.call("POST", reset, payload, nil, 400)
	unknown := map[string]string{"email": "unknown@example.test"}
	unknownResult := f.call("POST", reset+"/code", unknown, nil, 200)
	f.mu.Lock()
	delete(f.codes, email)
	f.mu.Unlock()
	knownResult := f.call("POST", reset+"/code", map[string]string{"email": email}, nil, 200)
	if unknownResult.Body.String() != knownResult.Body.String() {
		t.Fatal("reset leaks mailbox membership")
	}
	f.call("POST", reset+"/code", unknown, nil, 429)
	f.call("POST", reset+"/code", map[string]string{"email": email}, nil, 429)
	deadline := time.Now().Add(3 * time.Second)
	for {
		f.mu.Lock()
		code := f.codes[email]
		_, sentToUnknown := f.codes[unknown["email"]]
		f.mu.Unlock()
		if sentToUnknown {
			t.Fatal("sent to unregistered mailbox")
		}
		if code != "" {
			payload["code"] = code
			result := f.request("POST", reset, payload, nil)
			if result.Code == http.StatusOK {
				break
			}
			if result.Code != http.StatusBadRequest {
				t.Fatalf("reset failed: %s", result.Body)
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("recovery mail or reset did not complete")
		}
		time.Sleep(time.Millisecond)
	}
	f.call("POST", reset, payload, nil, 400)
	if count, err := f.users.ActiveSessionCount(t.Context(), id); err != nil || count != 0 {
		t.Fatalf("old sessions = %d: %v", count, err)
	}
	f.call("POST", "/api/v1/auth/login", map[string]string{"username": "owner", "password": testPassword}, nil, 401)
	f.call("POST", "/api/v1/auth/login", map[string]string{"username": "owner", "password": payload["password"]}, nil, 200)
}
