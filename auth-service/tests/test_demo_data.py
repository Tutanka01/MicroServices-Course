"""Tests for the demo accounts."""

import jwt
import pytest

from app.db import PLATFORM_COMPANY_ID, connect, init_db
from app.demo_data import ADMIN_EMAIL, WeakPassword, seed_demo_accounts

USER_PASSWORD = "demo-user-password"
ADMIN_PASSWORD = "demo-admin-password"


@pytest.fixture
def seeded_client(client, database_path):
    """A running test service with the demo accounts inside."""
    seed_demo_accounts(database_path, USER_PASSWORD, ADMIN_PASSWORD, rounds=4)
    return client


def query(database_path, sql):
    connection = connect(database_path)
    rows = connection.execute(sql).fetchall()
    connection.close()
    return rows


def test_creates_3_companies_with_5_users_each_and_1_admin(seeded_client, database_path):
    per_company = query(
        database_path,
        "SELECT c.name, COUNT(u.id) AS users FROM companies c JOIN users u ON u.company_id = c.id "
        "WHERE u.role = 'marketing_user' GROUP BY c.name ORDER BY c.name",
    )
    admins = query(database_path, "SELECT email, company_id FROM users WHERE role = 'platform_admin'")

    assert [(row["name"], row["users"]) for row in per_company] == [
        ("Bluepeak Outdoor", 5), ("Lumen Studio", 5), ("Northwind Coffee", 5),
    ]
    assert [(row["email"], row["company_id"]) for row in admins] == [(ADMIN_EMAIL, PLATFORM_COMPANY_ID)]


def test_demo_user_can_log_in_and_see_a_complete_profile(seeded_client):
    login = seeded_client.post("/api/v1/auth/login", json={"email": "alex@northwind.test", "password": USER_PASSWORD})
    headers = {"Authorization": f"Bearer {login.json()['accessToken']}"}

    profile = seeded_client.get("/api/v1/company/profile", headers=headers).json()

    assert profile["name"] == "Northwind Coffee"
    assert profile["version"] == "brand_v1"
    assert len(profile["colours"]) >= 1
    assert profile["mission"]


def test_admin_logs_in_with_the_platform_company(seeded_client):
    response = seeded_client.post("/api/v1/auth/login", json={"email": ADMIN_EMAIL, "password": ADMIN_PASSWORD})

    assert response.status_code == 200
    claims = jwt.decode(response.json()["accessToken"], options={"verify_signature": False})
    assert (claims["role"], claims["companyId"]) == ("platform_admin", PLATFORM_COMPANY_ID)


def test_users_cannot_log_in_with_the_admin_password(seeded_client):
    response = seeded_client.post("/api/v1/auth/login", json={"email": "alex@northwind.test", "password": ADMIN_PASSWORD})

    assert response.status_code == 401


def test_passwords_are_stored_as_bcrypt_hashes_with_different_salts(seeded_client, database_path):
    hashes = [row["password_hash"] for row in query(database_path, "SELECT password_hash FROM users")]

    assert all(h.startswith("$2b$") for h in hashes)
    assert USER_PASSWORD not in "".join(hashes)
    assert len(set(hashes)) == len(hashes)  # same password, but every hash is different


def test_running_it_twice_creates_nothing_new(database_path):
    init_db(database_path)
    first = seed_demo_accounts(database_path, USER_PASSWORD, ADMIN_PASSWORD, rounds=4)
    second = seed_demo_accounts(database_path, USER_PASSWORD, ADMIN_PASSWORD, rounds=4)

    assert first == {"companies": 3, "users": 16}
    assert second == {"companies": 0, "users": 0}


@pytest.mark.parametrize(
    "user_password, admin_password",
    [("short", ADMIN_PASSWORD), (USER_PASSWORD, "short"), (USER_PASSWORD, USER_PASSWORD), ("ñ" * 40, ADMIN_PASSWORD)],
)
def test_weak_or_shared_passwords_are_refused_and_nothing_is_created(database_path, user_password, admin_password):
    init_db(database_path)

    with pytest.raises(WeakPassword):
        seed_demo_accounts(database_path, user_password, admin_password, rounds=4)

    assert query(database_path, "SELECT COUNT(*) FROM users")[0][0] == 0
