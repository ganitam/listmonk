# Messengers

## REST API Send (built-in e-mail over HTTP)

listmonk can send e-mails through the HTTP API of a transactional e-mail service instead of SMTP. Add one or more senders under *Settings -> REST API Send*, choose the provider, then pick the sender by name on a campaign, or in the `messenger` field of a [transactional](apis/transactional.md) request. It appears in the campaign messenger list alongside `email` and any custom messengers.

Supported providers: Resend, useSend, Plunk, Postal, Reloop, Freesend, FreeResend, Oracle Cloud (OCI) Email Delivery. Each sender is its own entry in the list (like SMTP servers), so any number of senders of any provider can be added; use the "+ provider" buttons to add one.

| Field | Description |
|:------|:------------|
| Provider | The e-mail service. |
| Name | Unique name (alphanumeric / dash) used to select the sender. It must not collide with the name of any other messenger. |
| API key | The provider's API key. It is stored in the database and never shown again; leave the field untouched to keep the saved key. |
| URL | Optional API base URL. Defaults to the provider's public API. |
| Rate limit | Max API requests per second (Resend accounts default to 2). `0` disables the limiter. |
| Retries | Number of times a failed send is retried (0-10). Rate limiting (HTTP 429), transient server errors (5xx) and network errors are retried with backoff, honouring `Retry-After`. Permanent errors such as an unverified domain are not retried. |
| Batch size | Messages per API request for providers with a batch endpoint (Resend: up to 100). `0` disables batching. |
| Max connections, timeout | HTTP connection limit and per-request timeout. |

Things to know:

- Every send carries an idempotency key (where the provider supports one) that is reused across retries, so a retry after a lost response does not deliver the message twice.
- `List-Unsubscribe`, `List-Unsubscribe-Post`, the `X-Listmonk-*` headers and any custom campaign headers are passed through. `Cc`, `Bcc` and `Reply-To` headers use the provider's dedicated fields. Headers the provider manages itself (`Return-Path`, `Message-Id`) cannot be set.
- Attachments and inline (CID) images are supported where the provider supports them.
- Changing these settings restarts the app, like any other settings change.

### Batching

With a batch size above 1, messages are grouped into one API request. A message waits at most about 250 ms for its batch to fill. Each message still gets its own result, so campaign error counts stay accurate. Batches only fill as fast as messages are sent in parallel, so set *Settings -> Performance -> Concurrency* to at least the batch size. Messages with attachments are sent individually. If a provider rejects a batch as invalid, the messages are re-sent one by one, so a single bad message does not fail the rest. A batch that fails with a temporary error is retried as a whole.

At Resend's default 2 requests/sec limit, batches of 100 allow around 200 e-mails/sec instead of 2.

### useSend

[useSend](https://usesend.com) (open source, also self-hostable). Use an API key from its Developer Settings. For a self-hosted instance set the URL to `https://<your-host>/api`. Batches of up to 100 are supported, and retries reuse an idempotency key. The From domain must be verified in useSend. There is no listmonk bounce webhook for useSend yet.

### Plunk

[Plunk](https://www.useplunk.com) (open source, also self-hostable). Use a **secret** key (`sk_...`); public keys are rejected. Plunk's API has no Cc/Bcc (such messages are refused), takes an HTML body only (plain text campaigns are wrapped in HTML), and has no batch endpoint. Each send creates or updates a contact in Plunk. Retries reuse an idempotency key. Set the URL if you self-host.

### Postal

[Postal](https://docs.postalserver.io) is self-hosted, so the **URL is required** (eg: `https://postal.example.com`). The API key is a server API credential of type API. The From address must belong to a domain verified on that server. Postal reports errors in a 200 response; listmonk treats them as failed sends. The campaign UUID is sent as Postal's message tag. To process bounces, configure Postal to deliver them, see its webhook docs (there is no listmonk webhook handler for Postal yet).

### Reloop

[Reloop](https://reloop.sh): use an API key (`rl_...`), sent in the `x-api-key` header. Headers, tags (campaign and subscriber UUIDs), attachments and idempotent retries are supported. There is no batch endpoint used.

### Freesend and FreeResend (self-hosted)

Two small open source HTTP APIs that you host yourself, so the **URL is required**: [Freesend](https://github.com/mokshablr/Freesend) (in front of your own SMTP server; endpoint `/api/send-email`) and [FreeResend](https://github.com/eibrahim/freeresend) (in front of AWS SES; endpoint `/api/emails`). Their APIs have limits that listmonk can't work around:

- Neither accepts custom headers, so the `List-Unsubscribe` headers (one-click unsubscribe) are not sent. Prefer SMTP or another provider for large campaigns to the public.
- FreeResend only accepts bare e-mail addresses, so the display name of the From address is dropped.
- Neither has a batch endpoint or idempotency keys, so a retry after a lost response can very rarely deliver a message twice.

### Oracle Cloud (OCI) Email Delivery

Uses the [HTTPS submission API](https://docs.oracle.com/en-us/iaas/Content/Email/Concepts/email-submission-using-https.htm) (`SubmitEmail`, and `SubmitRawEmail` for messages with attachments). Requests are signed with an IAM user's [API signing key](https://docs.oracle.com/en-us/iaas/Content/General/Concepts/credentials.htm).

- Fill in the region, tenancy OCID, user OCID, the key's fingerprint, the compartment OCID that holds your Approved Senders, and paste the private key (PEM, without a passphrase) as the API key. The key is stored in the database and never shown again.
- The From address of every message must be an Approved Sender in that compartment, and the user needs a policy allowing it to submit e-mail in the compartment (see the Email Delivery docs).
- The URL defaults to `https://cell0.submit.email.<region>.oci.oraclecloud.com`. If the *Public Endpoint* on the Email Delivery > Configuration page of the console differs, enter that as the URL.
- OCI has no batch endpoint, so *Batch size* doesn't apply. Check your account's sending rate limit and set *Rate limit* accordingly (0 = unlimited).
- Attachments and inline images are sent as a MIME message. OCI sets the bounce address and handles bounces and complaints itself (suppression list), so there is no listmonk bounce webhook for OCI.

### Amazon SES (REST API)

**Not tested against AWS.** Built from AWS's documentation; the request signing is verified against AWS's published Signature Version 4 example, and the rest by unit tests. Send a small test before relying on it. (SMTP to SES works as before under *Settings -> SMTP* and is not affected.)

- Sends through the SES v2 `SendEmail` API (`POST https://email.<region>.amazonaws.com/v2/email/outbound-emails`), signed with AWS Signature Version 4.
- Settings: *Region* (for example `eu-west-1`), *Access key ID* and, in the API key field, the *Secret access key*. *Session token* is only for temporary credentials. The IAM user needs `ses:SendEmail` (and `ses:SendRawEmail` for older policies). Use a restricted IAM user, never root keys.
- The From address or its domain must be verified in SES in that region, and an account still in the SES sandbox can only send to verified addresses.
- Every message is sent as raw MIME, so attachments, cc/bcc and custom headers work. No batching (SES has no batch endpoint for this API).
- SES has no idempotency key: if a response is lost and listmonk retries, a message can, rarely, be delivered twice.
- No bounce webhook here. SES reports bounces through SNS; the existing SES webhook under *Settings -> Bounces* handles that.

### Resend

- The domain of every From address must be [verified in Resend](https://resend.com/docs/dashboard/domains/introduction).
- Each message is tagged with its campaign and subscriber UUIDs (`listmonk_campaign`, `listmonk_subscriber`) so that bounce webhooks can be attributed.
- To record bounces and spam complaints, add a webhook in the Resend dashboard pointing to `https://listmonk.yoursite.com/webhooks/service/resend` for the `email.bounced` and `email.complained` events. Paste its signing secret (`whsec_...`) in *Settings -> Bounces -> Resend*. See [bounces](bounces.md).

#### Sending a campaign as a Resend broadcast

Every Resend sender also appears in the campaign's messenger list as `<name>#broadcast` (for example `resend#broadcast`). Choosing it sends that campaign as **one Resend broadcast** instead of one API call per subscriber, which helps with Resend plans that limit emails per day or have many broadcasts but few contacts. The normal option (`resend`) is unchanged, and you choose per campaign, so nothing locks you in.

What happens when the campaign starts:

1. A Resend segment is created for the campaign and the subscribers of its lists are added to it as contacts (existing contacts are only added to the segment; nothing is overwritten). This is rate limited to the sender's rate limit setting (Resend allows 2 requests/s by default, so 1000 subscribers take about 8 minutes).
2. A draft broadcast is created with the campaign's subject, From and body, then sent. The campaign finishes when Resend accepts the send.

Progress is stored in the database (`campaign_broadcasts`), so a restart or a pause continues where it stopped, and a broadcast is never sent twice. If the result of the send request is unknown (for example a timeout), the campaign is paused with an error; on resume listmonk asks Resend for the broadcast's status and only sends again if it is still a draft.

Differences from normal sending:

- One message for everyone. The first name, last name and the unsubscribe link are filled in by Resend (`{{ .Subscriber.FirstName }}` and `{{ UnsubscribeURL }}` work; other subscriber attributes do not).
- No attachments or inline images. `{{ ManageURL }}`, `{{ MessageURL }}` and `{{ OptinURL }}` links don't work.
- Link and open tracking is anonymous, as with *individual tracking* turned off.
- A recipient who unsubscribes with Resend's link is unsubscribed in Resend only. Turn on the daily unsubscribe sync (below) to bring that back into listmonk.
- Subscribers added or blocklisted after the audience was built are not reflected.
- Bounces are recorded by e-mail address, as broadcast e-mails carry no listmonk tags.
- Check your Resend plan's contact and broadcast limits.

#### Daily sync of Resend unsubscribes

On a Resend sender, set *Daily sync of Resend unsubscribes* to *On* (*Settings -> REST API Send*, then restart when asked). Three minutes after start and then every 24 hours, listmonk reads Resend's contacts (read only, `GET /contacts`, 100 per page) and, for every contact that is unsubscribed there, unsubscribes the listmonk subscriber with the same e-mail address from all their lists. Blocklisted subscribers and e-mails listmonk doesn't know are skipped, and running it again changes nothing. The log shows `resend unsubscribe sync (<name>): unsubscribed N subscriber(s)`.

It is one way (Resend to listmonk). Unsubscribing in listmonk is not pushed to Resend, which is fine because a broadcast only goes to the campaign's own audience. The Resend API key needs full access to read contacts, and the sync covers every contact in the Resend account, not only those from listmonk.

### Not supported: Notifuse

[Notifuse](https://github.com/Notifuse/notifuse) was evaluated and has no sender here. Its transactional API only triggers a pre-defined notification (by ID, with data for its template) to a contact, and the sender comes from the integration. It can't send a message with listmonk's own subject and rendered body, so it doesn't fit a sender that delivers what listmonk has already rendered.

## Custom HTTP messengers

listmonk supports multiple custom messaging backends in addition to the default SMTP e-mail backend, enabling not just e-mail campaigns, but arbitrary message campaigns such as SMS, FCM notifications etc.

A *Messenger* is a web service that accepts a campaign message pushed to it as a JSON request, which the service can in turn broadcast as SMS, FCM etc. Messengers are registered in the *Settings -> Messengers* UI, and can be selected on individual campaigns.

Messengers support optional BasicAuth authentication. `Plain text` format for campaign content is ideal for messengers such as SMS and FCM.

When a campaign starts, listmonk POSTs messages in the following format to the selected messenger's endpoint. The endpoint should return a `200 OK` response in case of a successful request.

The address required to broadcast the message, for instance, a phone number or an FCM ID, is expected to be stored and relayed as [subscriber attributes](concepts.md#attributes). 

```json
{
	"subject": "Welcome to listmonk",
	"body": "The message body",
	"content_type": "plain",
	"recipients": [{
		"uuid": "e44b4135-1e1d-40c5-8a30-0f9a886c2884",
		"email": "anon@example.com",
		"name": "Anon Doe",
		"attribs": {
			"phone": "123123123",
			"fcm_id": "2e7e4b512e7e4b512e7e4b51",
			"city": "Bengaluru"
		},
		"status": "enabled"
	}],
	"campaign": {
		"uuid": "2e7e4b51-f31b-418a-a120-e41800cb689f",
		"name": "Test campaign",
		"tags": ["test-campaign"]
	}
}
```

## Messenger implementations

Following is a list of HTTP messenger servers that connect to various backends.

| Name                                                                                 | Backend          |
|:-------------------------------------------------------------------------------------|:-----------------|
| [listmonk-messenger](https://github.com/joeirimpan/listmonk-messenger)               | AWS Pinpoint SMS |
| [listmonk-verimor-gateway](https://github.com/antandros/listmonk-verimor-gateway)    | Verimor          |
| [listmonk-mailersend](https://github.com/tkawczynski/listmonk-mailersend)            | Mailersend       |
| [listmonk-novu-messenger](https://github.com/Codepowercode/listmonk-novu-messenger)  | Novu             |
| [listmonk-push-messenger](https://github.com/shyamkrishna21/listmonk-push-messenger) | Google FCM       |
| [listmonk-resend](https://github.com/derekantrican/listmonk-resend)                  | Resend           |
