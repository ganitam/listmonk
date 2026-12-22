# listmonk (ganitam fork): brands, automations and REST API sending

This is [ganitam/listmonk](https://github.com/ganitam/listmonk), a self-hosted newsletter and mailing list manager. It combines **three things**:

| Part | From | What you get |
|:--|:--|:--|
| **The base** | [knadh/listmonk](https://github.com/knadh/listmonk) (upstream, v7.0.0-beta.3 line) | Lists, subscribers, campaigns, templates, bounces, media, users and roles, the public subscription pages, SMTP sending. |
| **Brands and automation** | [hyvetech/listmonk](https://github.com/hyvetech/listmonk) (the `brands` branch, built on the same upstream version) | Several brands in one install, subscriber tags, sequences (autoresponders), rules and conditions, a new dashboard, an automations overview, reports and a collapsible sidebar. |
| **REST API sending** | Added in this fork | Send e-mail through HTTP APIs instead of SMTP: Resend, useSend, Plunk, Postal, Reloop, Freesend, FreeResend and Oracle OCI Email. Resend campaigns can also go out as one Resend broadcast, and Resend bounces, complaints and unsubscribes come back into listmonk. |

Nothing is locked in. SMTP still works exactly as before, and for every REST API sender you choose per campaign how it is delivered.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/sequence-builder.png"><img src="docs/screenshots/sequence-builder.png" alt="Sequence builder"></picture>

## Contents

1. [What changed, by source](#what-changed-by-source)
2. [REST API sending (this fork's addition)](#rest-api-sending)
3. [Brands, tags, sequences, rules, dashboard (from hyvetech)](#brands-tags-sequences-rules-dashboard)
4. [How the branches work](#how-the-branches-work)
5. [Install and upgrade](#install-and-upgrade)
6. [Testing a build safely](#testing-a-build-safely)
7. [What is tested and what is not](#what-is-tested-and-what-is-not)
8. [Known limitations](#known-limitations)
9. [Further reading](#further-reading)

## What changed, by source

**Compared with stock listmonk (knadh), you additionally get:**

- Everything in [Brands, tags, sequences, rules, dashboard](#brands-tags-sequences-rules-dashboard).
- Everything in [REST API sending](#rest-api-sending).
- A second, separate migration track for the database. Upstream's migrations run first, then this fork's (`f0001` to `f0018`). Both are idempotent and are applied by `./listmonk --upgrade`. **The upgrade is one way**: take a database backup first.

**Compared with hyvetech's fork, you additionally get:**

- Everything in [REST API sending](#rest-api-sending): the *Settings -> REST API Send* page, eight providers, batching, retries and rate limiting, Resend broadcasts, the Resend bounce webhook and the daily Resend unsubscribe sync.
- One new table, `campaign_broadcasts` (fork migration `f0018`), used only by broadcast campaigns.
- A GitHub Actions workflow that builds an ARM64 Docker image and publishes it to *your* Docker Hub account, and a throwaway test stack in [`deploy/resend-test`](deploy/resend-test/README.md).

The hyvetech install instructions and Docker image (`hyvetech/listmonk-brands`) are **not** this fork's. Use the instructions below.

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

## Brands, tags, sequences, rules, dashboard

These come from hyvetech's fork and are unchanged here. For running e-mail for several unrelated businesses from one install:

- **Brands.** Each brand has its own root URL, logo, favicon, From addresses, footer and default template. Requests are routed by host: a brand's host serves only its public pages (subscription form, opt-in, unsubscribe, preferences, archive), and every link in its e-mails uses its host. The admin and API live on a separate admin host. A brand switcher scopes every admin view, admin users can be restricted to brands, and lists can be moved between brands.
- **Subscriber tags**, per brand: added by hand, in bulk, by CSV import, through the API, by a hidden field on the signup form, or by rules, link clicks and sequence steps. Included in exports.
- **Sequences** (autoresponders). Triggered on subscribe, on confirmation, by a tag or by hand, with entry and exit conditions, a goal, send windows with time zones, and per-step delays, conditions and actions. Each step's e-mail is an ordinary campaign, sent through the normal pipeline (so the REST API senders work too), with crash-safe, at-most-once sending.
- **Rules and conditions.** Rules fire on subscriber events (subscribed, tag added, link clicked, sequence completed, ...) and add or remove tags, enroll in or stop sequences, and add to or remove from lists. One condition language is used everywhere, compiled to SQL, with loop detection and a "test against a subscriber" tool.
- **Dashboard** with one range picker, headline numbers compared with the previous period, charts, per-sequence and per-broadcast numbers, and a sending-health panel.
- **Automations overview**: subscribers in sequences, e-mails due soon, completion and conversion rates, where people drop off, rule runs.
- **Reports**: sequence funnels, exits by reason, top links, funnel map, each subscriber's event history.
- **Collapsible sidebar** for the admin menu.

<table>
  <tr>
    <td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/dashboard.png"><img src="docs/screenshots/dashboard.png" alt="Dashboard"></picture></td>
    <td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/automations.png"><img src="docs/screenshots/automations.png" alt="Automations overview"></picture></td>
  </tr>
  <tr>
    <td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/sequences.png"><img src="docs/screenshots/sequences.png" alt="Sequences"></picture></td>
    <td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/brand.png"><img src="docs/screenshots/brand.png" alt="Brand settings"></picture></td>
  </tr>
</table>

Design notes from hyvetech: [docs/fork-plan.md](docs/fork-plan.md), [docs/fork-progress.md](docs/fork-progress.md). Every edit this fork makes to upstream files is listed in [FORK_CHANGES.md](FORK_CHANGES.md).

## How the branches work

| Branch | Purpose |
|:--|:--|
| `master` | A mirror of knadh/listmonk. The *Sync upstream master* workflow hard-resets it every week. **Never commit to it or merge into it.** |
| `main` | This fork: upstream plus hyvetech's features plus REST API sending. It is the default branch and the one you deploy. |
| feature branches | Short lived, merged into `main` by pull request. |

A push to `main` runs *Publish Linux ARM64 image* and publishes two tags to your Docker Hub repository: `latest` and `sha-<7 characters of the commit>`. Running the workflow by hand from any other branch publishes only the `sha-` tag, so `latest` (what a server that pulls `latest` runs) is never touched by a test build. The *Build Sanity Check* workflow compiles every pull request.

To take in a new upstream release, merge `master` into a branch off `main`, resolve conflicts (see [FORK_CHANGES.md](FORK_CHANGES.md) for where the fork edits upstream files) and open a pull request.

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

- **Admin URL** (*Settings -> General*): the host the admin and API are served on. It must differ from every brand's host. Until set, the admin stays on the current address, so you are never locked out.
- **Brands** (*Settings -> Brands*): name, host, From addresses, logo, footer and default template for each brand. Point your reverse proxy at listmonk for the admin host and every brand host, and keep the `Host` header.
- **Individual tracking** (*Settings -> Privacy*): needed for click- and open-based conditions, goals and rules.
- **REST API Send** (*Settings -> REST API Send*): add a sender, verify the sending domain at the provider, save, and choose the sender on a campaign. Settings that need a restart tell you so.
- **Signed links** (*Settings -> Security*): on for new installs, off after an upgrade so links in e-mails you already sent keep working.

### Building it yourself

Docker image: `docker build -f docker/Dockerfile.release --build-arg LISTMONK_VERSION=v7.0.0-beta.3 --build-arg LAST_COMMIT=$(git rev-parse --short HEAD) -t listmonk-fork .` Single binary (needs Go and [Bun](https://bun.sh)): `touch static/admin/assets/static/icons.svg && make dist`, then `./listmonk --new-config`, edit `config.toml`, `./listmonk --install`, `./listmonk`.

`deploy.sh` and `release-image.sh` are hyvetech's helper scripts (Docker Swarm deploy, multi-arch release). They are inherited and not used or tested by this fork.

## Testing a build safely

[`deploy/resend-test`](deploy/resend-test/README.md) starts a throwaway listmonk with its own database from a `sha-` image, sends a test e-mail through Resend and checks the result through the Resend API. Your real listmonk is not touched. It needs a Resend API key and a server that can reach `api.resend.com` (on an IPv6-only server with restricted outbound access, see the Cloudflare WARP option in that folder).

## What is tested and what is not

Tested automatically (Go unit tests, run when the changes were made): the REST client, batching and retries; the Resend webhook signature check; settings validation and migration; the broadcast state machine (resume, never send twice, unknown send results); the unsubscribe sync. Every pull request is compiled by *Build Sanity Check*.

**Verified against the live service:** only the basic Resend sending path and its test stack (a successful test e-mail was confirmed).

**Written from the providers' documentation and unit tests, not yet run against the real services:** Resend batches, the Resend bounce webhook, Resend broadcasts and the unsubscribe sync, and every provider other than Resend (useSend, Plunk, Postal, Reloop, Freesend, FreeResend, OCI). Test each one with a small send before relying on it.

The hyvetech features were merged from their fork; their browser end-to-end tests were not run here.

## Known limitations

- Broadcast campaigns send one message to everyone, have no attachments and use anonymous tracking. Unsubscribing in listmonk is not copied to Resend (only the other direction is).
- Subscribers are one record per e-mail address, shared by the brands they joined (name and attributes are shared); the media library is shared; bounces and complaints apply to every brand.
- Bounce webhooks exist only for Resend. The other providers' bounces are not recorded.
- Notifuse is not supported.

## Further reading

- [docs/docs/content/messengers.md](docs/docs/content/messengers.md): every REST API provider, batching, broadcasts, unsubscribe sync.
- [docs/docs/content/bounces.md](docs/docs/content/bounces.md): the Resend webhook.
- [FORK_CHANGES.md](FORK_CHANGES.md): every edit to an upstream file.
- [AGENTS.md](AGENTS.md): how this fork was built with an AI agent: decisions, workflow rules and open items.
- Upstream's own documentation: [listmonk.app/docs](https://listmonk.app/docs).

## License

AGPLv3, like listmonk. If you run a modified version as a service, its users are entitled to its source.
