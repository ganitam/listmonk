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
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

const (
	// ProviderOCI is Oracle Cloud Infrastructure Email Delivery.
	ProviderOCI = "oci"

	ociAPIVersion = "20220926"
	ociSubmitPath = "/" + ociAPIVersion + "/actions/submitEmail"
	ociRawPath    = "/" + ociAPIVersion + "/actions/submitRawEmail"

	// Keys of Options.Extra.
	ociRegion      = "region"
	ociTenancy     = "tenancy_ocid"
	ociUser        = "user_ocid"
	ociFingerprint = "fingerprint"
	ociCompartment = "compartment_id"
)

func init() {
	Register(ProviderOCI, newOCI, ociRegion, ociTenancy, ociUser, ociFingerprint, ociCompartment)
}

// oci is the Backend for Oracle Cloud Email Delivery's HTTPS submission API
// (SubmitEmail and, for messages with attachments, SubmitRawEmail). Requests
// are signed with an IAM user's API signing key. The API key setting holds the
// PEM encoded (unencrypted) private key. The sender address must be an
// approved sender in the compartment.
type oci struct {
	region, tenancy, user, fingerprint, compartment string
	key                                             *rsa.PrivateKey
}

func newOCI(o Options) (Backend, error) {
	b := &oci{
		region:      strings.TrimSpace(o.Extra[ociRegion]),
		tenancy:     strings.TrimSpace(o.Extra[ociTenancy]),
		user:        strings.TrimSpace(o.Extra[ociUser]),
		fingerprint: strings.TrimSpace(o.Extra[ociFingerprint]),
		compartment: strings.TrimSpace(o.Extra[ociCompartment]),
	}
	for k, v := range map[string]string{
		ociRegion: b.region, ociTenancy: b.tenancy, ociUser: b.user,
		ociFingerprint: b.fingerprint, ociCompartment: b.compartment,
	} {
		if v == "" {
			return nil, fmt.Errorf("oci: %s is required", k)
		}
	}

	key, err := parseRSAKey(o.APIKey)
	if err != nil {
		return nil, fmt.Errorf("oci: %v", err)
	}
	b.key = key

	return b, nil
}

// parseRSAKey parses an unencrypted PKCS#1 or PKCS#8 PEM RSA private key.
func parseRSAKey(s string) (*rsa.PrivateKey, error) {
	blk, _ := pem.Decode([]byte(strings.TrimSpace(s)))
	if blk == nil {
		return nil, errors.New("the API key must be a PEM encoded RSA private key")
	}
	if x509.IsEncryptedPEMBlock(blk) || strings.Contains(blk.Type, "ENCRYPTED") { //nolint:staticcheck
		return nil, errors.New("encrypted private keys are not supported, use a key without a passphrase")
	}

	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, errors.New("could not parse the private key")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the private key is not an RSA key")
	}
	return rk, nil
}

// DefaultRootURL is the submission endpoint of the region. The exact
// "Public Endpoint" is shown on the Email Delivery > Configuration page in
// the OCI console and can be set as the URL.
func (b *oci) DefaultRootURL() string {
	return "https://cell0.submit.email." + b.region + ".oci.oraclecloud.com"
}

func (*oci) Auth(http.Header, string) {}

func (*oci) IdempotencyHeader() string { return "" }

func (*oci) MaxBatch() int { return 0 }

func (*oci) CanBatch(models.Message) bool { return false }

func (*oci) Batch([]models.Message) (Request, error) {
	return Request{}, errors.New("oci: batching is not supported")
}

func (*oci) ErrMessage(b []byte) string { return errMessage(b) }

type ociAddr struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type ociSubmit struct {
	Sender struct {
		SenderAddress ociAddr `json:"senderAddress"`
		CompartmentID string  `json:"compartmentId"`
	} `json:"sender"`
	Recipients struct {
		To  []ociAddr `json:"to,omitempty"`
		Cc  []ociAddr `json:"cc,omitempty"`
		Bcc []ociAddr `json:"bcc,omitempty"`
	} `json:"recipients"`
	Subject      string            `json:"subject"`
	BodyHTML     string            `json:"bodyHtml,omitempty"`
	BodyText     string            `json:"bodyText,omitempty"`
	ReplyTo      []ociAddr         `json:"replyTo,omitempty"`
	HeaderFields map[string]string `json:"headerFields,omitempty"`
}

func toOCIAddrs(list []string) ([]ociAddr, error) {
	out := make([]ociAddr, 0, len(list))
	for _, s := range list {
		a, err := parseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("invalid address '%s': %v", s, err)
		}
		out = append(out, ociAddr{Email: a.Address, Name: a.Name})
	}
	return out, nil
}

func (b *oci) Single(m models.Message) (Request, error) {
	from, err := parseAddr(m.From)
	if err != nil {
		return Request{}, fmt.Errorf("oci: invalid From address: %v", err)
	}
	cc, bcc, replyTo, custom := splitHeaders(m)

	if len(m.Attachments) > 0 {
		return b.raw(m, from, cc, bcc, replyTo, custom)
	}

	var s ociSubmit
	s.Sender.SenderAddress = ociAddr{Email: from.Address, Name: from.Name}
	s.Sender.CompartmentID = b.compartment
	s.Subject = m.Subject
	s.HeaderFields = custom

	if m.ContentType == "plain" {
		s.BodyText = string(m.Body)
	} else {
		s.BodyHTML = string(m.Body)
		s.BodyText = string(m.AltBody)
	}

	for _, p := range []struct {
		in  []string
		out *[]ociAddr
	}{{m.To, &s.Recipients.To}, {cc, &s.Recipients.Cc}, {bcc, &s.Recipients.Bcc}, {replyTo, &s.ReplyTo}} {
		if *p.out, err = toOCIAddrs(p.in); err != nil {
			return Request{}, fmt.Errorf("oci: %v", err)
		}
	}

	body, err := json.Marshal(s)
	return Request{Path: ociSubmitPath, Body: body}, err
}

// raw builds a SubmitRawEmail request (a MIME message), which is the only
// way to send attachments.
func (b *oci) raw(m models.Message, from *mail.Address, cc, bcc, replyTo []string, custom map[string]string) (Request, error) {
	var rcpts []string
	for _, l := range [][]string{m.To, cc, bcc} {
		as, err := toOCIAddrs(l)
		if err != nil {
			return Request{}, fmt.Errorf("oci: %v", err)
		}
		for _, a := range as {
			rcpts = append(rcpts, a.Email)
		}
	}

	msg, err := buildMIME(m, from, cc, replyTo, custom)
	if err != nil {
		return Request{}, fmt.Errorf("oci: %v", err)
	}

	return Request{
		Path:        ociRawPath,
		Body:        msg,
		ContentType: "message/rfc822",
		Header: map[string]string{
			"compartment-id": b.compartment,
			"sender":         from.Address,
			"recipients":     strings.Join(rcpts, ","),
		},
	}, nil
}

// Sign implements the OCI HTTP request signature (draft-cavage-http-signatures
// with rsa-sha256), signing the date, request target, host and, as this is a
// POST with a body, content-length, content-type and x-content-sha256.
func (b *oci) Sign(req *http.Request, body []byte) error {
	req.Header.Set("Date", time.Now().UTC().Format(http.TimeFormat))

	sum := sha256.Sum256(body)
	req.Header.Set("X-Content-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
	req.Header.Set("Content-Length", strconv.Itoa(len(body)))

	names := []string{"date", "(request-target)", "host", "content-length", "content-type", "x-content-sha256"}
	lines := make([]string, 0, len(names))
	for _, n := range names {
		var v string
		switch n {
		case "(request-target)":
			v = strings.ToLower(req.Method) + " " + req.URL.RequestURI()
		case "host":
			v = req.URL.Host
		default:
			v = req.Header.Get(n)
		}
		lines = append(lines, n+": "+v)
	}

	h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	sig, err := rsa.SignPKCS1v15(rand.Reader, b.key, crypto.SHA256, h[:])
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", fmt.Sprintf(
		`Signature version="1",headers="%s",keyId="%s/%s/%s",algorithm="rsa-sha256",signature="%s"`,
		strings.Join(names, " "), b.tenancy, b.user, b.fingerprint, base64.StdEncoding.EncodeToString(sig)))
	return nil
}

// buildMIME renders the message as an RFC 5322 / MIME message:
// mixed[ related[ alternative[text, html], inline... ], attachments... ].
func buildMIME(m models.Message, from *mail.Address, cc, replyTo []string, custom map[string]string) ([]byte, error) {
	var inline, files []models.Attachment
	for _, a := range m.Attachments {
		if a.IsInline {
			inline = append(inline, a)
		} else {
			files = append(files, a)
		}
	}

	text, html := string(m.AltBody), string(m.Body)
	if m.ContentType == "plain" {
		text, html = string(m.Body), ""
	}

	// Innermost: text and/or html.
	ct, body, err := mimeBodies(text, html)
	if err != nil {
		return nil, err
	}

	if len(inline) > 0 && html != "" {
		if ct, body, err = mimeWrap("related", ct, body, inline); err != nil {
			return nil, err
		}
	} else {
		files = append(inline, files...)
	}
	if len(files) > 0 {
		if ct, body, err = mimeWrap("mixed", ct, body, files); err != nil {
			return nil, err
		}
	}

	var buf bytes.Buffer
	wh := func(k, v string) { buf.WriteString(k + ": " + v + "\r\n") }

	wh("From", from.String())
	wh("To", strings.Join(m.To, ", "))
	if len(cc) > 0 {
		wh("Cc", strings.Join(cc, ", "))
	}
	if len(replyTo) > 0 {
		wh("Reply-To", strings.Join(replyTo, ", "))
	}
	wh("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	wh("Date", time.Now().Format(time.RFC1123Z))
	wh("MIME-Version", "1.0")
	for k, v := range custom {
		// Header values can't contain line breaks.
		wh(k, strings.NewReplacer("\r", " ", "\n", " ").Replace(v))
	}
	wh("Content-Type", ct)
	buf.WriteString("\r\n")
	buf.Write(body)

	return buf.Bytes(), nil
}

// mimeBodies returns the content type and body of the text and html parts.
func mimeBodies(text, html string) (string, []byte, error) {
	switch {
	case html == "":
		return "text/plain; charset=utf-8", qpEncode(text), nil
	case text == "":
		return "text/html; charset=utf-8", qpEncode(html), nil
	}

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, p := range []struct{ ct, s string }{{"text/plain", text}, {"text/html", html}} {
		pw, err := w.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {p.ct + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return "", nil, err
		}
		if _, err := pw.Write(qpEncode(p.s)); err != nil {
			return "", nil, err
		}
	}
	if err := w.Close(); err != nil {
		return "", nil, err
	}
	return "multipart/alternative; boundary=" + w.Boundary(), buf.Bytes(), nil
}

func qpEncode(s string) []byte {
	var buf bytes.Buffer
	w := quotedprintable.NewWriter(&buf)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return buf.Bytes()
}

// mimeWrap wraps a part and attachments in a multipart/<sub> container.
func mimeWrap(sub, ct string, body []byte, atts []models.Attachment) (string, []byte, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)

	h := textproto.MIMEHeader{"Content-Type": {ct}}
	if !strings.HasPrefix(ct, "multipart/") {
		h.Set("Content-Transfer-Encoding", "quoted-printable")
	}
	pw, err := w.CreatePart(h)
	if err != nil {
		return "", nil, err
	}
	if _, err := pw.Write(body); err != nil {
		return "", nil, err
	}

	for _, a := range atts {
		actype := "application/octet-stream"
		if v := a.Header.Get("Content-Type"); v != "" {
			actype = v
		}
		disp := "attachment"
		ah := textproto.MIMEHeader{
			"Content-Type":              {actype},
			"Content-Transfer-Encoding": {"base64"},
		}
		if a.IsInline {
			disp = "inline"
			if id := strings.Trim(strings.TrimSpace(a.Header.Get("Content-Id")), "<>"); id != "" {
				ah.Set("Content-Id", "<"+id+">")
			}
		}
		ah.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": a.Name}))

		pw, err := w.CreatePart(ah)
		if err != nil {
			return "", nil, err
		}
		if err := writeBase64(pw, a.Content); err != nil {
			return "", nil, err
		}
	}

	if err := w.Close(); err != nil {
		return "", nil, err
	}
	return "multipart/" + sub + "; boundary=" + w.Boundary(), buf.Bytes(), nil
}

// writeBase64 writes base64 in 76 character lines.
func writeBase64(w io.Writer, b []byte) error {
	enc := base64.StdEncoding.EncodeToString(b)
	for len(enc) > 76 {
		if _, err := io.WriteString(w, enc[:76]+"\r\n"); err != nil {
			return err
		}
		enc = enc[76:]
	}
	_, err := io.WriteString(w, enc+"\r\n")
	return err
}
