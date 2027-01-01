from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_credential_rule import SandboxCredentialRule


T = TypeVar("T", bound="SandboxCredentialView")


@_attrs_define
class SandboxCredentialView:
    """A credential of a sandbox session, without its value."""

    hosts: list[str]
    source: str
    use: str | Unset = UNSET
    env: str | Unset = UNSET
    name: str | Unset = UNSET
    totp: bool | Unset = UNSET
    headers: list[str] | Unset = UNSET
    query: list[str] | Unset = UNSET
    placeholder: str | Unset = UNSET
    allow: list[SandboxCredentialRule] | Unset = UNSET
    integration: str | Unset = UNSET
    url: str | Unset = UNSET
    registry: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        hosts = self.hosts

        source = self.source

        use = self.use

        env = self.env

        name = self.name

        totp = self.totp

        headers: list[str] | Unset = UNSET
        if not isinstance(self.headers, Unset):
            headers = self.headers

        query: list[str] | Unset = UNSET
        if not isinstance(self.query, Unset):
            query = self.query

        placeholder = self.placeholder

        allow: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.allow, Unset):
            allow = []
            for allow_item_data in self.allow:
                allow_item = allow_item_data.to_dict()
                allow.append(allow_item)

        integration = self.integration

        url = self.url

        registry = self.registry

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "hosts": hosts,
                "source": source,
            }
        )
        if use is not UNSET:
            field_dict["use"] = use
        if env is not UNSET:
            field_dict["env"] = env
        if name is not UNSET:
            field_dict["name"] = name
        if totp is not UNSET:
            field_dict["totp"] = totp
        if headers is not UNSET:
            field_dict["headers"] = headers
        if query is not UNSET:
            field_dict["query"] = query
        if placeholder is not UNSET:
            field_dict["placeholder"] = placeholder
        if allow is not UNSET:
            field_dict["allow"] = allow
        if integration is not UNSET:
            field_dict["integration"] = integration
        if url is not UNSET:
            field_dict["url"] = url
        if registry is not UNSET:
            field_dict["registry"] = registry

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_credential_rule import SandboxCredentialRule

        d = dict(src_dict)
        hosts = cast(list[str], d.pop("hosts"))

        source = d.pop("source")

        use = d.pop("use", UNSET)

        env = d.pop("env", UNSET)

        name = d.pop("name", UNSET)

        totp = d.pop("totp", UNSET)

        headers = cast(list[str], d.pop("headers", UNSET))

        query = cast(list[str], d.pop("query", UNSET))

        placeholder = d.pop("placeholder", UNSET)

        _allow = d.pop("allow", UNSET)
        allow: list[SandboxCredentialRule] | Unset = UNSET
        if _allow is not UNSET:
            allow = []
            for allow_item_data in _allow:
                allow_item = SandboxCredentialRule.from_dict(allow_item_data)

                allow.append(allow_item)

        integration = d.pop("integration", UNSET)

        url = d.pop("url", UNSET)

        registry = d.pop("registry", UNSET)

        sandbox_credential_view = cls(
            hosts=hosts,
            source=source,
            use=use,
            env=env,
            name=name,
            totp=totp,
            headers=headers,
            query=query,
            placeholder=placeholder,
            allow=allow,
            integration=integration,
            url=url,
            registry=registry,
        )

        sandbox_credential_view.additional_properties = d
        return sandbox_credential_view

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
