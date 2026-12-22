# Upstream: hyvetech/listmonk (brands and automation)

[hyvetech/listmonk](https://github.com/hyvetech/listmonk) (its `brands` branch) is a fork of listmonk for running e-mail for several unrelated businesses from one install. Its features were merged into this fork unchanged. This page describes them and the setup they need. Back to the [README](README.md).

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/sequence-builder.png"><img src="docs/screenshots/sequence-builder.png" alt="Sequence builder"></picture>

## Features

- **Brands.** Each brand has its own root URL, logo, favicon, From addresses, footer and default template. Requests are routed by host: a brand's host serves only its public pages (subscription form, opt-in, unsubscribe, preferences, archive), and every link in its e-mails uses its host. The admin and API live on a separate admin host. A brand switcher scopes every admin view, admin users can be restricted to brands, and lists can be moved between brands with a dry-run check.
- **Subscriber tags**, per brand: added by hand, in bulk, by CSV import, through the API, by a hidden field on the signup form (only tags marked public), or by rules, link clicks and sequence steps. Included in exports.
- **Sequences** (autoresponders). Triggered on subscribe, on confirmation, by a tag or by hand, with entry and exit conditions, a goal, send windows with time zones, and per-step delays, conditions and actions. Each step's e-mail is an ordinary campaign, so it is edited in the campaign editor and its opens and clicks add up in the usual analytics. A worker inside listmonk sends through the normal pipeline (rendering, SMTP or REST API sending, rate limits, tracking), with crash-safe, at-most-once sending.
- **Rules and conditions.** Rules fire on subscriber events (subscribed, tag added, link clicked, sequence completed, ...) and add or remove tags, enroll in or stop sequences, and add to or remove from lists. One condition language (tags, lists, attributes, clicks, opens, sequences, subscription age) is used everywhere, compiled to SQL. Loops are detected when a rule is saved, and there is a "test against a subscriber" tool.
- **Dashboard.** One range picker drives the headline numbers, each compared with the previous period: e-mails sent, delivered, bounce and complaint rates, open rate (approximate) and net subscriber growth. Charts for sends, opens, bounces, subscribers and clicks; per-sequence and per-broadcast numbers; a sending-health panel; server uptime, memory and CPU. Campaigns tagged `hidden` stay out of the campaign list until you filter for them.
- **Automations overview.** Subscribers in sequences now, entered, sequence e-mails sent, conversions and rule runs; e-mails due soon; each sequence with completion and conversion rates and a bar per step showing where people drop off; the rules with their runs and failures; recent activity.
- **Reports.** A per-step sequence funnel, exits by reason, top links, funnel reports across lists, sequences and tags, a funnel map, and each subscriber's event history.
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

## Setup after installing or upgrading

- **Admin URL** (*Settings -> General*): the host the admin and API are served on. It must differ from every brand's host. Until it is set, the admin stays on the current address, so you are never locked out.
- **Brands** (*Settings -> Brands*): each brand's name, host (root URL), From addresses, logo, footer and default template. The page shows the DNS record each host needs. Brand hosts serve only that brand's public pages; unknown hosts get a 404. Point your reverse proxy at listmonk for the admin host and every brand host, and keep the `Host` header.
- **Individual tracking** (*Settings -> Privacy*): needed for click- and open-based conditions, goals and rules.
- **Signed links** (*Settings -> Security*): on for new installs, off after an upgrade so links in e-mails already sent keep working. Each brand's links are signed on its own host.
- **OIDC redirect URL** (*Settings -> Security*): defaults to the admin URL's `/auth/oidc`.

When upgrading a stock listmonk install, a default brand is created from the current settings, every list is assigned to it and every template becomes shared.

## Limitations (from hyvetech)

Subscribers are still one record per e-mail address, shared by the brands they joined (name and attributes are shared); the media library is shared; bounces and complaints apply to every brand.

## What is not from hyvetech

- hyvetech's Docker image (`hyvetech/listmonk-brands`) and install commands are **not** used here; install from this fork's image ([README](README.md#install-and-upgrade)).
- `deploy.sh` and `release-image.sh` (Docker Swarm deploy, multi-arch release) came with the merge. They are not used or tested here.
- hyvetech's browser end-to-end tests were not run after the merge.

## More

Design and progress notes: [docs/fork-plan.md](docs/fork-plan.md), [docs/fork-progress.md](docs/fork-progress.md). Every edit to an upstream listmonk file: [FORK_CHANGES.md](FORK_CHANGES.md).
