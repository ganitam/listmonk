package restapi

import (
	"net/mail"

	"github.com/knadh/listmonk/models"
)

// splitHeaders separates a message's headers into the ones that have
// dedicated fields in most APIs (Cc, Bcc, Reply-To) and the remaining custom
// headers, dropping headers that providers manage themselves.
func splitHeaders(m models.Message) (cc, bcc, replyTo []string, custom map[string]string) {
	for k, v := range m.Headers {
		if len(v) == 0 {
			continue
		}
		key := textprotoCanonical(k)

		switch key {
		case hdrCc:
			cc = append(cc, splitAddrs(v...)...)
			continue
		case hdrBcc:
			bcc = append(bcc, splitAddrs(v...)...)
			continue
		case hdrReplyTo:
			replyTo = append(replyTo, splitAddrs(v...)...)
			continue
		}

		if _, skip := skipHeaders[key]; skip {
			continue
		}
		if custom == nil {
			custom = make(map[string]string)
		}
		custom[k] = v[0]
	}
	return
}

// parseAddr parses "Name <a@b.c>" or "a@b.c".
func parseAddr(s string) (*mail.Address, error) {
	return mail.ParseAddress(s)
}
