"""Test accounts for the demo: 3 companies with 5 marketing users each, and 1 platform administrator.

Architecture document: "3 test companies, 15 users". The passwords are NOT in the code:
the person who runs the seed chooses them (see scripts/seed_demo.py).
"""

import json
import uuid

from app.db import PLATFORM_COMPANY_ID, connect, now_utc
from app.passwords import hash_password

ADMIN_EMAIL = "admin@brightfield.test"

# ".test" is a domain reserved for tests: these emails can never belong to a real person
DEMO_COMPANIES = [
    {
        "name": "Northwind Coffee",
        "domain": "northwind.test",
        "colours": ["#6F4E37", "#F5E6CC"],
        "mission": "Bring fair-trade coffee to every neighbourhood.",
    },
    {
        "name": "Bluepeak Outdoor",
        "domain": "bluepeak.test",
        "colours": ["#1E5AA8", "#FFFFFF", "#2E7D32"],
        "mission": "Gear that helps people enjoy the mountains safely.",
    },
    {
        "name": "Lumen Studio",
        "domain": "lumen.test",
        "colours": ["#FFB300", "#212121"],
        "mission": "Design that makes small brands look big.",
    },
]
DEMO_FIRST_NAMES = ["Alex", "Blair", "Casey", "Drew", "Emery"]

MIN_PASSWORD_LENGTH = 12
MAX_PASSWORD_BYTES = 72  # bcrypt limit


class WeakPassword(ValueError):
    """Raised when a demo password does not follow the registration rules."""


def check_password(password: str) -> None:
    """Same rules as POST /api/v1/auth/register."""
    if len(password) < MIN_PASSWORD_LENGTH or len(password.encode("utf-8")) > MAX_PASSWORD_BYTES:
        raise WeakPassword(f"Passwords need at least {MIN_PASSWORD_LENGTH} characters (max 72 bytes).")


def demo_users() -> list[dict]:
    """The 15 marketing users: alex@northwind.test, blair@northwind.test..."""
    return [
        {"company": company["name"], "email": f"{first.lower()}@{company['domain']}", "full_name": f"{first} Demo"}
        for company in DEMO_COMPANIES
        for first in DEMO_FIRST_NAMES
    ]


def seed_demo_accounts(database_path: str, user_password: str, admin_password: str, rounds: int) -> dict:
    """Create the demo companies and accounts. Running it again creates nothing new.

    Returns how many companies and users were created this time.
    """
    check_password(user_password)
    check_password(admin_password)
    if user_password == admin_password:
        raise WeakPassword("The administrator needs a different password from the demo users.")

    created = {"companies": 0, "users": 0}
    connection = connect(database_path)
    try:
        with connection:  # one transaction: all or nothing
            company_ids = {}
            for company in DEMO_COMPANIES:
                row = connection.execute("SELECT id FROM companies WHERE name = ?", (company["name"],)).fetchone()
                if row:
                    company_ids[company["name"]] = row["id"]
                    continue
                company_id = str(uuid.uuid4())
                company_ids[company["name"]] = company_id
                now = now_utc()
                connection.execute(
                    "INSERT INTO companies (id, name, created_at) VALUES (?, ?, ?)",
                    (company_id, company["name"], now),
                )
                connection.execute(
                    "INSERT INTO brand_profile_versions (company_id, version, version_number, name, colours, "
                    "mission, updated_by, created_at, is_current) VALUES (?, 'brand_v1', 1, ?, ?, ?, 'seed', ?, 1)",
                    (company_id, company["name"], json.dumps(company["colours"]), company["mission"], now),
                )
                created["companies"] += 1

            accounts = [
                (company_ids[user["company"]], user["email"], user["full_name"], "marketing_user", user_password)
                for user in demo_users()
            ]
            accounts.append((PLATFORM_COMPANY_ID, ADMIN_EMAIL, "Platform Admin", "platform_admin", admin_password))
            for company_id, email, full_name, role, password in accounts:
                if connection.execute("SELECT 1 FROM users WHERE email = ?", (email,)).fetchone():
                    continue  # already there: never change an existing password
                connection.execute(
                    "INSERT INTO users (id, company_id, email, full_name, password_hash, role, created_at) "
                    "VALUES (?, ?, ?, ?, ?, ?, ?)",
                    (str(uuid.uuid4()), company_id, email, full_name, hash_password(password, rounds), role, now_utc()),
                )
                created["users"] += 1
    finally:
        connection.close()
    return created
