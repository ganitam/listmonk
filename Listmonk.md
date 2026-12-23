# Upstream: knadh/listmonk

This fork is built on [knadh/listmonk](https://github.com/knadh/listmonk), the self-hosted newsletter and mailing list manager (Go, PostgreSQL, one binary). This page says what you get from it and how this fork follows it. Back to the [README](README.md).

## What upstream provides

- Lists, subscribers, import and export, segmentation with SQL queries, subscriber attributes.
- Campaigns with a rich text, HTML, Markdown or visual editor, templates, scheduling, archives, attachments and media.
- SMTP sending (several servers), custom HTTP messengers (SMS, push), a transactional API.
- Bounce handling (POP3 mailbox, webhooks for SES, SendGrid, Postmark, ForwardEmail), click and open tracking.
- Public subscription, opt-in, preference and unsubscribe pages, signed links.
- Users, roles and permissions, OIDC login, an API with API users.

Everything above works in this fork as it does upstream. Upstream's documentation: [listmonk.app/docs](https://listmonk.app/docs). The upstream version this fork is based on is the v7.0.0-beta.3 line.

## What this fork changes in upstream's behaviour

- Upstream's database migrations run first, then this fork's own (`f0001` to `f0018`), both with `./listmonk --upgrade`. **The upgrade is one way**: back up the database first.
- **Settings -> REST API Send** is new, and the campaign *Messenger* list can include `<sender>#broadcast` entries. See [README](README.md#rest-api-sending).
- Everything else that is added comes from the hyvetech fork: see [Hyve.md](Hyve.md).
- Every edit to an upstream file is listed in [FORK_CHANGES.md](FORK_CHANGES.md).

## How this fork follows upstream

| Branch | Purpose |
|:--|:--|
| `master` | A mirror of knadh/listmonk. The *Sync upstream master* workflow hard-resets it every week. **Never commit to it or merge into it.** |
| `main` | This fork. It is the default branch and the one you deploy. |

To take in a new upstream release: create a branch off `main`, merge `master` into it, resolve conflicts (FORK_CHANGES.md shows where the fork edits upstream files), let *Build Sanity Check* compile it, then open a pull request. Test with a `sha-` image before merging (see the [README](README.md#testing-a-build-safely)).

## Stock listmonk's own install instructions

They are for stock listmonk and its images (`listmonk/listmonk`), which don't contain this fork's features. Use [the README's install section](README.md#install-and-upgrade) instead. For reference, upstream's are at [listmonk.app/docs/installation](https://listmonk.app/docs/installation).
