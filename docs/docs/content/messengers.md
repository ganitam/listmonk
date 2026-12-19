# Messengers

## Resend (built-in e-mail over HTTP)

listmonk can send e-mails through the [Resend](https://resend.com) HTTP API instead of SMTP. Add one or more senders under *Settings -> Resend*, then pick the sender by name on a campaign, or in the `messenger` field of a [transactional](apis/transactional.md) request. It appears in the campaign messenger list alongside `email` and any custom messengers.

| Field | Description |
|:------|:------------|
| Name | Unique name (alphanumeric / dash) used to select the sender. It must not collide with the name of any other messenger. |
| API key | Resend API key. It is stored in the database and never shown again; leave the field untouched to keep the saved key. |
| URL | Optional API base URL. Defaults to `https://api.resend.com`. |
| Rate limit | Max API requests per second. Resend accounts default to 2 requests/sec, so the default here is 2. `0` disables the limiter. |
| Retries | Number of times a failed send is retried (0-10). Rate limiting (HTTP 429), transient server errors (5xx) and network errors are retried with backoff, honouring `Retry-After`. Permanent errors such as an unverified domain are not retried. |
| Max connections, timeout | HTTP connection limit and per-request timeout. |

Things to know:

- The domain of every From address must be [verified in Resend](https://resend.com/docs/dashboard/domains/introduction).
- Each message is one API request. Every send carries an idempotency key that is reused across retries, so a retry after a lost response does not deliver the message twice.
- `List-Unsubscribe`, `List-Unsubscribe-Post`, the `X-Listmonk-*` headers and any custom campaign headers are passed through. `Cc`, `Bcc` and `Reply-To` headers are sent using Resend's dedicated fields. `Return-Path` and `Message-Id` headers cannot be set, as Resend manages them.
- Attachments and inline (CID) images are supported. Resend limits the total message size, see its documentation.
- Bounces are not received through this sender. Use the [bounce webhook or mailbox](bounces.md) options to track bounces.
- Changing these settings restarts the app, like any other settings change.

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
