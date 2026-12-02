"""Password hashing with bcrypt (architecture document, section 4.4)."""

import bcrypt


def hash_password(password: str, rounds: int) -> str:
    """Return the bcrypt hash of a password. The password itself is never stored."""
    salt = bcrypt.gensalt(rounds=rounds)
    return bcrypt.hashpw(password.encode("utf-8"), salt).decode("ascii")


def verify_password(password: str, password_hash: str) -> bool:
    """Check a password against a stored bcrypt hash."""
    return bcrypt.checkpw(password.encode("utf-8"), password_hash.encode("ascii"))