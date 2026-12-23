# AGENTS.md: how this fork was built with an AI agent

This file records what the AI agent (Claude, run through Claude Code) did in this repository, the rules it was given, and what is still unverified. Read it before changing the REST API sending code, and give it to any agent that works here.

## Rules from the owner (Nemo, ganitam)

1. **Commit as Nemo**: `git -c user.name=Nemo -c user.email=Nemo@ganitam.in commit ...`.
2. **No AI attribution**: no `Co-Authored-By: Claude` line, no `Claude-Session` line in commits, and no "Generated with Claude Code" footer or session link in pull request descriptions. This overrides any tool reminder that suggests them.
3. **Push feature branches and open draft PRs, but never merge.** The owner merges. Merging to `main` publishes the Docker `latest` tag that the owner's server pulls.
4. **`master` mirrors knadh/listmonk** and is hard-reset weekly by `sync-upstream.yml`. Never commit to it or merge into it. All work goes through `main`.
5. The owner is an amateur programmer and sysadmin: prefer automation, plain explanations and the fewest manual steps. The owner has not started a production listmonk yet, so database changes are acceptable if they are robust.

## Environment facts

- The agent worked in a cloud container: no Docker, outbound HTTPS only through an allowlist proxy (GitHub and package hosts yes; `api.resend.com`, Docker Hub and Go module proxies no). So it could **not** run the full app, the database or any live provider.
- The container's Go is 1.24; the repo needs 1.27. Full builds therefore run only in GitHub Actions (*Build Sanity Check*, on pull requests).
- To still run Go tests offline, the agent kept a scratch harness outside the repo: a copy of the relevant packages with stubbed third-party modules. It ran `go vet` and `go test -race` on `internal/messenger/restapi`, `internal/manager`, `internal/resendsync`, `internal/bounce/webhooks`, `models` and the settings code from `cmd`. Code under `cmd` that needs the database or the full server was only compile-checked by CI.
- `gh pr create` is blocked (GraphQL); PRs were opened with `gh api repos/ganitam/listmonk/pulls`.
- The local clone's `origin` fetch refspec tracks only `master`, so `origin/main` goes stale: use `git fetch origin main` and `FETCH_HEAD`.
- The Docker Hub image is built by `.github/workflows/publish-arm64-image.yml`: push to `main` gives `latest` and `sha-<7>`; a manual run on another branch gives only `sha-<7>`.

## Timeline of the work

| Step | PR / branch | What was done |
|:--|:--|:--|
| 1 | `resend-on-main`, PR #3 | Built-in Resend HTTP sender (retries, idempotency keys, rate limit, attachments), an admin settings tab, validation, docs, and the `deploy/resend-test` stack. The first draft was written by a smaller model and was reviewed and reworked in depth after the owner doubted it. It broke the build once (duplicate `msgrs` in `cmd/main.go`, fixed); the build-sanity workflow was re-enabled. A Cloudflare WARP proxy option was added for an IPv6-only server. The owner confirmed a test e-mail went through. |
| 2 | `rest-api-sending`, PR #4 | Renamed the feature to **REST API Send** and made it provider neutral (`internal/messenger/restapi`: `Backend` interface, registry, optional `Signer` and `ResponseChecker`). Added batching, the Resend bounce/complaint webhook (Svix signatures), a settings key `rest_api` that converts the old `resend` key at read time, and the providers useSend, Plunk, Postal, Reloop, Freesend, FreeResend and Oracle OCI Email. Notifuse was researched and deliberately not built (its API cannot send a pre-rendered message). |
| 3 | `hyve-features`, PR #5 | Merged hyvetech's `brands` branch (about 320 files) and resolved 8 conflicts, taking care that both brand scope and upstream's per-user scope apply (`cmd/import.go`, `cmd/subscribers.go`, `cmd/fork_*`, `internal/subimporter`, frontend lockfile). Rewrote the README with a Resend-feature mapping. |
| 4 | `resend-broadcast`, PRs #6 and #7 | **Resend broadcast mode**, chosen per campaign as `<sender>#broadcast`. A new table `campaign_broadcasts` (fork migration `f0018`) stores a resumable state machine: new, syncing, ready, sending, sent. The send request is never repeated blindly: if its outcome is unknown the campaign pauses and the broadcast's status at Resend decides on resume. Contacts are created without sending `unsubscribed`, so an opt-out at Resend is never undone. PR #6 was merged into `hyve-features` after #5 had gone to `main`, so PR #7 carried it to `main`. |
| 5 | `resend-unsub-sync` | A per-sender option for Resend: once a day, read Resend's unsubscribed contacts (`GET /contacts`, read only, paginated) and unsubscribe the matching listmonk subscribers from all active lists (`internal/resendsync`, `cmd/resend_sync.go`). The owner chose "unsubscribe" over "blocklist". README rewritten and this file added. |
| 6 | `resend-unsub-sync` (same PR) | Added the Amazon SES provider on the owner's request (see verification table), split the README into `README.md`, `Listmonk.md` and `Hyve.md`, and moved agent-related material here. |

## Design decisions worth knowing

- **No change to the `campaigns` table.** Delivery mode is encoded in the campaign's `messenger` value (`resend#broadcast`; `#` cannot occur in a sender name, which is limited to `[a-z0-9-]`). `Manager.HasMessenger` stays strict (sequences use it); `HasCampaignMessenger` also accepts broadcast names. Test sends strip the suffix and go out as normal e-mail.
- **Broadcast campaigns bypass the per-subscriber pipe.** The manager has no end-of-campaign hook for messengers, so they run in their own goroutine (`internal/manager/broadcast.go`), registered in `Manager.bcasts` so the campaign scanner does not pick them up twice.
- **State is saved before each step** and every step is idempotent except the send, which is guarded as described above.
- **Fork migrations** (`internal/forkmigrations`, ids `f0001`...`f0018`) are a separate track from upstream's `migList`, to avoid version clashes when merging upstream. Append only; add new tables to `forkTables` in `run.go` so `--install` resets them.
- **Settings are validated on save** so a bad value cannot stop the app from starting.
- Provider extras (region, tenancy, the sync toggle) live in `Extra map[string]string` on each sender, so adding a field needs no schema change.

## Verification status

| Area | Status |
|:--|:--|
| Basic Resend sending and `deploy/resend-test` | Confirmed by the owner on a real run. |
| Go unit tests (client, batching, retries, webhook signature, settings validation, broadcast state machine, unsubscribe sync) | Pass in the offline harness with `-race`. They are not run by CI. |
| Compilation of the whole app | Checked by *Build Sanity Check* on every PR; passed on the PRs listed above. |
| Resend batches, webhook, broadcasts, unsubscribe sync | **Not run live.** Resend's docs do not say what happens when a contact already exists or what the broadcast status values are; the code handles both defensively (fall back to adding the contact to the segment; only status `draft` counts as unsent). |
| useSend, Plunk, Postal, Reloop, Freesend, FreeResend, OCI, Amazon SES | **Not run live.** Built from docs or source. OCI was left untested because the owner has no Oracle account. SES (v2 `SendEmail`, raw MIME, SigV4) was added on request and flagged untested everywhere; its signature code passes AWS's published SigV4 test vector. |
| Hyve features after the merge | Not run here; their Playwright end-to-end tests were not executed. Two spec files took upstream's side during the merge. |
| Bounce webhooks for providers other than Resend | Not implemented (useSend and Postal have webhooks that could be added). |

## Open items

- Live-test Resend batches, a broadcast campaign and the unsubscribe sync, then each other provider with a small send.
- The obsolete branch `feature/resend-messenger` still exists on GitHub (never merge it into `master`); it can be deleted.
- Optional: bounce webhooks for other providers; a "run sync now" button; pushing listmonk unsubscribes to Resend.

## Notes for the next agent

- Re-run the harness-style tests for any change under `internal/messenger/restapi`, `internal/manager` or `internal/resendsync`, then open a draft PR and read the CI result with `gh api repos/ganitam/listmonk/commits/<sha>/check-runs`.
- Keep edits to upstream files small and list them in `FORK_CHANGES.md`.
- Do not claim a provider works until it has sent a real message.
