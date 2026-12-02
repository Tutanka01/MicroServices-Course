"""Tests for password hashing."""

from app.passwords import hash_password, verify_password


def test_hash_is_not_the_password_and_can_be_verified():
    password_hash = hash_password("a-long-enough-password", rounds=4)

    assert password_hash != "a-long-enough-password"
    assert password_hash.startswith("$2b$")
    assert verify_password("a-long-enough-password", password_hash)


def test_wrong_password_is_rejected():
    password_hash = hash_password("a-long-enough-password", rounds=4)

    assert not verify_password("another-password-123", password_hash)


def test_same_password_gives_a_different_hash_each_time():
    # A random "salt" is added, so equal passwords do not have equal hashes
    assert hash_password("a-long-enough-password", rounds=4) != hash_password(
        "a-long-enough-password", rounds=4
    )