# Build a custom Linux ARM64 Docker image

This repository can build and publish a Linux ARM64 image to GitHub Container Registry (GHCR). After setup, every push to the `main` branch publishes an updated image automatically.

## What the workflow does

The workflow in `.github/workflows/publish-arm64-image.yml` builds listmonk's frontend and ARM64 binary, packages them into the Docker image, and publishes:

- `ghcr.io/ganitam/listmonk:latest` for the latest commit on `main`
- `ghcr.io/ganitam/listmonk:sha-<commit>` as an immutable image for that commit

It uses the repository's built-in `GITHUB_TOKEN`; you do not need to create a registry password or add GitHub secrets.

## One-time setup: make the image public

1. Push or merge a change to `main` to start the first image build.
2. In the repository, open **Actions** and wait for **Publish Linux ARM64 image** to finish successfully.
3. Open your GitHub profile, select **Packages**, then select the `listmonk` container package.
4. Open **Package settings**, choose **Change visibility**, select **Public**, and confirm.

GHCR creates new packages as private by default. Change visibility once after the first successful publish; later workflow runs update the same package.

## Pull and run it on an ARM64 VPS

Check that the VPS reports `aarch64` or `arm64`:

```sh
uname -m
```

For a public package, no registry login is needed:

```sh
docker pull ghcr.io/ganitam/listmonk:latest
```

In the `app` service of your Docker Compose file, set the image to:

```yaml
image: ghcr.io/ganitam/listmonk:latest
```

Then update the app without removing its database volume:

```sh
docker compose pull app
docker compose up -d app
```

To deploy an exact build instead of the moving `latest` tag, use the `sha-...` tag shown in the successful workflow run.

## Publishing your changes

Make your changes, then merge or push them to `main`. The workflow runs automatically. If you want to start it yourself, open **Actions** → **Publish Linux ARM64 image** → **Run workflow**. A run from `main` updates `latest`; a run from another branch publishes only its commit-specific tag.
