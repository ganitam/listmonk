package restapi

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"testing"

	"github.com/knadh/listmonk/models"
)

func ociKey(t *testing.T, pkcs8 bool) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	blk := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}
	if pkcs8 {
		b, _ := x509.MarshalPKCS8PrivateKey(k)
		blk = &pem.Block{Type: "PRIVATE KEY", Bytes: b}
	}
	return k, string(pem.EncodeToMemory(blk))
}

func ociOpts(pemKey string) Options {
	return Options{
		Name: "oci", Provider: ProviderOCI, APIKey: pemKey,
		Extra: map[string]string{
			ociRegion: "eu-frankfurt-1", ociTenancy: "ocid1.tenancy.oc1..t", ociUser: "ocid1.user.oc1..u",
			ociFingerprint: "aa:bb:cc", ociCompartment: "ocid1.compartment.oc1..c",
		},
	}
}

// verifySignature recomputes the signing string from the request as the
// server would, and checks the RSA signature with the public key.
func verifySignature(t *testing.T, r *http.Request, body []byte, pub *rsa.PublicKey) {
	t.Helper()

	auth := r.Header.Get("Authorization")
	m := regexp.MustCompile(`^Signature version="1",headers="([^"]+)",keyId="([^"]+)",algorithm="rsa-sha256",signature="([^"]+)"$`).FindStringSubmatch(auth)
	if m == nil {
		t.Fatalf("bad Authorization header: %s", auth)
	}
	if m[1] != "date (request-target) host content-length content-type x-content-sha256" {
		t.Errorf("signed headers = %s", m[1])
	}
	if m[2] != "ocid1.tenancy.oc1..t/ocid1.user.oc1..u/aa:bb:cc" {
		t.Errorf("keyId = %s", m[2])
	}

	var lines []string
	for _, n := range strings.Fields(m[1]) {
		var v string
		switch n {
		case "(request-target)":
			v = "post " + r.URL.RequestURI()
		case "host":
			v = r.Host
		default:
			v = r.Header.Get(n)
		}
		lines = append(lines, n+": "+v)
	}
	h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	sig, _ := base64.StdEncoding.DecodeString(m[3])
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig); err != nil {
		t.Errorf("signature does not verify: %v", err)
	}

	sum := sha256.Sum256(body)
	if r.Header.Get("X-Content-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
		t.Error("x-content-sha256 mismatch")
	}
	if r.Header.Get("Date") == "" {
		t.Error("no Date header")
	}
}

func TestOCISubmitEmail(t *testing.T) {
	k, pemKey := ociKey(t, false)
	r, cap, _ := newMessenger(t, ociOpts(pemKey), nil)

	m := baseMsg()
	m.To = []string{"Bob <bob@example.org>"}
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Cc", "cc@example.org")
	m.Headers.Set("Bcc", "bcc@example.org")
	m.Headers.Set("Reply-To", "Support <help@example.com>")
	m.Headers.Set("List-Unsubscribe", "<https://x/u>")
	m.Headers.Set("Message-Id", "<drop@me>")
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	if cap.count() != 1 {
		t.Fatalf("requests = %d", cap.count())
	}
	req := cap.reqs[0]
	if req.URL.Path != "/20220926/actions/submitEmail" || req.Header.Get("Content-Type") != "application/json" {
		t.Errorf("path=%s ct=%s", req.URL.Path, req.Header.Get("Content-Type"))
	}
	verifySignature(t, req, cap.raw[0], &k.PublicKey)

	var s ociSubmit
	if err := json.Unmarshal(cap.raw[0], &s); err != nil {
		t.Fatal(err)
	}
	if s.Sender.SenderAddress.Email != "news@example.com" || s.Sender.SenderAddress.Name != "News" || s.Sender.CompartmentID != "ocid1.compartment.oc1..c" {
		t.Errorf("sender = %+v", s.Sender)
	}
	if len(s.Recipients.To) != 1 || s.Recipients.To[0].Email != "bob@example.org" || s.Recipients.To[0].Name != "Bob" {
		t.Errorf("to = %+v", s.Recipients.To)
	}
	if len(s.Recipients.Cc) != 1 || len(s.Recipients.Bcc) != 1 || len(s.ReplyTo) != 1 || s.ReplyTo[0].Email != "help@example.com" {
		t.Errorf("cc/bcc/reply-to: %+v %+v", s.Recipients, s.ReplyTo)
	}
	if s.Subject != "Hello" || s.BodyHTML != "<p>hi</p>" || s.BodyText != "hi" {
		t.Errorf("content = %+v", s)
	}
	if s.HeaderFields["List-Unsubscribe"] != "<https://x/u>" || len(s.HeaderFields) != 1 {
		t.Errorf("headerFields = %v", s.HeaderFields)
	}
}

func TestOCIRawEmailWithAttachments(t *testing.T) {
	k, pemKey := ociKey(t, true) // PKCS#8 also works.
	r, cap, _ := newMessenger(t, ociOpts(pemKey), nil)

	m := baseMsg()
	m.Subject = "Héllo ✓"
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Bcc", "bcc@example.org")
	m.Headers.Set("X-Listmonk-Campaign", "abc")
	pdfHdr := textproto.MIMEHeader{}
	pdfHdr.Set("Content-Type", "application/pdf")
	imgHdr := textproto.MIMEHeader{}
	imgHdr.Set("Content-Type", "image/png")
	imgHdr.Set("Content-Id", "<logo1>")
	m.Attachments = []models.Attachment{
		{Name: "r.pdf", Header: pdfHdr, Content: []byte("%PDF-1.4 hello")},
		{Name: "logo.png", Header: imgHdr, Content: []byte{1, 2, 3}, IsInline: true},
	}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	req := cap.reqs[0]
	if req.URL.Path != "/20220926/actions/submitRawEmail" || req.Header.Get("Content-Type") != "message/rfc822" {
		t.Fatalf("path=%s ct=%s", req.URL.Path, req.Header.Get("Content-Type"))
	}
	if req.Header.Get("Compartment-Id") != "ocid1.compartment.oc1..c" || req.Header.Get("Sender") != "news@example.com" ||
		req.Header.Get("Recipients") != "sub@example.org,bcc@example.org" {
		t.Errorf("headers: %v", req.Header)
	}
	verifySignature(t, req, cap.raw[0], &k.PublicKey)

	msg, err := mail.ReadMessage(bytes.NewReader(cap.raw[0]))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Error("Bcc must not be in the MIME headers")
	}
	if msg.Header.Get("X-Listmonk-Campaign") != "abc" || msg.Header.Get("To") != "sub@example.org" {
		t.Errorf("headers = %v", msg.Header)
	}
	subj, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if subj != "Héllo ✓" {
		t.Errorf("subject = %q", subj)
	}

	mt, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mt != "multipart/mixed" {
		t.Fatalf("top = %s", mt)
	}
	var seen []string
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		pt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		seen = append(seen, pt)
		if pt == "application/pdf" {
			b, _ := io.ReadAll(base64Reader(p))
			if string(b) != "%PDF-1.4 hello" {
				t.Errorf("pdf = %q", b)
			}
		}
	}
	// The inline image is only inline when there is HTML. It is wrapped with
	// the body into multipart/related, which is the first part.
	if len(seen) != 2 || seen[0] != "multipart/related" || seen[1] != "application/pdf" {
		t.Errorf("parts = %v", seen)
	}
}

func base64Reader(p *multipart.Part) io.Reader {
	return base64.NewDecoder(base64.StdEncoding, p)
}

func TestOCIValidation(t *testing.T) {
	_, pemKey := ociKey(t, false)

	o := ociOpts(pemKey)
	if _, err := New(o); err != nil {
		t.Fatalf("valid options: %v", err)
	}

	for _, k := range RequiredExtra(ProviderOCI) {
		o := ociOpts(pemKey)
		o.Extra = map[string]string{}
		for kk, v := range ociOpts(pemKey).Extra {
			if kk != k {
				o.Extra[kk] = v
			}
		}
		if _, err := New(o); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("missing %s: err = %v", k, err)
		}
	}

	for name, key := range map[string]string{
		"not pem":   "abc",
		"encrypted": "-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----",
		"garbage":   "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----",
	} {
		if _, err := New(ociOpts(key)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}

	// Default endpoint comes from the region.
	r, err := New(ociOpts(pemKey))
	if err != nil {
		t.Fatal(err)
	}
	if r.o.RootURL != "https://cell0.submit.email.eu-frankfurt-1.oci.oraclecloud.com" {
		t.Errorf("root url = %s", r.o.RootURL)
	}
}

func TestOCIRetriesResignEachAttempt(t *testing.T) {
	k, pemKey := ociKey(t, false)
	o := ociOpts(pemKey)
	o.MaxMsgRetries = 1
	n := 0
	r, cap, _ := newMessenger(t, o, func(w http.ResponseWriter, req *http.Request) {
		n++
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"TooManyRequests","message":"slow down"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	if err := r.Push(baseMsg()); err != nil {
		t.Fatal(err)
	}
	if cap.count() != 2 {
		t.Fatalf("requests = %d", cap.count())
	}
	for i := range cap.reqs {
		verifySignature(t, cap.reqs[i], cap.raw[i], &k.PublicKey)
	}
}

func TestOCIErrorMessage(t *testing.T) {
	_, pemKey := ociKey(t, false)
	r, _, _ := newMessenger(t, ociOpts(pemKey), func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"NotAuthenticated","message":"The required information to complete authentication was not provided"}`))
	})
	err := r.Push(baseMsg())
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "authentication") {
		t.Errorf("err = %v", err)
	}
}
