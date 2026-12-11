from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.object_lifecycle_preview_match_action import (
    ObjectLifecyclePreviewMatchAction,
    check_object_lifecycle_preview_match_action,
)

T = TypeVar("T", bound="ObjectLifecyclePreviewMatch")


@_attrs_define
class ObjectLifecyclePreviewMatch:
    """A current data object and the expected effect of its matching expiration rule."""

    key: str
    rule_id: str
    action: ObjectLifecyclePreviewMatchAction
    """Effect of current expiration under the observed versioning state. A null delete marker replaces any existing
    null version."""

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        rule_id = self.rule_id

        action: str = self.action

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "key": key,
                "rule_id": rule_id,
                "action": action,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        rule_id = d.pop("rule_id")

        action = check_object_lifecycle_preview_match_action(d.pop("action"))

        object_lifecycle_preview_match = cls(
            key=key,
            rule_id=rule_id,
            action=action,
        )

        return object_lifecycle_preview_match
