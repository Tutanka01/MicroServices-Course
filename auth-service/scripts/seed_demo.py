"""Create the demo accounts (3 companies, 15 marketing users, 1 platform admin).

Run it from the auth-service folder, AFTER the service has created the database once:
    python -m scripts.seed_demo

It asks for the two passwords (they are not shown while you type). Without a keyboard
(for example in Docker), set DEMO_USER_PASSWORD and DEMO_ADMIN_PASSWORD instead.
Never write these passwords in a file that goes to GitHub.
"""

import getpass
import os
import sys

from app.config import load_settings
from app.db import init_db
from app.demo_data import ADMIN_EMAIL, WeakPassword, demo_users, seed_demo_accounts


def ask_password(variable: str, who: str) -> str:
    """Read a password from an environment variable, or ask for it twice."""
    password = os.getenv(variable)
    if password:
        return password
    password = getpass.getpass(f"Password for {who}: ")
    if getpass.getpass("Repeat it: ") != password:
        sys.exit("The two passwords are different. Nothing was created.")
    return password


def main() -> None:
    settings = load_settings()
    user_password = ask_password("DEMO_USER_PASSWORD", "the 15 demo users")
    admin_password = ask_password("DEMO_ADMIN_PASSWORD", "the platform admin")
    init_db(settings.database_path)
    try:
        created = seed_demo_accounts(settings.database_path, user_password, admin_password, settings.bcrypt_rounds)
    except WeakPassword as error:
        sys.exit(f"{error} Nothing was created.")
    print(f"Created {created['companies']} companies and {created['users']} users.")
    print("Demo users:", ", ".join(user["email"] for user in demo_users()))
    print("Platform admin:", ADMIN_EMAIL)


if __name__ == "__main__":
    main()
