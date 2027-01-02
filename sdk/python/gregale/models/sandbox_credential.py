from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_credential_rule import SandboxCredentialRule
    from ..models.sandbox_credential_secret import SandboxCredentialSecret


T = TypeVar("T", bound="SandboxCredential")


@_attrs_define
class SandboxCredential:
    """A secret a sandbox session can use without seeing it. Supply it with a secret reference or a value."""

    use: str | Unset = UNSET
    env: str | Unset = UNSET
    name: str | Unset = UNSET
    totp: bool | Unset = UNSET
    hosts: list[str] | Unset = UNSET
    secret: SandboxCredentialSecret | Unset = UNSET
    """A value in a secret group."""
    value: str | Unset = UNSET
    headers: list[str] | Unset = UNSET
    query: list[str] | Unset = UNSET
    allow: list[SandboxCredentialRule] | Unset = UNSET
    integration: str | Unset = UNSET
    url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        use = self.use

        env = self.env

        name = self.name

        totp = self.totp

        hosts: list[str] | Unset = UNSET
        if not isinstance(self.hosts, Unset):
            hosts = self.hosts

        secret: dict[str, Any] | Unset = UNSET
        if not isinstance(self.secret, Unset):
            secret = self.secret.to_dict()

        value = self.value

        headers: list[str] | Unset = UNSET
        if not isinstance(self.headers, Unset):
            headers = self.headers

        query: list[str] | Unset = UNSET
        if not isinstance(self.query, Unset):
            query = self.query

        allow: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.allow, Unset):
            allow = []
            for allow_item_data in self.allow:
                allow_item = allow_item_data.to_dict()
                allow.append(allow_item)

        integration = self.integration

        url = self.url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if use is not UNSET:
            field_dict["use"] = use
        if env is not UNSET:
            field_dict["env"] = env
        if name is not UNSET:
            field_dict["name"] = name
        if totp is not UNSET:
            field_dict["totp"] = totp
        if hosts is not UNSET:
            field_dict["hosts"] = hosts
        if secret is not UNSET:
            field_dict["secret"] = secret
        if value is not UNSET:
            field_dict["value"] = value
        if headers is not UNSET:
            field_dict["headers"] = headers
        if query is not UNSET:
            field_dict["query"] = query
        if allow is not UNSET:
            field_dict["allow"] = allow
        if integration is not UNSET:
            field_dict["integration"] = integration
        if url is not UNSET:
            field_dict["url"] = url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_credential_rule import SandboxCredentialRule
        from ..models.sandbox_credential_secret import SandboxCredentialSecret

        d = dict(src_dict)
        use = d.pop("use", UNSET)

        env = d.pop("env", UNSET)

        name = d.pop("name", UNSET)

        totp = d.pop("totp", UNSET)

        hosts = cast(list[str], d.pop("hosts", UNSET))

        _secret = d.pop("secret", UNSET)
        secret: SandboxCredentialSecret | Unset
        if isinstance(_secret, Unset):
            secret = UNSET
        else:
            secret = SandboxCredentialSecret.from_dict(_secret)

        value = d.pop("value", UNSET)

        headers = cast(list[str], d.pop("headers", UNSET))

        query = cast(list[str], d.pop("query", UNSET))

        _allow = d.pop("allow", UNSET)
        allow: list[SandboxCredentialRule] | Unset = UNSET
        if _allow is not UNSET:
            allow = []
            for allow_item_data in _allow:
                allow_item = SandboxCredentialRule.from_dict(allow_item_data)

                allow.append(allow_item)

        integration = d.pop("integration", UNSET)

        url = d.pop("url", UNSET)

        sandbox_credential = cls(
            use=use,
            env=env,
            name=name,
            totp=totp,
            hosts=hosts,
            secret=secret,
            value=value,
            headers=headers,
            query=query,
            allow=allow,
            integration=integration,
            url=url,
        )

        sandbox_credential.additional_properties = d
        return sandbox_credential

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
