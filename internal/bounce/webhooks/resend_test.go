package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"testing"
	"time"

	"github.com/knadh/listmonk/models"
)

const resendTestSecret = "whsec_" + "MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw" // base64 of 24 bytes

func resendSign(t *testing.T, secret, id, ts string, body []byte) string {
	t.Helper()
	key, _ := base64.StdEncoding.DecodeString(secret[len("whsec_"):])
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "." + string(body)))
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestResendBounce(t *testing.T) {
	r, err := NewResend(resendTestSecret)
	if err != nil {
		t.Fatal(err)
	}

	camp, sub := "11111111-2222-3333-4444-555555555555", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	body := []byte(`{"type":"email.bounced","created_at":"2026-12-20T10:00:00.000Z","data":{"created_at":"2026-12-20T10:00:00.000Z","email_id":"e1","to":["Bob@Example.org"],"tags":{"listmonk_campaign":"` + camp + `","listmonk_subscriber":"` + sub + `"},"bounce":{"type":"Permanent","subType":"General","message":"x"}}}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := resendSign(t, resendTestSecret, "msg_1", ts, body)

	bs, err := r.ProcessBounce("msg_1", ts, sig, body)
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 1 {
		t.Fatalf("bounces = %d", len(bs))
	}
	b := bs[0]
	if b.Email != "bob@example.org" || b.Type != models.BounceTypeHard || b.CampaignUUID != camp || b.SubscriberUUID != sub || b.Source != "resend" {
		t.Errorf("bounce = %+v", b)
	}

	// A rotated secret leaves several signatures in the header.
	if _, err := r.ProcessBounce("msg_1", ts, "v1,AAAA "+sig, body); err != nil {
		t.Errorf("multi-signature header: %v", err)
	}
}

func TestResendTypesAndTagFormats(t *testing.T) {
	r, _ := NewResend(resendTestSecret)
	ts := strconv.FormatInt(time.Now().Unix(), 10)

	run := func(js string) []models.Bounce {
		body := []byte(js)
		bs, err := r.ProcessBounce("m", ts, resendSign(t, resendTestSecret, "m", ts, body), body)
		if err != nil {
			t.Fatal(err)
		}
		return bs
	}

	if bs := run(`{"type":"email.bounced","data":{"to":["a@b.co"],"bounce":{"type":"Transient"}}}`); len(bs) != 1 || bs[0].Type != models.BounceTypeSoft {
		t.Errorf("transient: %+v", bs)
	}
	if bs := run(`{"type":"email.bounced","data":{"to":["a@b.co"],"bounce":{"type":"Undetermined"}}}`); bs[0].Type != models.BounceTypeSoft {
		t.Errorf("undetermined: %+v", bs)
	}
	if bs := run(`{"type":"email.complained","data":{"to":["a@b.co","c@d.co"]}}`); len(bs) != 2 || bs[0].Type != models.BounceTypeComplaint {
		t.Errorf("complaint: %+v", bs)
	}
	if bs := run(`{"type":"email.delivered","data":{"to":["a@b.co"]}}`); len(bs) != 0 {
		t.Errorf("delivered must be ignored: %+v", bs)
	}
	bs := run(`{"type":"email.bounced","data":{"to":["a@b.co"],"tags":[{"name":"listmonk_campaign","value":"cc"}],"bounce":{"type":"Permanent"}}}`)
	if bs[0].CampaignUUID != "cc" {
		t.Errorf("array tags: %+v", bs[0])
	}
}

func TestResendRejectsBadRequests(t *testing.T) {
	r, _ := NewResend(resendTestSecret)
	body := []byte(`{"type":"email.bounced","data":{"to":["a@b.co"]}}`)
	now := strconv.FormatInt(time.Now().Unix(), 10)
	old := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)

	cases := map[string][3]string{
		"bad sig":      {"m", now, "v1,AAAA"},
		"missing":      {"", "", ""},
		"old":          {"m", old, resendSign(t, resendTestSecret, "m", old, body)},
		"wrong secret": {"m", now, resendSign(t, "whsec_"+"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "m", now, body)},
		"bad version":  {"m", now, "v2" + resendSign(t, resendTestSecret, "m", now, body)[2:]},
		"bad ts":       {"m", "x", "v1,AAAA"},
	}
	for name, c := range cases {
		if _, err := r.ProcessBounce(c[0], c[1], c[2], body); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}

	// Tampered body.
	sig := resendSign(t, resendTestSecret, "m", now, body)
	if _, err := r.ProcessBounce("m", now, sig, append(body, ' ')); err == nil {
		t.Error("tampered body accepted")
	}
}

func TestNewResendSecret(t *testing.T) {
	for _, s := range []string{"", "  ", "whsec_!!!"} {
		if _, err := NewResend(s); err == nil {
			t.Errorf("secret %q accepted", s)
		}
	}
}
