package restapi

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/knadh/listmonk/models"
)

// The worked example from AWS's Signature Version 4 documentation
// (IAM ListUsers), which has a published signature.
func TestSigV4KnownVector(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	now := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	sigV4(req, nil, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "", "us-east-1", "iam", now)

	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request, " +
		"SignedHeaders=content-type;host;x-amz-date, " +
		"Signature=5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestSESSend(t *testing.T) {
	var gotPath, gotAuth, gotToken string
	var body sesSend
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotToken = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Amz-Security-Token")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		w.Write([]byte(`{"MessageId":"x"}`))
	}))
	defer srv.Close()

	m, err := New(Options{
		Name: "aws", Provider: ProviderSES, APIKey: "secret", RootURL: srv.URL,
		Extra: map[string]string{"region": "eu-west-1", "access_key_id": "AKIAX", "session_token": "tok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = m.Push(models.Message{
		From: "Me <me@x.com>", To: []string{"a@b.com"}, Subject: "Hi",
		ContentType: "html", Body: []byte("<p>hello</p>"),
		Headers:     map[string][]string{"Cc": {"c@b.com"}, "Bcc": {"d@b.com"}},
		Attachments: []models.Attachment{{Name: "f.txt", Content: []byte("data")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if gotPath != sesPath || gotToken != "tok" {
		t.Fatalf("path=%s token=%s", gotPath, gotToken)
	}
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 Credential=AKIAX/") || !strings.Contains(gotAuth, "/eu-west-1/ses/aws4_request") ||
		!strings.Contains(gotAuth, "SignedHeaders=content-type;host;x-amz-date;x-amz-security-token") {
		t.Fatalf("auth %s", gotAuth)
	}
	if body.FromEmailAddress != "me@x.com" || body.Destination.ToAddresses[0] != "a@b.com" ||
		body.Destination.CcAddresses[0] != "c@b.com" || body.Destination.BccAddresses[0] != "d@b.com" {
		t.Fatalf("body %+v", body)
	}
	raw, err := base64.StdEncoding.DecodeString(body.Content.Raw.Data)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "Subject: Hi") || !strings.Contains(s, "multipart/mixed") || strings.Contains(s, "d@b.com") {
		t.Fatalf("mime:\n%s", s)
	}
}

func TestSESRequiresRegionAndKey(t *testing.T) {
	if _, err := New(Options{Name: "a", Provider: ProviderSES, APIKey: "s"}); err == nil {
		t.Fatal("expected region error")
	}
	if _, err := New(Options{Name: "a", Provider: ProviderSES, APIKey: "s", Extra: map[string]string{"region": "us-east-1"}}); err == nil {
		t.Fatal("expected access key error")
	}
	m, err := New(Options{Name: "a", Provider: ProviderSES, APIKey: "s", Extra: map[string]string{"region": "us-east-1", "access_key_id": "k"}})
	if err != nil || m.o.RootURL != "https://email.us-east-1.amazonaws.com" {
		t.Fatalf("err=%v", err)
	}
}
