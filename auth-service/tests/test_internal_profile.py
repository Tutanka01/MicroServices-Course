"""Tests for GET /internal/v1/companies/{companyId}/profile (used by the generation-worker)."""

import pytest

NEW_PROFILE = {"name": "Acme Corp", "colours": ["#FF6600"], "mission": "Make marketing simple."}


def internal_url(company_id):
    return f"/internal/v1/companies/{company_id}/profile"


@pytest.fixture
def company_with_two_versions(client, register_and_login):
    """A company with brand_v1 (old) and brand_v2 (current)."""
    account, headers = register_and_login()
    client.put("/api/v1/company/profile", json=NEW_PROFILE, headers=headers)
    return account["companyId"]


def test_without_version_returns_the_current_profile(client, company_with_two_versions):
    response = client.get(internal_url(company_with_two_versions))

    assert response.status_code == 200
    body = response.json()
    assert body["companyId"] == company_with_two_versions
    assert body["version"] == "brand_v2"
    assert body["current"] is True
    assert body["name"] == "Acme Corp"
    assert body["colours"] == ["#FF6600"]


def test_old_version_is_still_returned_with_current_false(client, company_with_two_versions):
    response = client.get(internal_url(company_with_two_versions), params={"version": "brand_v1"})

    assert response.status_code == 200
    body = response.json()
    assert body["version"] == "brand_v1"
    assert body["current"] is False
    assert body["name"] == "Acme"  # the values of v1, not the new ones


def test_pinned_current_version_has_current_true(client, company_with_two_versions):
    response = client.get(internal_url(company_with_two_versions), params={"version": "brand_v2"})

    assert response.json()["current"] is True


@pytest.mark.parametrize("version", ["brand_v3", "brand_v99"])
def test_unknown_version_returns_404(client, company_with_two_versions, version):
    response = client.get(internal_url(company_with_two_versions), params={"version": version})

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"


def test_unknown_company_returns_404(client):
    response = client.get(internal_url("1b4e28ba-2fa1-11d2-883f-0016d3cca427"))

    assert response.status_code == 404


def test_platform_company_has_no_profile(client):
    response = client.get(internal_url("00000000-0000-0000-0000-000000000000"))

    assert response.status_code == 404


@pytest.mark.parametrize("version", ["v1", "brand_v0", "brand_1", "brand_v1; DROP TABLE users"])
def test_badly_formed_version_returns_400(client, company_with_two_versions, version):
    response = client.get(internal_url(company_with_two_versions), params={"version": version})

    assert response.status_code == 400
    assert response.json()["error"]["code"] == "VALIDATION_ERROR"


def test_badly_formed_company_id_returns_400(client):
    response = client.get(internal_url("a" * 65))

    assert response.status_code == 400


def test_one_company_never_gets_another_companys_version(client, register_and_login):
    acme, acme_headers = register_and_login("ana@acme.test", "Acme")
    globex, _ = register_and_login("bob@globex.test", "Globex")
    client.put("/api/v1/company/profile", json=NEW_PROFILE, headers=acme_headers)

    response = client.get(internal_url(globex["companyId"]), params={"version": "brand_v2"})

    assert response.status_code == 404  # Globex has no brand_v2, even though Acme does


@pytest.mark.parametrize("header", ["X-Forwarded-For", "X-Forwarded-Host"])
@pytest.mark.parametrize("path", ["/internal/v1/auth/public-key", "/internal/v1/companies/any-id/profile"])
def test_internal_routes_answer_404_through_traefik(client, header, path):
    response = client.get(path, headers={header: "203.0.113.7"})

    assert response.status_code == 404
    assert response.json()["error"]["code"] == "RESOURCE_NOT_FOUND"