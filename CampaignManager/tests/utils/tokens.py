"""Helpers that sign test JWTs with throwaway RSA keys. Never commit a .pem or .key file."""

import time

import jwt
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa

USER_ID = "3f1c2a9e-7b4d-4e2a-9c1f-5d8e6b7a1c20"
COMPANY_ID = "a7d4e2b1-1c3f-4b5a-8e9d-2f6c0b1a3d45"


def generate_keypair() -> tuple[str, str]:
    """Return (private_pem, public_pem). 2048 bits keeps the tests fast."""
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    private = key.private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.NoEncryption(),
    ).decode()
    public = (
        key.public_key()
        .public_bytes(
            serialization.Encoding.PEM,
            serialization.PublicFormat.SubjectPublicKeyInfo,
        )
        .decode()
    )
    return private, public


def payload(drop: tuple[str, ...] = (), **overrides: object) -> dict:
    now = int(time.time())
    claims = {
        "userId": USER_ID,
        "companyId": COMPANY_ID,
        "role": "marketing_user",
        "iss": "brightfield-auth",
        "aud": "brightfield-api",
        "iat": now,
        "exp": now + 45 * 60,
        **overrides,
    }
    return {k: v for k, v in claims.items() if k not in drop}


def make_token(
    private_pem: str,
    *,
    drop: tuple[str, ...] = (),
    headers: dict | None = None,
    **overrides: object,
) -> str:
    headers = {"kid": "auth-key-1"} if headers is None else headers
    return jwt.encode(payload(drop, **overrides), private_pem, algorithm="RS256", headers=headers)
