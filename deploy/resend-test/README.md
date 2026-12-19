# Testing the Resend sender safely

This folder runs a **throwaway** listmonk on your VPS, built from your branch's
Docker image, with its own database. Your real listmonk is never touched.

## One-time prep (about 5 minutes, in a browser)

1. Create a free [Resend](https://resend.com) account and make an API key
   (**API Keys → Create**, "Sending access" is enough). It starts with `re_`.
2. Nothing else is needed for the first test. With the default From address
   `onboarding@resend.dev`, Resend only delivers to the e-mail address your
   Resend account was created with. Use that address as the recipient.
   (Sending to other people needs a verified domain, see "Going further".)

## Test steps

1. **Build the image from this branch.** On GitHub: *Actions → Publish Linux
   ARM64 image → Run workflow →* choose this branch → *Run workflow*.
   A run from a branch other than `main` publishes **only** the `sha-xxxxxxx`
   tag, never `latest`, so nothing that pulls `latest` is affected.
   When it turns green, the tag is `sha-` plus the first 7 characters of the
   branch's latest commit.
2. **On the VPS**, copy this folder over (or `git clone` the repo and check out
   the branch), then:
   ```sh
   cd deploy/resend-test
   ./resend-test.sh up YOUR_DOCKERHUB_USER/listmonk:sha-xxxxxxx
   ./resend-test.sh send you@example.com
   ```
   `send` asks for the Resend API key (typing is hidden) and prints **PASS** or
   **FAIL** with the reason. Then check the e-mail arrived.
3. **Optional, check a real campaign** (this is what proves unsubscribe headers
   and the rate limit work). Open the test UI through an SSH tunnel:
   ```sh
   ssh -L 9001:127.0.0.1:9001 youruser@your-vps    # run on your own computer
   ```
   Browse to <http://localhost:9001/admin> (login is printed by `up`), then:
   *Subscribers →* add yourself, and put yourself on **Default list** (remove
   the two `example.com` sample subscribers first). *Campaigns →* open the
   sample campaign, set **From** to `onboarding@resend.dev` and **Messenger** to
   `resendtest`, then start it. In your mail client choose *Show original* and
   confirm there is a `List-Unsubscribe` header.
4. **Clean up** when finished:
   ```sh
   ./resend-test.sh down
   ```

## If something goes wrong

- `./resend-test.sh logs` shows the live logs. Look for lines with `resend:`.
- `422 ... domain is not verified`: the From domain isn't verified in Resend.
- `403`/`validation_error` on a recipient: with `onboarding@resend.dev` you can
  only send to your own Resend account e-mail.
- `429`: Resend's rate limit. The sender retries on its own; the default of
  2 requests/second matches Resend's default account limit.

## Going live

Only after the test passes: merge the pull request into `main` (this publishes
`latest`), then on the VPS:

```sh
docker compose pull app && docker compose up -d app   # in your real listmonk folder
```

Then add your key under *Settings → Resend*. Before the first upgrade, take a
backup: `docker compose exec db pg_dump -U listmonk listmonk > backup.sql`.
To roll back, set the `image:` back to the previous `sha-...` tag. The upgrade
adds no database migration, so rolling back is safe.

## Going further

To send to your real subscribers, verify your sending domain in Resend
(*Domains → Add Domain*, then add the DNS records it shows) and use an address
on that domain as the From address.
