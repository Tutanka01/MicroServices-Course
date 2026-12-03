# Brightfield WebFrontEnd — enhanced prototype

## Included
- Login and registration screens with client-side validation.
- Protected workspace routes and local demo sign-in/sign-out.
- Campaign creation with required-field validation and channel selection.
- Multi-file selection, filename display, type and 20 MB size validation.
- Campaign list search and status filtering.
- Individual campaign detail pages with progress, asset gallery and status.
- Retry selection for failed assets and a demo action to simulate completion.
- Empty, validation, processing and error states.
- Local persistence with `localStorage`.

## Run
```bash
npm install
npm run dev
```
Open the URL printed by Vite. Demo login accepts any valid email and a password of at least 8 characters. This is intentionally local-only and is NOT secure authentication.

## API integration boundary
The frontend is designed to call the API Gateway only. It must not connect directly to RabbitMQ, workers, MinIO or external AI providers.

The API route helpers from the previous `brightfield_frontend_api_starter.zip` are included under `src/api/`. Their paths are proposed examples only. Before enabling live calls, confirm the exact base URL, endpoint paths, methods, request/response schemas and authentication contract with the API Gateway owner. Set `VITE_API_BASE_URL` in `.env`.

The current pages run in local demo mode so the UI can be tested before the gateway and File Service are ready. File uploads are selected and validated in the browser; they are not yet transferred to File Service. Asset previews use sample images and demo state; real output URLs must come from the backend.

## Important
- LocalStorage demo credentials are not production authentication.
- Do not put secrets or provider API keys in the frontend.
- Upload validation in the browser is for user experience only; the backend must validate again.
- No direct MinIO access from this frontend.


## Additional pages
- Notifications: `/notifications` (currently sample/local notification data).
- Asset details: `/campaigns/:campaignId/assets/:assetId` (preview, metadata and retry for failed assets).

These are frontend demo pages. They still need integration with real API Gateway endpoints and backend-provided notification/asset data.
