from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.mcp_behavior_result_code import MCPBehaviorResultCode, check_mcp_behavior_result_code
from ..models.mcp_behavior_result_kind import MCPBehaviorResultKind, check_mcp_behavior_result_kind
from ..models.mcp_behavior_result_status import MCPBehaviorResultStatus, check_mcp_behavior_result_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="MCPBehaviorResult")


@_attrs_define
class MCPBehaviorResult:
    """One behavior check's outcome. Response values are never shown."""

    name: str
    kind: MCPBehaviorResultKind
    status: MCPBehaviorResultStatus
    target: str | Unset = UNSET
    code: MCPBehaviorResultCode | Unset = UNSET
    """Why the check failed."""
    path: str | Unset = UNSET
    """For result_mismatch, the JSON path where the result first differed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        kind: str = self.kind

        status: str = self.status

        target = self.target

        code: str | Unset = UNSET
        if not isinstance(self.code, Unset):
            code = self.code

        path = self.path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "kind": kind,
                "status": status,
            }
        )
        if target is not UNSET:
            field_dict["target"] = target
        if code is not UNSET:
            field_dict["code"] = code
        if path is not UNSET:
            field_dict["path"] = path

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        kind = check_mcp_behavior_result_kind(d.pop("kind"))

        status = check_mcp_behavior_result_status(d.pop("status"))

        target = d.pop("target", UNSET)

        _code = d.pop("code", UNSET)
        code: MCPBehaviorResultCode | Unset
        if isinstance(_code, Unset):
            code = UNSET
        else:
            code = check_mcp_behavior_result_code(_code)

        path = d.pop("path", UNSET)

        mcp_behavior_result = cls(
            name=name,
            kind=kind,
            status=status,
            target=target,
            code=code,
            path=path,
        )

        mcp_behavior_result.additional_properties = d
        return mcp_behavior_result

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
