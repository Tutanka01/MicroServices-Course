# API integration notes

The API helper modules in `src/api/` are a starting point only. Endpoint paths and payloads are proposed examples and have not been verified against the API Gateway implementation. Confirm the exact base URL, routes, HTTP methods, authentication mechanism, and JSON/multipart contracts with the API Gateway owner before enabling live requests.

The UI currently runs in local demo mode. Login/register are not real authentication; campaign creation and retry actions update browser localStorage. File selection validates client-side and displays filenames but does not upload bytes. Generated gallery cards use sample content. Connect the pages to the API helpers only after the backend contracts are agreed.

Frontend boundary: communicate with the API Gateway over HTTPS REST only. Do not connect this application directly to RabbitMQ, workers, MinIO, or external media providers.
