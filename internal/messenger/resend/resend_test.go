package resend

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/knadh/listmonk/models"
)

func newTestMessenger(t *testing.T, h http.HandlerFunc) (*Resend, func()) {
	t.Helper()
	srv := httptest.NewServer(h)
	r, err := New(Options{Name: "resend", APIKey: "re_test_key", RootURL: srv.URL})
	if err != nil {
		srv.Close()
		t.Fatalf("New: %v", err)
	}
	return r, srv.Close
}

func TestNewRequiresAPIKey(t *testing.T) {
	if _, err := New(Options{Name: "resend"}); err == nil {
		t.Fatal("expected error for missing api_key")
	}
}

func TestPushHTMLPayloadAndAuth(t *testing.T) {
	var (
		gotAuth, gotPath, gotCT string
		gotBody                 map[string]any
	)
	r, closeFn := newTestMessenger(t, func(w http.ResponseWriter, req *http.Request) {
		gotAuth = req.Header.Get("Authorization")
		gotPath = req.URL.Path
		gotCT = req.Header.Get("Content-Type")
		b, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	})
	defer closeFn()

	err := r.Push(models.Message{
		From:        "News <news@example.com>",
		To:          []string{"sub@example.org"},
		Subject:     "Hello",
		ContentType: "html",
		Body:        []byte("<p>hi</p>"),
		AltBody:     []byte("hi"),
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}

	if gotAuth != "Bearer re_test_key" {
		t.Errorf("auth header = %q", gotAuth)
	}
	if gotPath != "/emails" {
		t.Errorf("path = %q", gotPath)
	}
	if gotCT != "application/json" {
		t.Errorf("content-type = %q", gotCT)
	}
	if gotBody["from"] != "News <news@example.com>" || gotBody["subject"] != "Hello" {
		t.Errorf("unexpected body: %v", gotBody)
	}
	if gotBody["html"] != "<p>hi</p>" || gotBody["text"] != "hi" {
		t.Errorf("html/text mapping wrong: %v", gotBody)
	}
}

func TestPushPlainTextAndCampaignHeaders(t *testing.T) {
	var gotBody map[string]any
	r, closeFn := newTestMessenger(t, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(b, &gotBody)
	})
	defer closeFn()

	err := r.Push(models.Message{
		From:        "a@example.com",
		To:          []string{"b@example.org"},
		Subject:     "Plain",
		ContentType: "plain",
		Body:        []byte("just text"),
		Campaign: &models.Campaign{
			Headers: models.Headers{{"List-Unsubscribe": "<https://x/unsub>"}},
		},
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if gotBody["text"] != "just text" {
		t.Errorf("text = %v", gotBody["text"])
	}
	if _, ok := gotBody["html"]; ok {
		t.Errorf("html should be omitted for plain messages: %v", gotBody)
	}
	h, _ := gotBody["headers"].(map[string]any)
	if h["List-Unsubscribe"] != "<https://x/unsub>" {
		t.Errorf("headers = %v", gotBody["headers"])
	}
}

func TestPushAttachmentsBase64(t *testing.T) {
	var gotBody struct {
		Attachments []struct {
			Filename string `json:"filename"`
			Content  string `json:"content"`
		} `json:"attachments"`
	}
	r, closeFn := newTestMessenger(t, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(b, &gotBody)
	})
	defer closeFn()

	raw := []byte("file-bytes")
	err := r.Push(models.Message{
		From: "a@example.com", To: []string{"b@example.org"}, Subject: "x",
		ContentType: "html", Body: []byte("<p>x</p>"),
		Attachments: []models.Attachment{{Name: "report.pdf", Content: raw}},
	})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if len(gotBody.Attachments) != 1 {
		t.Fatalf("attachments = %d", len(gotBody.Attachments))
	}
	a := gotBody.Attachments[0]
	dec, _ := base64.StdEncoding.DecodeString(a.Content)
	if a.Filename != "report.pdf" || string(dec) != string(raw) {
		t.Errorf("attachment mismatch: %+v", a)
	}
}

func TestPushReturnsAPIError(t *testing.T) {
	r, closeFn := newTestMessenger(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"invalid from"}`))
	})
	defer closeFn()

	err := r.Push(models.Message{From: "bad", To: []string{"b@example.org"}, Subject: "x", Body: []byte("x")})
	if err == nil {
		t.Fatal("expected error on 422")
	}
	if !strings.Contains(err.Error(), "422") || !strings.Contains(err.Error(), "invalid from") {
		t.Errorf("error should include status and body: %v", err)
	}
}

func TestRootURLTrailingSlashTrimmed(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		gotPath = req.URL.Path
	}))
	defer srv.Close()

	r, err := New(Options{APIKey: "k", RootURL: srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Push(models.Message{From: "a@example.com", To: []string{"b@example.org"}, Subject: "x", Body: []byte("x")})
	if gotPath != "/emails" {
		t.Errorf("path = %q, want /emails", gotPath)
	}
}
