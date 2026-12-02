# New pages added

- `/notifications`: sample notification center with filters and local read/unread state.
- `/campaigns/:campaignId/assets/:assetId`: asset preview and metadata page with retry action for failed assets.

These pages are currently frontend demo functionality. Notifications are seeded locally, not fetched from a backend event stream. Asset information comes from the current local campaign store; download/preview works only when an asset has a usable URL. Connect both pages to the agreed API Gateway contracts for production integration.
