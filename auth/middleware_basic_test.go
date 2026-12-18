package auth

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

type stubBasic struct {
	user *User
	err  error
}

func (s stubBasic) Authenticate(username, password string) (*User, error) {
	if s.err != nil {
		return nil, s.err
	}
	if username == "reader" && password == "tablet-pass" {
		return s.user, nil
	}
	return nil, ErrInvalidCredentials
}

func TestRequireAuthOrBasicAcceptsLocalPassword(t *testing.T) {
	sm := NewSessionManager("test-secret-32-bytes-long!!!!!!", false)
	mw := NewMiddleware(sm)
	mw.SetBasicAuthenticator(stubBasic{user: &User{Username: "reader", Email: "reader@example.com"}})

	h := mw.RequireAuthOrBasic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := FromContext(r.Context())
		if s == nil || s.Username != "reader" {
			t.Fatalf("missing session user: %+v", s)
		}
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/eink/series", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("reader:tablet-pass")))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestRequireAuthOrBasicRejectsWithoutAuthenticator(t *testing.T) {
	sm := NewSessionManager("test-secret-32-bytes-long!!!!!!", false)
	mw := NewMiddleware(sm) // plex-style: no Basic authenticator

	h := mw.RequireAuthOrBasic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("handler should not run")
	}))

	req := httptest.NewRequest(http.MethodGet, "/eink/series", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("reader:tablet-pass")))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
