from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_credential_rule_headers import SandboxCredentialRuleHeaders
    from ..models.sandbox_credential_rule_query import SandboxCredentialRuleQuery


T = TypeVar("T", bound="SandboxCredentialRule")


@_attrs_define
class SandboxCredentialRule:
    """One kind of request a credential allows. Every part that is set must match."""

    methods: list[str] | Unset = UNSET
    paths: list[str] | Unset = UNSET
    query: SandboxCredentialRuleQuery | Unset = UNSET
    headers: SandboxCredentialRuleHeaders | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        methods: list[str] | Unset = UNSET
        if not isinstance(self.methods, Unset):
            methods = self.methods

        paths: list[str] | Unset = UNSET
        if not isinstance(self.paths, Unset):
            paths = self.paths

        query: dict[str, Any] | Unset = UNSET
        if not isinstance(self.query, Unset):
            query = self.query.to_dict()

        headers: dict[str, Any] | Unset = UNSET
        if not isinstance(self.headers, Unset):
            headers = self.headers.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if methods is not UNSET:
            field_dict["methods"] = methods
        if paths is not UNSET:
            field_dict["paths"] = paths
        if query is not UNSET:
            field_dict["query"] = query
        if headers is not UNSET:
            field_dict["headers"] = headers

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_credential_rule_headers import SandboxCredentialRuleHeaders
        from ..models.sandbox_credential_rule_query import SandboxCredentialRuleQuery

        d = dict(src_dict)
        methods = cast(list[str], d.pop("methods", UNSET))

        paths = cast(list[str], d.pop("paths", UNSET))

        _query = d.pop("query", UNSET)
        query: SandboxCredentialRuleQuery | Unset
        if isinstance(_query, Unset):
            query = UNSET
        else:
            query = SandboxCredentialRuleQuery.from_dict(_query)

        _headers = d.pop("headers", UNSET)
        headers: SandboxCredentialRuleHeaders | Unset
        if isinstance(_headers, Unset):
            headers = UNSET
        else:
            headers = SandboxCredentialRuleHeaders.from_dict(_headers)

        sandbox_credential_rule = cls(
            methods=methods,
            paths=paths,
            query=query,
            headers=headers,
        )

        sandbox_credential_rule.additional_properties = d
        return sandbox_credential_rule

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
