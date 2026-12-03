"""Tests for GET /api/v1/company/profile."""

URL = "/api/v1/company/profile"


def test_new_company_sees_its_brand_profile_v1(client, register_and_login):
    account, headers = register_and_login()

    response = client.get(URL, headers=headers)

    assert response.status_code == 200
    body = response.json()
    assert body["companyId"] == account["companyId"]
    assert body["version"] == "brand_v1"
    assert body["name"] == "Acme"
    assert body["logoFileId"] is None
    assert body["colours"] == []
    assert body["mission"] == body["vision"] == body["background"] == ""


def test_each_company_only_sees_its_own_profile(client, register_and_login):
    acme, acme_headers = register_and_login("ana@acme.test", "Acme")
    globex, globex_headers = register_and_login("bob@globex.test", "Globex")

    assert client.get(URL, headers=acme_headers).json()["name"] == "Acme"
    assert client.get(URL, headers=globex_headers).json()["name"] == "Globex"


def test_platform_admin_gets_403(client, make_token):
    token = make_token(role="platform_admin")

    response = client.get(URL, headers={"Authorization": f"Bearer {token}"})

    assert response.status_code == 403
    assert response.json()["error"]["code"] == "INSUFFICIENT_ROLE"


def test_valid_token_of_an_unknown_company_returns_404(client, make_token):
    token = make_token()  # random companyId that is not in the database

    response = client.get(URL, headers={"Authorization": f"Bearer {token}"})

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"