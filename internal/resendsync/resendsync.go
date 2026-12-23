// Package resendsync imports Resend unsubscribes into listmonk.
package resendsync

import (
	"strings"

	"github.com/knadh/listmonk/models"
)

// Source lists the contacts that are unsubscribed at the provider.
type Source interface {
	ListUnsubscribed() ([]string, error)
}

// Store is the part of core the sync needs.
type Store interface {
	GetSubscribersByEmail(emails []string) (models.Subscribers, error)
	GetSubscriberLists(subID int, uuid string, listIDs []int, listUUIDs []string, subStatus string, listType string) ([]models.List, error)
	UnsubscribeLists(subIDs, listIDs []int, listUUIDs []string) error
}

// Sync returns the number of subscribers it unsubscribed.
// It is idempotent: subscribers who are already unsubscribed from every list
// are left alone.
func Sync(src Source, st Store) (int, error) {
	emails, err := src.ListUnsubscribed()
	if err != nil {
		return 0, err
	}

	const chunk = 500
	done := 0
	for i := 0; i < len(emails); i += chunk {
		end := min(i+chunk, len(emails))
		batch := make([]string, 0, end-i)
		for _, e := range emails[i:end] {
			batch = append(batch, strings.ToLower(strings.TrimSpace(e)))
		}

		subs, err := st.GetSubscribersByEmail(batch)
		if err != nil {
			return done, err
		}
		for _, s := range subs {
			if s.Status == models.SubscriberStatusBlockListed {
				continue
			}

			// Only the subscriptions that are still active.
			var ids []int
			for _, status := range []string{models.SubscriptionStatusUnconfirmed, models.SubscriptionStatusConfirmed} {
				lists, err := st.GetSubscriberLists(s.ID, "", nil, nil, status, "")
				if err != nil {
					return done, err
				}
				for _, l := range lists {
					ids = append(ids, l.ID)
				}
			}
			if len(ids) == 0 {
				continue
			}
			if err := st.UnsubscribeLists([]int{s.ID}, ids, nil); err != nil {
				return done, err
			}
			done++
		}
	}
	return done, nil
}
