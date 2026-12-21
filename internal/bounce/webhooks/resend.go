package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

// Tag names set by the REST API (Resend) messenger on outgoing e-mails.
// Duplicated here (instead of importing the messenger) to keep packages
// independent. Resend echoes tags back in its webhook events.
const (
	resendTagCampaign   = "listmonk_campaign"
	resendTagSubscriber = "listmonk_subscriber"

	// Max allowed difference between the webhook timestamp and now.
	resendTolerance = 5 * time.Minute
)

type resendNotif struct {
	Type      string `json:"type"`
	CreatedAt string `json:"created_at"`
	Data      struct {
		CreatedAt string          `json:"created_at"`
		EmailID   string          `json:"email_id"`
		To        []string        `json:"to"`
		Tags      json.RawMessage `json:"tags"`
		Bounce    struct {
			Type    string `json:"type"`
			SubType string `json:"subType"`
			Message string `json:"message"`
		} `json:"bounce"`
	} `json:"data"`
}

// Resend handles bounce and complaint webhooks from Resend, which are
// signed using Svix.
type Resend struct {
	secret []byte
}

// NewResend returns a Resend webhook handler. The secret is the signing
// secret ("whsec_...") shown for the webhook in the Resend dashboard.
func NewResend(secret string) (*Resend, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, errors.New("webhook signing secret is not configured")
	}

	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || len(key) == 0 {
		return nil, errors.New("invalid webhook signing secret: expected the whsec_... value from Resend")
	}

	return &Resend{secret: key}, nil
}

// ProcessBounce verifies the Svix signature (svix-id, svix-timestamp and
// svix-signature headers) and returns the bounces in the notification.
func (r *Resend) ProcessBounce(id, timestamp, sigs string, body []byte) ([]models.Bounce, error) {
	if id == "" || timestamp == "" || sigs == "" {
		return nil, errors.New("missing svix signature headers")
	}

	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return nil, errors.New("invalid signature timestamp")
	}
	if math.Abs(float64(time.Now().Unix()-ts)) > resendTolerance.Seconds() {
		return nil, errors.New("signature timestamp expired")
	}

	// Signed content: "{svix-id}.{svix-timestamp}.{body}", HMAC-SHA256, base64.
	mac := hmac.New(sha256.New, r.secret)
	mac.Write([]byte(id + "." + timestamp + "."))
	mac.Write(body)
	want := mac.Sum(nil)

	// The header has one or more space separated "v1,{base64}" signatures.
	ok := false
	for _, s := range strings.Fields(sigs) {
		ver, sig, found := strings.Cut(s, ",")
		if !found || ver != "v1" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(sig)
		if err == nil && hmac.Equal(want, b) {
			ok = true
		}
	}
	if !ok {
		return nil, errors.New("invalid signature")
	}

	var n resendNotif
	if err := json.Unmarshal(body, &n); err != nil {
		return nil, fmt.Errorf("error unmarshalling Resend notification: %v", err)
	}

	var typ string
	switch n.Type {
	case "email.bounced":
		// Permanent bounces are hard. Transient and Undetermined are soft.
		typ = models.BounceTypeSoft
		if strings.EqualFold(n.Data.Bounce.Type, "Permanent") {
			typ = models.BounceTypeHard
		}
	case "email.complained":
		typ = models.BounceTypeComplaint
	default:
		// Ignore everything else (delivered, opened, etc.).
		return nil, nil
	}

	tags := resendTags(n.Data.Tags)

	t, err := time.Parse(time.RFC3339, n.Data.CreatedAt)
	if err != nil {
		if t, err = time.Parse(time.RFC3339, n.CreatedAt); err != nil {
			t = time.Now()
		}
	}

	var out []models.Bounce
	for _, to := range n.Data.To {
		to = strings.ToLower(strings.TrimSpace(to))
		if to == "" {
			continue
		}
		out = append(out, models.Bounce{
			Email:          to,
			CampaignUUID:   tags[resendTagCampaign],
			SubscriberUUID: tags[resendTagSubscriber],
			Type:           typ,
			Source:         "resend",
			Meta:           json.RawMessage(body),
			CreatedAt:      t,
		})
	}

	return out, nil
}

// resendTags reads the tags of a webhook event, which may be a
// {"name":"value"} object or a list of {"name":..,"value":..}.
func resendTags(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 {
		return out
	}

	var m map[string]string
	if err := json.Unmarshal(raw, &m); err == nil {
		return m
	}

	var l []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &l); err == nil {
		for _, t := range l {
			out[t.Name] = t.Value
		}
	}
	return out
}
