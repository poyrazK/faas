from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.object_lifecycle_protection_deferral_reason import (
    ObjectLifecycleProtectionDeferralReason,
    check_object_lifecycle_protection_deferral_reason,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectLifecycleProtectionDeferral")


@_attrs_define
class ObjectLifecycleProtectionDeferral:
    """Protection observed for the exact version when cleanup deferred a deletion."""

    reason: ObjectLifecycleProtectionDeferralReason
    observed_at: datetime.datetime
    retain_until: datetime.datetime | Unset = UNSET
    """ Observed retain-until deadline for fixed retention. """

    def to_dict(self) -> dict[str, Any]:
        reason: str = self.reason

        observed_at = self.observed_at.isoformat()

        retain_until: str | Unset = UNSET
        if not isinstance(self.retain_until, Unset):
            retain_until = self.retain_until.isoformat()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "reason": reason,
                "observed_at": observed_at,
            }
        )
        if retain_until is not UNSET:
            field_dict["retain_until"] = retain_until

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        reason = check_object_lifecycle_protection_deferral_reason(d.pop("reason"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        _retain_until = d.pop("retain_until", UNSET)
        retain_until: datetime.datetime | Unset
        if isinstance(_retain_until, Unset):
            retain_until = UNSET
        else:
            retain_until = datetime.datetime.fromisoformat(_retain_until)

        object_lifecycle_protection_deferral = cls(
            reason=reason,
            observed_at=observed_at,
            retain_until=retain_until,
        )

        return object_lifecycle_protection_deferral
