"""Tests for the key generation script."""

import pytest
from cryptography.hazmat.primitives import serialization

from scripts.generate_keys import KEY_SIZE, generate_keys


def test_creates_a_3072_bit_key_pair(keys_folder):
    private_pem = (keys_folder / "jwt_private.pem").read_bytes()
    public_pem = (keys_folder / "jwt_public.pem").read_bytes()

    private_key = serialization.load_pem_private_key(private_pem, password=None)

    assert private_key.key_size == KEY_SIZE == 3072
    assert b"PUBLIC KEY" in public_pem
    assert b"PRIVATE" not in public_pem


def test_never_overwrites_existing_keys(keys_folder):
    before = (keys_folder / "jwt_private.pem").read_bytes()

    with pytest.raises(FileExistsError):
        generate_keys(keys_folder)

    assert (keys_folder / "jwt_private.pem").read_bytes() == before