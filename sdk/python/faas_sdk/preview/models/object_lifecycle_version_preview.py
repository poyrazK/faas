from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.object_lifecycle_version_preview_reason import (
    ObjectLifecycleVersionPreviewReason,
    check_object_lifecycle_version_preview_reason,
)
from ..models.object_lifecycle_version_preview_status import (
    ObjectLifecycleVersionPreviewStatus,
    check_object_lifecycle_version_preview_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectLifecycleVersionPreview")


@_attrs_define
class ObjectLifecycleVersionPreview:
    """A noncurrent data version evaluated for expiration and observed protection."""

    key: str
    last_modified: datetime.datetime
    size_bytes: int
    status: ObjectLifecycleVersionPreviewStatus
    rule_id: str | Unset = UNSET
    """A confirmed matching rule ID when eligibility can be evaluated."""
    noncurrent_since: datetime.datetime | Unset = UNSET
    """Noncurrent age basis from validated version history."""
    reason: ObjectLifecycleVersionPreviewReason | Unset = UNSET
    retain_until: datetime.datetime | Unset = UNSET
    """Observed deadline for active fixed retention."""

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        last_modified = self.last_modified.isoformat()

        size_bytes = self.size_bytes

        status: str = self.status

        rule_id = self.rule_id

        noncurrent_since: str | Unset = UNSET
        if not isinstance(self.noncurrent_since, Unset):
            noncurrent_since = self.noncurrent_since.isoformat()

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        retain_until: str | Unset = UNSET
        if not isinstance(self.retain_until, Unset):
            retain_until = self.retain_until.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "key": key,
                "last_modified": last_modified,
                "size_bytes": size_bytes,
                "status": status,
            }
        )
        if rule_id is not UNSET:
            field_dict["rule_id"] = rule_id
        if noncurrent_since is not UNSET:
            field_dict["noncurrent_since"] = noncurrent_since
        if reason is not UNSET:
            field_dict["reason"] = reason
        if retain_until is not UNSET:
            field_dict["retain_until"] = retain_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        last_modified = datetime.datetime.fromisoformat(d.pop("last_modified"))

        size_bytes = d.pop("size_bytes")

        status = check_object_lifecycle_version_preview_status(d.pop("status"))

        rule_id = d.pop("rule_id", UNSET)

        _noncurrent_since = d.pop("noncurrent_since", UNSET)
        noncurrent_since: datetime.datetime | Unset
        if isinstance(_noncurrent_since, Unset):
            noncurrent_since = UNSET
        else:
            noncurrent_since = datetime.datetime.fromisoformat(_noncurrent_since)

        _reason = d.pop("reason", UNSET)
        reason: ObjectLifecycleVersionPreviewReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_object_lifecycle_version_preview_reason(_reason)

        _retain_until = d.pop("retain_until", UNSET)
        retain_until: datetime.datetime | Unset
        if isinstance(_retain_until, Unset):
            retain_until = UNSET
        else:
            retain_until = datetime.datetime.fromisoformat(_retain_until)

        object_lifecycle_version_preview = cls(
            key=key,
            last_modified=last_modified,
            size_bytes=size_bytes,
            status=status,
            rule_id=rule_id,
            noncurrent_since=noncurrent_since,
            reason=reason,
            retain_until=retain_until,
        )

        return object_lifecycle_version_preview
