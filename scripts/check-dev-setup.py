"""Checks the files written by scripts/dev-setup.sh or scripts/dev-setup.ps1.

Run from anywhere, after the setup script (CI runs it on Windows after dev-setup.ps1):

    python scripts/check-dev-setup.py

Checks that every file exists in the format the Linux containers expect (UTF-8 without BOM, LF
line endings), that the broker definitions are those of message-broker/ with the hashes of the
passwords in .env, and that the JWT keys form one RSA key pair. Needs only Python 3 and openssl.
Never prints a secret value.
"""

import base64
import hashlib
import json
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
FILES = [
    ".env",
    "deploy/rabbitmq/definitions.local.json",
    "auth-service/keys/jwt_private.pem",
    "auth-service/keys/jwt_public.pem",
    "CampaignManager/.env.campaign-manager",
    "campaign-generation-worker/.env.generation-worker",
    "WebFrontEnd/.env",
    "api-gateway/certs/tls.crt",
    "api-gateway/certs/tls.key",
]
HEX = re.compile(r"[0-9a-f]+")

errors: list[str] = []


def read_env(path: pathlib.Path) -> dict[str, str]:
    values = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        if "=" in line and not line.startswith("#"):
            name, value = line.split("=", 1)
            values[name] = value  # last one wins, like the setup scripts
    return values


def check_hex(env: dict[str, str], name: str, size: int) -> None:
    value = env.get(name, "")
    if len(value) != 2 * size or not HEX.fullmatch(value):
        errors.append(f".env: {name} is not {size} random bytes in hex")


def check_formats() -> bool:
    for name in FILES:
        path = ROOT / name
        if not path.is_file():
            errors.append(f"{name}: missing")
            continue
        data = path.read_bytes()
        if data.startswith(b"\xef\xbb\xbf"):
            errors.append(f"{name}: starts with a UTF-8 BOM")
        if b"\r" in data:
            errors.append(f"{name}: has CRLF line endings")
        if not data.endswith(b"\n"):
            errors.append(f"{name}: no final newline")
    return not any(e.endswith(": missing") for e in errors)


def check_root_env(env: dict[str, str]) -> None:
    for name in read_env(ROOT / ".env.example"):
        if name not in env:
            errors.append(f".env: {name} of .env.example is missing")
    if not env.get("MINIO_ROOT_USER", "").startswith("admin-"):
        errors.append(".env: MINIO_ROOT_USER is not admin-<random>")
    check_hex(env, "MINIO_ROOT_PASSWORD", 24)
    check_hex(env, "FS_MINIO_SECRET_KEY", 24)
    check_hex(env, "FS_DOWNLOAD_TOKEN_SECRET", 32)
    kms = env.get("MINIO_KMS_SECRET_KEY", "")
    prefix = "brightfield-dev-key:"
    try:
        valid = kms.startswith(prefix) and len(base64.b64decode(kms[len(prefix) :], validate=True)) == 32
    except ValueError:
        valid = False
    if not valid:
        errors.append(".env: MINIO_KMS_SECRET_KEY is not brightfield-dev-key:<base64 of 32 bytes>")
    if env.get("FS_MINIO_ACCESS_KEY") != "file-service":
        errors.append(".env: FS_MINIO_ACCESS_KEY is not file-service")


def check_broker(env: dict[str, str]) -> None:
    source_name = env.get("BRIGHTFIELD_BROKER_DEFINITIONS") or "definitions.json"
    source = json.loads((ROOT / "message-broker" / source_name).read_text(encoding="utf-8"))
    local = json.loads((ROOT / "deploy/rabbitmq/definitions.local.json").read_text(encoding="utf-8"))
    hashes = {user["name"]: user.get("password_hash") for user in local.get("users", [])}
    for definitions in (source, local):
        for user in definitions.get("users", []):
            user.pop("password_hash", None)
    if source != local:
        errors.append(f"definitions.local.json: differs from message-broker/{source_name} beyond the hashes")
    for name, encoded in hashes.items():
        var = "BROKER_PASSWORD_" + name.upper().replace("-", "_")
        password = env.get(var)
        if password is None:
            errors.append(f".env: {var} is missing")
            continue
        check_hex(env, var, 16)
        # rabbit_password_hashing_sha256: base64(salt + sha256(salt + password)), 4-byte salt.
        raw = base64.b64decode(encoded or "")
        salt, digest = raw[:4], raw[4:]
        if len(raw) != 36 or hashlib.sha256(salt + password.encode()).digest() != digest:
            errors.append(f"definitions.local.json: hash of {name} does not match {var}")


def check_keys() -> None:
    private = ROOT / "auth-service/keys/jwt_private.pem"
    public = ROOT / "auth-service/keys/jwt_public.pem"
    if not private.read_text(encoding="ascii").startswith("-----BEGIN PRIVATE KEY-----\n"):
        errors.append("jwt_private.pem: not a PKCS#8 PEM key (BEGIN PRIVATE KEY)")
    if not public.read_text(encoding="ascii").startswith("-----BEGIN PUBLIC KEY-----\n"):
        errors.append("jwt_public.pem: not a SubjectPublicKeyInfo PEM key (BEGIN PUBLIC KEY)")

    def openssl(*args: str) -> subprocess.CompletedProcess:
        return subprocess.run(["openssl", *args], capture_output=True, text=True, check=False)

    if openssl("pkey", "-in", str(private), "-check", "-noout").returncode != 0:
        errors.append("jwt_private.pem: openssl rejects the key")
        return
    text = openssl("pkey", "-in", str(private), "-noout", "-text").stdout
    if "2048 bit" not in text:
        errors.append("jwt_private.pem: not a 2048-bit RSA key")
    derived = openssl("pkey", "-in", str(private), "-pubout").stdout
    if derived.replace("\r", "") != public.read_text(encoding="ascii"):
        errors.append("jwt_public.pem: not the public key of jwt_private.pem")


def check_gateway_certificate() -> None:
    crt = str(ROOT / "api-gateway/certs/tls.crt")
    key = str(ROOT / "api-gateway/certs/tls.key")

    def openssl(*args: str) -> subprocess.CompletedProcess:
        return subprocess.run(["openssl", *args], capture_output=True, text=True, check=False)

    if openssl("x509", "-in", crt, "-noout", "-checkend", "86400").returncode != 0:
        errors.append("api-gateway/certs/tls.crt: invalid, or expires within a day")
        return
    names = openssl("x509", "-in", crt, "-noout", "-ext", "subjectAltName").stdout
    if "DNS:localhost" not in names or "IP Address:127.0.0.1" not in names:
        errors.append("api-gateway/certs/tls.crt: not for localhost and 127.0.0.1")
    usage = openssl("x509", "-in", crt, "-noout", "-ext", "keyUsage,basicConstraints").stdout
    if "Certificate Sign" not in usage or "CA:TRUE" not in usage:
        errors.append("api-gateway/certs/tls.crt: curl and the tests cannot trust it as its own CA")
    certified = openssl("x509", "-in", crt, "-noout", "-pubkey").stdout
    derived = openssl("pkey", "-in", key, "-pubout").stdout
    if not derived or certified.replace("\r", "") != derived.replace("\r", ""):
        errors.append("api-gateway/certs/tls.key: not the key of tls.crt")


def check_frontend(env: dict[str, str]) -> None:
    port = env.get("BRIGHTFIELD_HTTPS_PORT") or "443"
    expected = "https://localhost" if port == "443" else f"https://localhost:{port}"
    # Empty is valid too: the app then calls its own origin, which the gateway also serves.
    if read_env(ROOT / "WebFrontEnd/.env").get("VITE_API_BASE_URL", "") not in ("", expected):
        errors.append(f"WebFrontEnd/.env: VITE_API_BASE_URL is neither {expected} nor empty")


def main() -> int:
    if check_formats():
        env = read_env(ROOT / ".env")
        check_root_env(env)
        check_broker(env)
        check_keys()
        check_gateway_certificate()
        check_frontend(env)
    for error in errors:
        print(f"FAIL: {error}", file=sys.stderr)
    if errors:
        return 1
    print(f"OK: the {len(FILES)} files written by the setup script are valid")
    return 0


if __name__ == "__main__":
    sys.exit(main())
