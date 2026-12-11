from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.account_app_secret_response_secret_class import (
    AccountAppSecretResponseSecretClass,
    check_account_app_secret_response_secret_class,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AccountAppSecretResponse")


@_attrs_define
class AccountAppSecretResponse:
    """One row in `GET /v1/secrets` — a sealed envelope on a specific
    app. Plaintext NEVER appears here: only the
    age-sealed envelope (base64). `app_id` and `app_slug` let the
    dashboard render "foo-app / DATABASE_URL" without a parallel
    `/v1/apps` round-trip. `scope` carries the
    env-scope the row belongs to; the account-wide list
    crosses scopes.

    """

    app_id: str
    app_slug: str
    key: str
    scope: str
    secret_class: AccountAppSecretResponseSecretClass
    """Retention treatment for this envelope: persistent values may be present in VM state, ephemeral values
    prohibit init and warm snapshot publication for the app scope, and build values reach builds only."""
    ciphertext: str
    """base64 age-sealed envelope. Plaintext NEVER appears on this wire."""
    created_at: datetime.datetime
    updated_at: datetime.datetime
    value_changed_at: datetime.datetime | Unset = UNSET
    """When the value last changed; a reseal or the same value set again does not count."""
    managed: bool | Unset = UNSET
    """Gregale provisions and rotates this credential; secret audits skip it."""
    value_hash: str | Unset = UNSET
    """16-hex HMAC-SHA256(plaintext) keyed by the per-host host.hmac.key. Empty for older rows. Mirror of the
    AccountAppSecretResponse / ScopedAppSecretResponse field."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = self.app_id

        app_slug = self.app_slug

        key = self.key

        scope = self.scope

        secret_class: str = self.secret_class

        ciphertext = self.ciphertext

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        value_changed_at: str | Unset = UNSET
        if not isinstance(self.value_changed_at, Unset):
            value_changed_at = self.value_changed_at.isoformat()

        managed = self.managed

        value_hash = self.value_hash

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app_slug": app_slug,
                "key": key,
                "scope": scope,
                "secret_class": secret_class,
                "ciphertext": ciphertext,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if value_changed_at is not UNSET:
            field_dict["value_changed_at"] = value_changed_at
        if managed is not UNSET:
            field_dict["managed"] = managed
        if value_hash is not UNSET:
            field_dict["value_hash"] = value_hash

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app_id = d.pop("app_id")

        app_slug = d.pop("app_slug")

        key = d.pop("key")

        scope = d.pop("scope")

        secret_class = check_account_app_secret_response_secret_class(d.pop("secret_class"))

        ciphertext = d.pop("ciphertext")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        _value_changed_at = d.pop("value_changed_at", UNSET)
        value_changed_at: datetime.datetime | Unset
        if isinstance(_value_changed_at, Unset):
            value_changed_at = UNSET
        else:
            value_changed_at = datetime.datetime.fromisoformat(_value_changed_at)

        managed = d.pop("managed", UNSET)

        value_hash = d.pop("value_hash", UNSET)

        account_app_secret_response = cls(
            app_id=app_id,
            app_slug=app_slug,
            key=key,
            scope=scope,
            secret_class=secret_class,
            ciphertext=ciphertext,
            created_at=created_at,
            updated_at=updated_at,
            value_changed_at=value_changed_at,
            managed=managed,
            value_hash=value_hash,
        )

        account_app_secret_response.additional_properties = d
        return account_app_secret_response

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
