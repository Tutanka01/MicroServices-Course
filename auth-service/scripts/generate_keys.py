"""Create the RSA key pair that signs and checks the JWT access tokens.

Run it ONCE, from the auth-service folder:  python scripts/generate_keys.py
Every replica of auth-service must use the same private key, and the other
services receive only the public key. That is why it refuses to overwrite keys.
"""

import os
import sys
from pathlib import Path

from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa

KEYS_FOLDER = Path("keys")
PRIVATE_KEY_FILE = KEYS_FOLDER / "jwt_private.pem"
PUBLIC_KEY_FILE = KEYS_FOLDER / "jwt_public.pem"
KEY_SIZE = 3072  # JWT contract


def generate_keys(folder: Path) -> None:
    """Write jwt_private.pem and jwt_public.pem into folder."""
    private_file = folder / PRIVATE_KEY_FILE.name
    public_file = folder / PUBLIC_KEY_FILE.name
    if private_file.exists() or public_file.exists():
        raise FileExistsError(f"Keys already exist in {folder}. Delete them first if you really want new ones.")

    private_key = rsa.generate_private_key(public_exponent=65537, key_size=KEY_SIZE)
    private_pem = private_key.private_bytes(
        encoding=serialization.Encoding.PEM,
        format=serialization.PrivateFormat.PKCS8,
        encryption_algorithm=serialization.NoEncryption(),
    )
    public_pem = private_key.public_key().public_bytes(
        encoding=serialization.Encoding.PEM,
        format=serialization.PublicFormat.SubjectPublicKeyInfo,
    )

    folder.mkdir(parents=True, exist_ok=True)
    private_file.write_bytes(private_pem)
    public_file.write_bytes(public_pem)
    if os.name != "nt":
        private_file.chmod(0o600)  # only the owner can read the private key


if __name__ == "__main__":
    try:
        generate_keys(KEYS_FOLDER)
    except FileExistsError as error:
        sys.exit(str(error))
    print(f"Created {PRIVATE_KEY_FILE} (secret, never share) and {PUBLIC_KEY_FILE} (for the other services).")