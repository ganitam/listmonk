package main

import (
	"time"

	"github.com/knadh/listmonk/internal/core"
	"github.com/knadh/listmonk/internal/manager"
	"github.com/knadh/listmonk/internal/messenger/restapi"
	"github.com/knadh/listmonk/internal/resendsync"
)

const (
	resendSyncFirstRun = 3 * time.Minute
	resendSyncInterval = 24 * time.Hour
)

// initResendUnsubSync starts a daily job for every Resend sender that has
// "sync unsubscribes" on. It pulls the contacts unsubscribed in Resend (via
// its unsubscribe link) and unsubscribes the matching listmonk subscribers
// from all their lists. It only reads from Resend.
func initResendUnsubSync(co *core.Core, msgrs []manager.Messenger) {
	if ko.Bool("passive") {
		return
	}

	for _, m := range msgrs {
		r, ok := m.(*restapi.Messenger)
		if !ok || r.Extra(restapi.ExtraSyncUnsubscribes) != "true" {
			continue
		}
		bc, ok := r.Broadcast()
		if !ok {
			continue
		}

		name := r.Name()
		lo.Printf("daily Resend unsubscribe sync enabled for sender %s", name)
		go func() {
			time.Sleep(resendSyncFirstRun)
			for {
				n, err := resendsync.Sync(bc, co)
				if err != nil {
					lo.Printf("resend unsubscribe sync (%s): %v", name, err)
				} else {
					lo.Printf("resend unsubscribe sync (%s): unsubscribed %d subscriber(s)", name, n)
				}
				time.Sleep(resendSyncInterval)
			}
		}()
	}
}
