package restapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

const (
	// ProviderSES is Amazon SES, through its v2 REST API (not SMTP).
	ProviderSES = "ses"

	sesPath = "/v2/email/outbound-emails"

	// Keys of Options.Extra.
	sesRegion      = "region"
	sesAccessKeyID = "access_key_id"
	sesSessionTok  = "session_token"
)

func init() {
	Register(ProviderSES, newSES, sesRegion, sesAccessKeyID)
}

// ses is the Backend for Amazon SES v2's SendEmail API. The API key setting
// is the IAM secret access key and Extra holds the region and access key ID
// (and an optional session token for temporary credentials). Every message is
// sent as raw MIME, which carries attachments, cc and custom headers alike.
// Requests are signed with AWS Signature Version 4. SES has no idempotency
// key, so a retry after a lost response can, rarely, deliver a message twice.
type ses struct {
	region, accessKey, secret, token string
}

func newSES(o Options) (Backend, error) {
	b := &ses{
		region:    strings.TrimSpace(o.Extra[sesRegion]),
		accessKey: strings.TrimSpace(o.Extra[sesAccessKeyID]),
		secret:    strings.TrimSpace(o.APIKey),
		token:     strings.TrimSpace(o.Extra[sesSessionTok]),
	}
	if b.region == "" {
		return nil, fmt.Errorf("ses: %s is required", sesRegion)
	}
	if b.accessKey == "" {
		return nil, fmt.Errorf("ses: %s is required", sesAccessKeyID)
	}
	return b, nil
}

func (b *ses) DefaultRootURL() string { return "https://email." + b.region + ".amazonaws.com" }

func (*ses) Auth(http.Header, string) {}

func (*ses) IdempotencyHeader() string { return "" }

func (*ses) MaxBatch() int { return 0 }

func (*ses) CanBatch(models.Message) bool { return false }

func (*ses) Batch([]models.Message) (Request, error) {
	return Request{}, errNoBatch("ses")
}

// SES error bodies are {"message": "..."} (the error type is in a header).
func (*ses) ErrMessage(body []byte) string { return errMessage(body) }

type sesRaw struct {
	Data string `json:"Data"`
}

type sesSend struct {
	FromEmailAddress string `json:"FromEmailAddress"`
	Destination      struct {
		ToAddresses  []string `json:"ToAddresses"`
		CcAddresses  []string `json:"CcAddresses,omitempty"`
		BccAddresses []string `json:"BccAddresses,omitempty"`
	} `json:"Destination"`
	Content struct {
		Raw sesRaw `json:"Raw"`
	} `json:"Content"`
}

func (b *ses) Single(m models.Message) (Request, error) {
	from, err := parseAddr(m.From)
	if err != nil {
		return Request{}, fmt.Errorf("ses: invalid From address: %v", err)
	}
	cc, bcc, replyTo, custom := splitHeaders(m)

	mimeMsg, err := buildMIME(m, from, cc, replyTo, custom)
	if err != nil {
		return Request{}, fmt.Errorf("ses: %v", err)
	}

	var s sesSend
	s.FromEmailAddress = from.Address
	s.Destination.ToAddresses = splitAddrs(m.To...)
	s.Destination.CcAddresses = splitAddrs(cc...)
	s.Destination.BccAddresses = splitAddrs(bcc...)
	s.Content.Raw.Data = base64.StdEncoding.EncodeToString(mimeMsg)

	body, err := json.Marshal(s)
	return Request{Path: sesPath, Body: body}, err
}

// Sign implements AWS Signature Version 4 for the "ses" service.
func (b *ses) Sign(req *http.Request, body []byte) error {
	sigV4(req, body, b.accessKey, b.secret, b.token, b.region, "ses", time.Now().UTC())
	return nil
}

// sigV4 signs req in place (headers content-type, host, x-amz-date and, with
// temporary credentials, x-amz-security-token).
func sigV4(req *http.Request, body []byte, accessKey, secret, token, region, service string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	day := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	if token != "" {
		req.Header.Set("X-Amz-Security-Token", token)
	}

	// Canonical headers: lower case names, sorted, trimmed values.
	signed := map[string]string{"host": req.URL.Host, "x-amz-date": amzDate}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		signed["content-type"] = ct
	}
	if token != "" {
		signed["x-amz-security-token"] = token
	}
	names := make([]string, 0, len(signed))
	for k := range signed {
		names = append(names, k)
	}
	sort.Strings(names)

	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + strings.TrimSpace(signed[k]) + "\n")
	}
	signedHeaders := strings.Join(names, ";")

	// The query string must be sorted by name (url.Values.Encode does that).
	query := ""
	if req.URL.RawQuery != "" {
		query = req.URL.Query().Encode()
	}
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}

	payload := sha256.Sum256(body)
	canonical := strings.Join([]string{
		req.Method, path, query, canonHeaders.String(), signedHeaders, hex.EncodeToString(payload[:]),
	}, "\n")

	scope := strings.Join([]string{day, region, service, "aws4_request"}, "/")
	ch := sha256.Sum256([]byte(canonical))
	toSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, hex.EncodeToString(ch[:])}, "\n")

	key := hmacSHA256([]byte("AWS4"+secret), day)
	key = hmacSHA256(key, region)
	key = hmacSHA256(key, service)
	key = hmacSHA256(key, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(key, toSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", accessKey, scope, signedHeaders, sig))
}

func hmacSHA256(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}
