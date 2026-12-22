# listmonk (ganitam fork)

A self-hosted newsletter and mailing list manager that combines three things. Read only the part you need:

| Part | Source | What you get | Read |
|:--|:--|:--|:--|
| Base | [knadh/listmonk](https://github.com/knadh/listmonk) | Lists, subscribers, campaigns, templates, bounces, SMTP sending, public pages | [Listmonk.md](Listmonk.md) |
| Brands and automation | [hyvetech/listmonk](https://github.com/hyvetech/listmonk) | Several brands in one install, tags, sequences, rules, dashboard, reports | [Hyve.md](Hyve.md) |
| **REST API sending** | added in this fork | Send through HTTP APIs: Resend (with broadcasts, bounce webhook, unsubscribe sync), useSend, Plunk, Postal, Reloop, Freesend, FreeResend, Oracle OCI, Amazon SES | this page |

SMTP still works as before, and for each REST API sender you choose per campaign how it is delivered, so nothing is locked in.

## REST API sending

Open *Settings -> REST API Send* and add one or more senders. Each sender has a name, a provider, an API key and optional settings (URL, connections, timeout, retries, rate limit, batch size). The sender then appears by its name in the campaign's *Messenger* list, next to `email` (SMTP). It also works for sequence e-mails, transactional messages and test sends.

Every provider is a separate entry in a list (like SMTP servers), with one-click buttons to add each provider.

| Provider | Batching | Notes |
|:--|:--|:--|
| [Resend](https://resend.com) | up to 100 per request | The most complete: bounce and complaint webhook, broadcasts, unsubscribe sync. |
| useSend | up to 100 | Needs the base URL for self-hosted installs. |
| Plunk | no | HTML body only, no cc/bcc. |
| Postal | no | Self-hosted: the URL is required. Errors come back as HTTP 200 and are detected. |
| Reloop | no | |
| Freesend, FreeResend | no | Self-hosted: the URL is required. FreeResend takes plain addresses only and no custom headers. |
| Oracle OCI Email Delivery | no | Signs requests with your API key. Built from the documentation and unit tests only. |
| Amazon SES (v2 API) | no | **Not tested against AWS.** Signed with SigV4 (checked against AWS's published example); sent as raw MIME. Bounces: use the existing SES webhook. |

Not supported: **Notifuse**. Its API can only trigger a pre-defined notification, not send a message that listmonk has already rendered. See [messengers](docs/docs/content/messengers.md).

What every REST API sender does:

- **Retries** on network errors, rate limiting (honouring `Retry-After`) and server errors, with one idempotency key per message so a retry cannot send twice.
- **Rate limit** per second and a maximum number of connections.
- **Batching** where the provider supports it: messages are grouped (default linger 250 ms), a single message uses the normal endpoint, and a rejected batch falls back to individual sends so one bad address doesn't block the others.
- **Validation when you save**: a wrong setting is refused with a message instead of stopping listmonk from starting.
- **Settings migration**: a sender saved by an earlier build of this fork under the old *Resend* tab is converted automatically.

### Resend in detail

| Resend feature | What this fork does |
|:--|:--|
| Emails and batch API | The *REST API Send* sender (`resend`). |
| **Broadcasts** | Choose per campaign: `resend` (one e-mail per subscriber, fully personalised) or `resend#broadcast` (see below). |
| Contacts and segments | Subscribers and lists stay in listmonk. Contacts are copied to a Resend segment only for campaigns sent as broadcasts. |
| Automations | Use listmonk's sequences and rules; they send through Resend. |
| Templates | listmonk templates, rendered before sending. |
| **Webhooks** | `email.bounced` and `email.complained` are recorded as bounces and complaints at `/webhooks/service/resend`, with Svix signature checking. Set the secret in *Settings -> Bounces -> Resend*. |
| **Unsubscribes** | A daily job pulls Resend's unsubscribed contacts and unsubscribes them in listmonk (opt-in, read only). |
| Logs | Per-message results appear in listmonk's log and campaign error counts. |

**Sending a campaign as a Resend broadcast.** Pick `resend#broadcast` as the campaign's messenger. listmonk creates a Resend segment, adds the subscribers as contacts, creates a broadcast and sends it. Progress is saved in the database, so a restart or pause resumes, and a broadcast is never sent twice (if the result of the send is unknown, the campaign pauses and checks Resend's status on resume). Differences from normal sending: one message for everybody (only first name, last name and the unsubscribe link are personalised), no attachments, anonymous tracking.

**Daily unsubscribe sync.** On a Resend sender, set *Daily sync of Resend unsubscribes* to *On*. Every 24 hours listmonk reads Resend's contacts and unsubscribes the matching listmonk subscribers from all their lists. It never writes to Resend.

Full details, limits and the settings: [messengers](docs/docs/content/messengers.md) and [bounces](docs/docs/content/bounces.md).

## Install and upgrade

The Docker image is published to **your** Docker Hub as `<your-username>/listmonk` (one-time setup: [custom ARM64 image](docs/docs/content/custom-arm64-image.md)). It is built for ARM64. Stock listmonk's images and the upstream instructions at [listmonk.app](https://listmonk.app/docs/installation) do not contain this fork's features.

### New install (Docker)

Use upstream's [docker-compose.yml](docker-compose.yml) with the app's `image:` set to `<your-username>/listmonk:latest` (or a pinned `sha-...` tag). Start it, then open `http://localhost:9000` and create the admin user. The first start installs the database; later starts run the upgrade. A default brand is created from the site's root URL, logo and From address.

### Upgrading an existing listmonk install

Upgrading from stock listmonk (v7 or older) keeps subscribers, lists, campaigns, templates, tracking data and users. It creates the default brand from your current settings, assigns every list to it and makes every template shared. **There is no supported way back to stock listmonk**, so back up first:

1. `docker compose exec -T db pg_dump -Fc -U listmonk listmonk > listmonk-before.dump`
2. Change the app's image to `<your-username>/listmonk:<tag>`.
3. `docker compose pull app && docker compose up -d`, then check `docker compose logs app` for the migrations.

With the binary: back up, stop, run `./listmonk --upgrade --yes`, start. Running the upgrade twice is harmless. Restoring means switching the image back and restoring the dump into a fresh database.

### After installing or upgrading

- **Brands and admin URL:** see [Hyve.md](Hyve.md#setup-after-installing-or-upgrading).
- **REST API Send** (*Settings -> REST API Send*): add a sender, verify the sending domain at the provider, save, and choose the sender on a campaign. Settings that need a restart tell you so.

### Building it yourself

Docker image: `docker build -f docker/Dockerfile.release --build-arg LISTMONK_VERSION=v7.0.0-beta.3 --build-arg LAST_COMMIT=$(git rev-parse --short HEAD) -t listmonk-fork .` Single binary (needs Go and [Bun](https://bun.sh)): `touch static/admin/assets/static/icons.svg && make dist`, then `./listmonk --new-config`, edit `config.toml`, `./listmonk --install`, `./listmonk`.

## Testing a build safely

[`deploy/resend-test`](deploy/resend-test/README.md) starts a throwaway listmonk with its own database from a `sha-` image, sends a test e-mail through Resend and checks the result through the Resend API. Your real listmonk is not touched. It needs a Resend API key and a server that can reach `api.resend.com` (on an IPv6-only server with restricted outbound access, see the Cloudflare WARP option in that folder).

## Status

Confirmed with the real service: basic Resend sending (and the test stack below). **Written from documentation and unit tests, not yet run live:** Resend batches, broadcasts, the bounce webhook and the unsubscribe sync, and every other provider (Amazon SES included). Send a small test with each before relying on it.

## Known limitations

- Broadcast campaigns send one message to everybody, have no attachments and use anonymous tracking. Unsubscribing in listmonk is not copied to Resend (only the other direction is).
- Bounce webhooks exist only for Resend.
- Notifuse is not supported.
- Limits inherited from hyvetech's work: see [Hyve.md](Hyve.md#limitations-from-hyvetech).

## Further reading

- [docs/docs/content/messengers.md](docs/docs/content/messengers.md) and [bounces.md](docs/docs/content/bounces.md): providers, batching, broadcasts, unsubscribe sync, the Resend webhook.
- [Listmonk.md](Listmonk.md), [Hyve.md](Hyve.md), [FORK_CHANGES.md](FORK_CHANGES.md) (every edit to an upstream file).
- [AGENTS.md](AGENTS.md): how this fork was built with an AI agent: rules, decisions, verification status and open items.

## License

AGPLv3, like listmonk. If you run a modified version as a service, its users are entitled to its source.
