"""Creation of the JWT access tokens, exactly as JWT_CONTRACT.md describes them."""

from datetime import datetime, timedelta, timezone
from pathlib import Path

import jwt
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.rsa import RSAPrivateKey

ALGORITHM = "RS256"
KEY_ID = "auth-key-1"
ISSUER = "brightfield-auth"
AUDIENCE = "brightfield-api"
TOKEN_LIFETIME = timedelta(minutes=45)


class PrivateKeyNotFound(Exception):
    """Raised at startup when the signing key file does not exist."""


def load_private_key(path: str) -> RSAPrivateKey:
    """Read the RSA private key (PEM file) that signs the tokens."""
    key_file = Path(path)
    if not key_file.is_file():
        raise PrivateKeyNotFound(
            f"JWT private key not found at '{path}'. Create it with: python scripts/generate_keys.py"
        )
    return serialization.load_pem_private_key(key_file.read_bytes(), password=None)


def public_key_pem(private_key: RSAPrivateKey) -> str:
    """The public half of the key, as PEM text. It is not secret."""
    return (
        private_key.public_key()
        .public_bytes(serialization.Encoding.PEM, serialization.PublicFormat.SubjectPublicKeyInfo)
        .decode("ascii")
    )


def create_access_token(private_key: RSAPrivateKey, user_id: str, company_id: str, role: str) -> str:
    """Sign a token with the claims of the contract. It expires after 45 minutes."""
    now = datetime.now(timezone.utc)
    claims = {
        "userId": user_id,
        "companyId": company_id,
        "role": role,
        "iat": now,
        "exp": now + TOKEN_LIFETIME,
        "iss": ISSUER,
        "aud": AUDIENCE,
    }
    return jwt.encode(claims, private_key, algorithm=ALGORITHM, headers={"kid": KEY_ID})