from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.object_lifecycle_delete_marker_preview_reason import (
    ObjectLifecycleDeleteMarkerPreviewReason,
    check_object_lifecycle_delete_marker_preview_reason,
)
from ..models.object_lifecycle_delete_marker_preview_status import (
    ObjectLifecycleDeleteMarkerPreviewStatus,
    check_object_lifecycle_delete_marker_preview_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectLifecycleDeleteMarkerPreview")


@_attrs_define
class ObjectLifecycleDeleteMarkerPreview:
    """A current delete marker evaluated for expiration using observed version history."""

    key: str
    last_modified: datetime.datetime
    status: ObjectLifecycleDeleteMarkerPreviewStatus
    rule_id: str | Unset = UNSET
    """Rule matching the marker age and key prefix."""
    reason: ObjectLifecycleDeleteMarkerPreviewReason | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        last_modified = self.last_modified.isoformat()

        status: str = self.status

        rule_id = self.rule_id

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "key": key,
                "last_modified": last_modified,
                "status": status,
            }
        )
        if rule_id is not UNSET:
            field_dict["rule_id"] = rule_id
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        last_modified = datetime.datetime.fromisoformat(d.pop("last_modified"))

        status = check_object_lifecycle_delete_marker_preview_status(d.pop("status"))

        rule_id = d.pop("rule_id", UNSET)

        _reason = d.pop("reason", UNSET)
        reason: ObjectLifecycleDeleteMarkerPreviewReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_object_lifecycle_delete_marker_preview_reason(_reason)

        object_lifecycle_delete_marker_preview = cls(
            key=key,
            last_modified=last_modified,
            status=status,
            rule_id=rule_id,
            reason=reason,
        )

        return object_lifecycle_delete_marker_preview
