# Publish a custom Linux ARM64 Docker image to Docker Hub

This repository can build and publish your own Linux ARM64 image to Docker Hub. After the one-time setup below, every push to the `main` branch publishes an updated image automatically.

## What the workflow does

The workflow in `.github/workflows/publish-arm64-image.yml` builds listmonk's frontend and ARM64 binary, packages them into the Docker image, and publishes to `YOUR_DOCKERHUB_USERNAME/listmonk`:

- `YOUR_DOCKERHUB_USERNAME/listmonk:latest` for the latest commit on `main`
- `YOUR_DOCKERHUB_USERNAME/listmonk:sha-<commit>` as an immutable image for that commit

The workflow uses a Docker Hub access token stored as a GitHub Actions secret. It does not publish to GHCR.

## One-time setup

1. Sign in to [Docker Hub](https://hub.docker.com/). Create a repository named `listmonk` under your Docker Hub account and set its visibility to **Public**. Note your Docker Hub username; it may differ from your GitHub username.
2. In Docker Hub, open **Account settings** → **Personal access tokens** and create a token with **Read & Write** permissions. Copy it now; Docker Hub will not show it again.
3. In this GitHub repository, open **Settings** → **Secrets and variables** → **Actions** and add these repository secrets:
   - `DOCKERHUB_USERNAME`: your Docker Hub username (not your email address)
   - `DOCKERHUB_TOKEN`: the access token you just created
4. Merge or push a change to `main` to run the workflow for the first time.
5. In the repository, open **Actions** and wait for **Publish Linux ARM64 image** to finish successfully.

The workflow runs automatically for changes pushed to `main`. It uses `latest` for the current main build and also publishes a commit-specific `sha-...` tag.

## Pull and run it on an ARM64 VPS

Check that the VPS reports `aarch64` or `arm64`:

```sh
uname -m
```

Replace `YOUR_DOCKERHUB_USERNAME` with the username you used when setting up the workflow. Because the Docker Hub repository is public, no registry login is needed on the VPS:

```sh
docker pull YOUR_DOCKERHUB_USERNAME/listmonk:latest
```

In the `app` service of your Docker Compose file, set the image to:

```yaml
image: YOUR_DOCKERHUB_USERNAME/listmonk:latest
```

Then update the app without removing its database volume:

```sh
docker compose pull app
docker compose up -d app
```

To deploy an exact build instead of the moving `latest` tag, use the `sha-...` tag shown in the successful workflow run.

If you want to start a build yourself, open **Actions** → **Publish Linux ARM64 image** → **Run workflow**. A run from `main` updates `latest`; a run from another branch publishes only its commit-specific tag.
