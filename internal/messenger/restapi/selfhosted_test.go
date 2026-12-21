package restapi

import (
	"encoding/json"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/knadh/listmonk/models"
)

func TestReloopSend(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderReloop}, nil)

	m := baseMsg()
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Cc", "cc@example.org")
	m.Headers.Set("List-Unsubscribe", "<https://x/u>")
	m.Headers.Set("X-Listmonk-Campaign", "11111111-2222-3333-4444-555555555555")
	m.Attachments = []models.Attachment{{Name: "a.txt", Content: []byte("hi")}}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	req := cap.reqs[0]
	if req.URL.Path != "/api/mail/v1/send" || req.Header.Get("x-api-key") != "re_test_key" || req.Header.Get("Authorization") != "" || req.Header.Get("Idempotency-Key") == "" {
		t.Errorf("path=%s headers=%v", req.URL.Path, req.Header)
	}
	var e reloopMail
	if err := json.Unmarshal(cap.raw[0], &e); err != nil {
		t.Fatal(err)
	}
	if e.HTML != "<p>hi</p>" || e.Text != "hi" || len(e.Cc) != 1 || len(e.Tags) != 1 || e.Tags[0].Name != TagCampaign {
		t.Errorf("mail = %+v", e)
	}
	if e.Headers["List-Unsubscribe"] == "" || len(e.Attachments) != 1 || e.Attachments[0].Content != "aGk=" {
		t.Errorf("headers/attachments = %v %+v", e.Headers, e.Attachments)
	}
}

func TestSelfHostedRequireURL(t *testing.T) {
	for _, p := range []string{ProviderFreesend, ProviderFreeResend, ProviderPostal} {
		if _, err := New(Options{Name: "x", APIKey: "k", Provider: p}); err == nil {
			t.Errorf("%s: root_url must be required", p)
		}
	}
}

func TestFreesendSend(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderFreesend}, func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"message":"Email sent successfully"}`))
	})

	m := baseMsg()
	m.To = []string{"a@example.org", "b@example.org"}
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Reply-To", "r@example.org")
	m.Headers.Set("List-Unsubscribe", "<https://x/u>")
	imgHdr := textproto.MIMEHeader{}
	imgHdr.Set("Content-Type", "image/png; name=logo.png")
	imgHdr.Set("Content-Id", "<logo1>")
	m.Attachments = []models.Attachment{{Name: "logo.png", Header: imgHdr, Content: []byte{1}, IsInline: true}}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	req := cap.reqs[0]
	if req.URL.Path != "/api/send-email" || req.Header.Get("Authorization") != "Bearer re_test_key" {
		t.Errorf("path=%s", req.URL.Path)
	}
	var e freesendMail
	_ = json.Unmarshal(cap.raw[0], &e)
	if e.FromName != "News" || e.FromEmail != "news@example.com" || e.To != "a@example.org, b@example.org" || e.ReplyTo != "r@example.org" {
		t.Errorf("mail = %+v", e)
	}
	if len(e.Attachments) != 1 || e.Attachments[0].ContentType != "image/png" || e.Attachments[0].ContentID != "logo1" {
		t.Errorf("attachments = %+v", e.Attachments)
	}
}

func TestFreeResendSend(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderFreeResend}, nil)

	m := baseMsg()
	m.To = []string{"Bob <bob@example.org>"}
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Bcc", "Hidden <h@example.org>")
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	if cap.reqs[0].URL.Path != "/api/emails" {
		t.Errorf("path = %s", cap.reqs[0].URL.Path)
	}
	var e freeResendMail
	_ = json.Unmarshal(cap.raw[0], &e)
	// The API only accepts bare addresses.
	if e.From != "news@example.com" || len(e.To) != 1 || e.To[0] != "bob@example.org" || len(e.Bcc) != 1 || e.Bcc[0] != "h@example.org" {
		t.Errorf("mail = %+v", e)
	}
}

func TestSelfHostedErrors(t *testing.T) {
	r, _, _ := newMessenger(t, Options{Provider: ProviderFreeResend, RootURL: "x"}, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"Domain not verified"}`))
	})
	if err := r.Push(baseMsg()); err == nil || !strings.Contains(err.Error(), "Domain not verified") {
		t.Errorf("err = %v", err)
	}
}
