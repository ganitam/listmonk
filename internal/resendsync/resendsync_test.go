package resendsync

import (
	"errors"
	"testing"

	"github.com/knadh/listmonk/models"
)

type src struct {
	emails []string
	err    error
}

func (s src) ListUnsubscribed() ([]string, error) { return s.emails, s.err }

type store struct {
	subs     map[string]models.Subscriber
	active   map[int][]int // sub -> list IDs with unconfirmed/confirmed subs
	unsubbed map[int][]int
}

func (s *store) GetSubscribersByEmail(emails []string) (models.Subscribers, error) {
	var out models.Subscribers
	for _, e := range emails {
		if x, ok := s.subs[e]; ok {
			out = append(out, x)
		}
	}
	return out, nil
}

func (s *store) GetSubscriberLists(id int, _ string, _ []int, _ []string, status, _ string) ([]models.List, error) {
	var out []models.List
	if status == models.SubscriptionStatusConfirmed {
		for _, l := range s.active[id] {
			out = append(out, models.List{Base: models.Base{ID: l}})
		}
	}
	return out, nil
}

func (s *store) UnsubscribeLists(subs, lists []int, _ []string) error {
	s.unsubbed[subs[0]] = lists
	delete(s.active, subs[0])
	return nil
}

func newStore() *store {
	return &store{
		subs: map[string]models.Subscriber{
			"a@x.com": {Base: models.Base{ID: 1}, Email: "a@x.com"},
			"b@x.com": {Base: models.Base{ID: 2}, Email: "b@x.com"},
			"c@x.com": {Base: models.Base{ID: 3}, Email: "c@x.com", Status: models.SubscriberStatusBlockListed},
		},
		active:   map[int][]int{1: {10, 11}, 3: {10}},
		unsubbed: map[int][]int{},
	}
}

func TestSync(t *testing.T) {
	st := newStore()
	n, err := Sync(src{emails: []string{"A@x.com ", "b@x.com", "c@x.com", "nobody@x.com"}}, st)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if got := st.unsubbed[1]; len(got) != 2 {
		t.Fatalf("unsubbed %v", st.unsubbed)
	}
	if _, ok := st.unsubbed[2]; ok {
		t.Fatal("subscriber without active subscriptions touched")
	}
	if _, ok := st.unsubbed[3]; ok {
		t.Fatal("blocklisted subscriber touched")
	}

	// Idempotent.
	if n, err := Sync(src{emails: []string{"a@x.com"}}, st); err != nil || n != 0 {
		t.Fatalf("second run n=%d err=%v", n, err)
	}
}

func TestSyncSourceError(t *testing.T) {
	if _, err := Sync(src{err: errors.New("boom")}, newStore()); err == nil {
		t.Fatal("expected error")
	}
}
