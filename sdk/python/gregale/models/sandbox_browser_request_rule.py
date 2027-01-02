from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_browser_request_rule_headers import SandboxBrowserRequestRuleHeaders
    from ..models.sandbox_browser_request_rule_set_headers import SandboxBrowserRequestRuleSetHeaders


T = TypeVar("T", bound="SandboxBrowserRequestRule")


@_attrs_define
class SandboxBrowserRequestRule:
    """Blocks, redirects, answers or changes the browser requests it matches."""

    id: str
    action: str
    url: str | Unset = UNSET
    resource_types: list[str] | Unset = UNSET
    methods: list[str] | Unset = UNSET
    set_headers: SandboxBrowserRequestRuleSetHeaders | Unset = UNSET
    remove_headers: list[str] | Unset = UNSET
    redirect_url: str | Unset = UNSET
    status: int | Unset = UNSET
    headers: SandboxBrowserRequestRuleHeaders | Unset = UNSET
    body: str | Unset = UNSET
    body_base64: str | Unset = UNSET
    body_path: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        action = self.action

        url = self.url

        resource_types: list[str] | Unset = UNSET
        if not isinstance(self.resource_types, Unset):
            resource_types = self.resource_types

        methods: list[str] | Unset = UNSET
        if not isinstance(self.methods, Unset):
            methods = self.methods

        set_headers: dict[str, Any] | Unset = UNSET
        if not isinstance(self.set_headers, Unset):
            set_headers = self.set_headers.to_dict()

        remove_headers: list[str] | Unset = UNSET
        if not isinstance(self.remove_headers, Unset):
            remove_headers = self.remove_headers

        redirect_url = self.redirect_url

        status = self.status

        headers: dict[str, Any] | Unset = UNSET
        if not isinstance(self.headers, Unset):
            headers = self.headers.to_dict()

        body = self.body

        body_base64 = self.body_base64

        body_path = self.body_path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "action": action,
            }
        )
        if url is not UNSET:
            field_dict["url"] = url
        if resource_types is not UNSET:
            field_dict["resource_types"] = resource_types
        if methods is not UNSET:
            field_dict["methods"] = methods
        if set_headers is not UNSET:
            field_dict["set_headers"] = set_headers
        if remove_headers is not UNSET:
            field_dict["remove_headers"] = remove_headers
        if redirect_url is not UNSET:
            field_dict["redirect_url"] = redirect_url
        if status is not UNSET:
            field_dict["status"] = status
        if headers is not UNSET:
            field_dict["headers"] = headers
        if body is not UNSET:
            field_dict["body"] = body
        if body_base64 is not UNSET:
            field_dict["body_base64"] = body_base64
        if body_path is not UNSET:
            field_dict["body_path"] = body_path

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_browser_request_rule_headers import SandboxBrowserRequestRuleHeaders
        from ..models.sandbox_browser_request_rule_set_headers import SandboxBrowserRequestRuleSetHeaders

        d = dict(src_dict)
        id = d.pop("id")

        action = d.pop("action")

        url = d.pop("url", UNSET)

        resource_types = cast(list[str], d.pop("resource_types", UNSET))

        methods = cast(list[str], d.pop("methods", UNSET))

        _set_headers = d.pop("set_headers", UNSET)
        set_headers: SandboxBrowserRequestRuleSetHeaders | Unset
        if isinstance(_set_headers, Unset):
            set_headers = UNSET
        else:
            set_headers = SandboxBrowserRequestRuleSetHeaders.from_dict(_set_headers)

        remove_headers = cast(list[str], d.pop("remove_headers", UNSET))

        redirect_url = d.pop("redirect_url", UNSET)

        status = d.pop("status", UNSET)

        _headers = d.pop("headers", UNSET)
        headers: SandboxBrowserRequestRuleHeaders | Unset
        if isinstance(_headers, Unset):
            headers = UNSET
        else:
            headers = SandboxBrowserRequestRuleHeaders.from_dict(_headers)

        body = d.pop("body", UNSET)

        body_base64 = d.pop("body_base64", UNSET)

        body_path = d.pop("body_path", UNSET)

        sandbox_browser_request_rule = cls(
            id=id,
            action=action,
            url=url,
            resource_types=resource_types,
            methods=methods,
            set_headers=set_headers,
            remove_headers=remove_headers,
            redirect_url=redirect_url,
            status=status,
            headers=headers,
            body=body,
            body_base64=body_base64,
            body_path=body_path,
        )

        sandbox_browser_request_rule.additional_properties = d
        return sandbox_browser_request_rule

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
