# Brightfield WebFrontEnd

React 19 + Vite single-page app of the Content Studio. It talks to the platform **only through the
API Gateway** (HTTPS REST, `Authorization: Bearer <token>`): never RabbitMQ, a worker, MinIO or an
AI provider.

## What it does

| Page | Backend calls |
|---|---|
| Register / sign in | `POST /api/v1/auth/register`, `POST /api/v1/auth/login` |
| Dashboard, campaigns, activity | `GET /api/v1/campaigns` (every page; each campaign carries its `latestJob`) |
| Create a campaign | `POST /api/v1/campaigns`, then `POST /api/v1/campaigns/{id}/brief` (multipart `file`) |
| Campaign details | `GET /campaigns/{id}`, `GET /analysis` (polled), `GET /jobs`, `GET /jobs/{jobId}` (polled), `POST /generate` (`Idempotency-Key`), `POST /retry`, `GET /package` (on click) |
| Asset details | `GET /jobs/{jobId}`, `GET /api/v1/files/{fileId}/download` (with the token) |
| Brand profile | `GET` / `PUT /api/v1/company/profile`, `POST /api/v1/files/logos` (raw body) |
| Best practices | `GET /api/v1/guidelines/{channel}`, `GET /api/v1/guidelines/{channel}/versions` |

The flow of a campaign: create it with its channels → give the brief (typed in the page, sent as a
Markdown file, or uploaded as PDF/DOCX/PPTX/TXT/MD up to 20 MB) → the analysis is polled until
`ANALYSED` → generation starts (automatically if asked at creation) → the job is polled until it
is finished → texts and images are previewed in the page → failed assets can be retried → the
package is downloaded through a personal link valid 15 minutes.

Generation needs a **complete brand profile** (name, logo and at least one colour, BR3): the
dashboard, the campaign page and the brand profile page say what is missing.

## Robustness

- **Session**: the JWT is kept in `localStorage` with its expiry. The app signs out when the token
  expires, when any service answers `401`, and in every tab at once. After signing in again the
  user comes back to the page they were on.
- **Errors**: the unified error body (`{error: {code, message}, correlationId}`) is shown with its
  reference, so a failure can be found in the gateway and service logs. `429`/`503` show the
  `Retry-After` delay; network failures and timeouts (20 s, 2 min for uploads) have their own
  message.
- **Polling** pauses while the tab is hidden, never overlaps, and backs off after errors (up to
  30 s). Requests are aborted when a page is left.
- **Idempotent generation**: a click that got no answer keeps its `Idempotency-Key`, so clicking
  again replays the same job instead of creating a second one.
- **Files**: previews are fetched with the token and shown as object URLs (an `<img src>` cannot
  send it). Generated Markdown is rendered by a small React renderer, never as HTML.
- **Validation** mirrors the services (password 12–64 characters and 72 bytes, brief types and
  size, logo PNG/JPEG ≤ 2 MB, `#RRGGBB` colours, website URL) so most mistakes never leave the
  browser; the services still check everything.

## Run

With the whole platform (root `docker-compose.yml`), nothing to do: the gateway serves the app on
`https://localhost` and the API on the same origin.

Development with hot reload, against the running gateway:

```sh
npm install
npm run dev          # http://localhost:5173, /api proxied to https://localhost
```

The Vite server proxies `/api` to `VITE_DEV_API_TARGET` (default `VITE_API_BASE_URL`, else
`https://localhost`), so the browser stays same-origin and the gateway needs no CORS.

## Configuration

`VITE_API_BASE_URL` (in `.env`, read at build time): base URL of the gateway. Empty means the same
origin as the app, which is what the gateway setup uses. `scripts/dev-setup.sh` writes
`https://localhost` (or `https://localhost:<port>`), and replaces any other non-empty value
left by an older setup (such as `http://localhost:8080`). The value is baked into the build:
rebuild the image after a change (`docker compose up -d --build web-frontend`).

## Checks

```sh
npm test             # unit tests (Vitest): API client, session, contracts of the calls, statuses
npm run build
```

CI runs both and builds the image (`.github/workflows/web-frontend.yml`). The Docker build also
runs the tests. The image serves the build with nginx (`nginx.conf`): client-side routes fall back
to `index.html`, fingerprinted assets are cached for a year, `/healthz` answers the healthcheck.
