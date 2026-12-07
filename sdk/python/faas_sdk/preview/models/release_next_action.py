from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_next_action_kind import (
    ReleaseNextActionKind,
    check_release_next_action_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseNextAction")


@_attrs_define
class ReleaseNextAction:
    """Suggested review or verification. Reading the action has no side effects."""

    kind: ReleaseNextActionKind
    message: str
    url: str | Unset = UNSET
    target_deployment_id: UUID | Unset = UNSET
    expected_current_deployment_id: UUID | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        message = self.message

        url = self.url

        target_deployment_id: str | Unset = UNSET
        if not isinstance(self.target_deployment_id, Unset):
            target_deployment_id = str(self.target_deployment_id)

        expected_current_deployment_id: str | Unset = UNSET
        if not isinstance(self.expected_current_deployment_id, Unset):
            expected_current_deployment_id = str(self.expected_current_deployment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "message": message,
            }
        )
        if url is not UNSET:
            field_dict["url"] = url
        if target_deployment_id is not UNSET:
            field_dict["target_deployment_id"] = target_deployment_id
        if expected_current_deployment_id is not UNSET:
            field_dict["expected_current_deployment_id"] = expected_current_deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_release_next_action_kind(d.pop("kind"))

        message = d.pop("message")

        url = d.pop("url", UNSET)

        _target_deployment_id = d.pop("target_deployment_id", UNSET)
        target_deployment_id: UUID | Unset
        if isinstance(_target_deployment_id, Unset):
            target_deployment_id = UNSET
        else:
            target_deployment_id = UUID(_target_deployment_id)

        _expected_current_deployment_id = d.pop("expected_current_deployment_id", UNSET)
        expected_current_deployment_id: UUID | Unset
        if isinstance(_expected_current_deployment_id, Unset):
            expected_current_deployment_id = UNSET
        else:
            expected_current_deployment_id = UUID(_expected_current_deployment_id)

        release_next_action = cls(
            kind=kind,
            message=message,
            url=url,
            target_deployment_id=target_deployment_id,
            expected_current_deployment_id=expected_current_deployment_id,
        )

        release_next_action.additional_properties = d
        return release_next_action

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
