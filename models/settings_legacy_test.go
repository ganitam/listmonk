package models

import "testing"

func TestMigrateLegacyResend(t *testing.T) {
	s := Settings{Resend: []RESTAPISender{{UUID: "u1", Name: "a", APIKey: "k", Enabled: true}}}
	s.MigrateLegacyResend()
	if len(s.RESTAPI) != 1 || s.RESTAPI[0].Provider != "resend" || s.RESTAPI[0].UUID != "u1" || s.RESTAPI[0].APIKey != "k" {
		t.Fatalf("not converted: %+v", s.RESTAPI)
	}
	if len(s.Resend) != 0 {
		t.Fatal("legacy list must be emptied")
	}

	// Existing rest_api senders win; the legacy ones are dropped.
	s = Settings{
		RESTAPI: []RESTAPISender{{Name: "new", Provider: "resend"}},
		Resend:  []RESTAPISender{{Name: "old"}},
	}
	s.MigrateLegacyResend()
	if len(s.RESTAPI) != 1 || s.RESTAPI[0].Name != "new" || len(s.Resend) != 0 {
		t.Fatalf("%+v", s)
	}
}
