# JWT Contract — Auth & Company Service

Status: **draft**. This is the contract the Auth & Company Service will implement.
Items marked **(proposal)** are not defined in the Software Architecture Document and must be confirmed by the team.

## 1. Token format

- Algorithm: **RS256 only**.
- Header:
  ```json
  {"alg": "RS256", "typ": "JWT", "kid": "auth-key-1"}
  ```
- Key: RSA **3072 bits** (proposal). No key rotation in the project scope.
- Lifetime: **45 minutes** (SAD §4.4).

## 2. Claims

| Claim | Type | Required | Description |
|---|---|---|---|
| `userId` | string (UUID) | yes | User id (SAD §4.4) |
| `companyId` | string (UUID) | yes | Company of the user (SAD §4.4) |
| `role` | string | yes | `marketing_user` or `platform_admin` (SAD §4.4) |
| `iat` | number | yes | Issued at (Unix seconds) |
| `exp` | number | yes | Expiration = `iat` + 45 min |
| `iss` | string | yes | `brightfield-auth` (proposal) |
| `aud` | string | yes | `brightfield-api` (proposal) |

- Claim names are camelCase. There is no `sub` and no `company_id`.
- Any other `role` value is invalid.
- The token never contains personal data (no email, name or password). The payload is only base64-encoded, not encrypted.

### Platform administrator (proposal)

A `platform_admin` does not belong to a real company. Its token carries a reserved fictitious company:

```
companyId = 00000000-0000-0000-0000-000000000000   ("Brightfield Platform")
```

- Services must decide access by `role`, never by this `companyId`.
- This company never owns campaigns, files or any other data.
- Auth never creates a `marketing_user` with this `companyId`.

## 3. Examples

Marketing user:
```json
{
  "userId": "3f1c2a9e-7b4d-4e2a-9c1f-5d8e6b7a1c20",
  "companyId": "a7d4e2b1-1c3f-4b5a-8e9d-2f6c0b1a3d45",
  "role": "marketing_user",
  "iss": "brightfield-auth",
  "aud": "brightfield-api",
  "iat": 1796200000,
  "exp": 1796202700
}
```

Platform admin:
```json
{
  "userId": "9b2e4c71-0d5a-4f3e-b8a6-1c7d2e9f0a53",
  "companyId": "00000000-0000-0000-0000-000000000000",
  "role": "platform_admin",
  "iss": "brightfield-auth",
  "aud": "brightfield-api",
  "iat": 1796200000,
  "exp": 1796202700
}
```

## 4. How to send the token

- Only in the header `Authorization: Bearer <token>`.
- Never in the URL (`?token=...`): URLs end up in logs.

## 5. Public key distribution (proposal)

- Each service reads the public key from a PEM file whose path is in the environment variable `JWT_PUBLIC_KEY_PATH`.
- `GET /internal/v1/auth/public-key` returns the same key (`getPublicKey()` of `IAuth`), on the backend network only. The services use the file.
- The private key exists **only** in the Auth service: never in Git, in code or in a Docker image. It is mounted as a read-only file.

## 6. Validation rules for every service (proposal)

1. Pin the algorithm in code. With PyJWT:
   ```python
   jwt.decode(
       token,
       public_key,
       algorithms=["RS256"],
       audience="brightfield-api",
       issuer="brightfield-auth",
       options={"require": ["exp", "iat", "iss", "aud", "userId", "companyId", "role"]},
   )
   ```
   Never accept `none` or `HS256` (algorithm confusion attack).
2. Ignore the `jku`, `x5u` and `jwk` header fields. The key only comes from the configured file.
3. Use `kid` only to compare it with the known value `auth-key-1`. Never use it as a file path or URL.
4. Take `companyId` **only from the token**, never from the URL or the request body.
5. For a resource of another company, answer **404** (not 403), so its existence is not revealed (to confirm with the team).
6. If `role` is not `platform_admin` and `companyId` is the platform company, reject the token (401).
7. Never write a token in the logs.
8. For any token problem (missing, expired, bad signature, wrong claims), answer the same error:
   `401 INVALID_TOKEN`, with no details. The real reason goes only to the internal log.
9. Wrong role → `403 INSUFFICIENT_ROLE` (SAD §3.3, BR9).
10. For tests, each service uses its own test key pair. Never commit `.pem` or `.key` files.

## 7. Accepted risks

- A JWT cannot be revoked before it expires. If a user is removed or their role changes, the old token keeps working for up to 45 minutes.

## 8. Open points

- How workers authenticate when they call other services (a `service` role?).
- Confirm the proposals: `iss`/`aud` values, platform company, key distribution, 404 vs 403, RSA 3072.