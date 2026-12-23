"""ADR-20261221215854: the app asks whether the verified customer has a plan
feature; anything Gregale did not say is a no."""

from types import SimpleNamespace

import httpx
import pytest

from gregale import GREGALE_PLATFORM_TENANT_FEATURES_HEADER, tenant_has_feature


@pytest.mark.parametrize(
    ("value", "feature", "want"),
    [
        ("exports,sso", "exports", True),
        ("exports, sso", "sso", True),
        ("exports,sso", "export", False),
        ("*", "exports", True),
        ("-", "exports", False),
        ("-", "-", False),
        ("*", "*", False),
        ("*,exports", "sso", False),
        ("", "exports", False),
        (None, "exports", False),
    ],
)
def test_tenant_has_feature(value: str | None, feature: str, want: bool) -> None:
    plain = {} if value is None else {GREGALE_PLATFORM_TENANT_FEATURES_HEADER.lower(): value}
    for headers in (plain, httpx.Headers(plain), list(plain.items())):
        assert tenant_has_feature(headers, feature) is want
        assert tenant_has_feature(SimpleNamespace(headers=headers), feature) is want


def test_repeated_header_is_a_no() -> None:
    headers = [(GREGALE_PLATFORM_TENANT_FEATURES_HEADER, "exports"), (GREGALE_PLATFORM_TENANT_FEATURES_HEADER, "sso")]
    assert not tenant_has_feature(headers, "exports")
