package forkmigrations

import "github.com/jmoiron/sqlx"

// f0018CampaignBroadcasts adds the state of campaigns delivered as one
// provider broadcast (Resend Broadcasts) instead of one e-mail per
// subscriber. One row per campaign; it records how far the delivery got so
// that a restart resumes instead of repeating a step, and so that a
// broadcast is never sent twice.
func f0018CampaignBroadcasts(tx *sqlx.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS campaign_broadcasts (
    campaign_id    INTEGER PRIMARY KEY REFERENCES campaigns(id) ON DELETE CASCADE ON UPDATE CASCADE,
    messenger      TEXT NOT NULL,
    segment_id     TEXT NOT NULL DEFAULT '',
    broadcast_id   TEXT NOT NULL DEFAULT '',
    -- new, syncing, ready, sending, sent
    state          TEXT NOT NULL DEFAULT 'new',
    synced_through INTEGER NOT NULL DEFAULT 0,
    contacts       INTEGER NOT NULL DEFAULT 0,
    last_error     TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);
`)
	return err
}
