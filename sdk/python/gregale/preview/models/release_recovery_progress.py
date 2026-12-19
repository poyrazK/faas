from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_progress_status import (
    ReleaseRecoveryProgressStatus,
    check_release_recovery_progress_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_recovery_counts import ReleaseRecoveryCounts


T = TypeVar("T", bound="ReleaseRecoveryProgress")


@_attrs_define
class ReleaseRecoveryProgress:
    """Release recovery progress."""

    from_: datetime.datetime
    until: datetime.datetime
    """Exclusive end of the seven-day recovery window."""
    observed_until: datetime.datetime
    status: ReleaseRecoveryProgressStatus
    counts: ReleaseRecoveryCounts | Unset = UNSET
    """Release recovery counts."""
    finalized_at: datetime.datetime | Unset = UNSET
    """When the final counts were saved."""
    recovery_rate: float | Unset = UNSET
    """Final share of available accounts that recovered."""
    accounts_available: bool | Unset = UNSET
    """Whether the account drill-down can still be computed from retained activity after closeout."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        observed_until = self.observed_until.isoformat()

        status: str = self.status

        counts: dict[str, Any] | Unset = UNSET
        if not isinstance(self.counts, Unset):
            counts = self.counts.to_dict()

        finalized_at: str | Unset = UNSET
        if not isinstance(self.finalized_at, Unset):
            finalized_at = self.finalized_at.isoformat()

        recovery_rate = self.recovery_rate

        accounts_available = self.accounts_available

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "observed_until": observed_until,
                "status": status,
            }
        )
        if counts is not UNSET:
            field_dict["counts"] = counts
        if finalized_at is not UNSET:
            field_dict["finalized_at"] = finalized_at
        if recovery_rate is not UNSET:
            field_dict["recovery_rate"] = recovery_rate
        if accounts_available is not UNSET:
            field_dict["accounts_available"] = accounts_available

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_recovery_counts import ReleaseRecoveryCounts

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        observed_until = datetime.datetime.fromisoformat(d.pop("observed_until"))

        status = check_release_recovery_progress_status(d.pop("status"))

        _counts = d.pop("counts", UNSET)
        counts: ReleaseRecoveryCounts | Unset
        if isinstance(_counts, Unset):
            counts = UNSET
        else:
            counts = ReleaseRecoveryCounts.from_dict(_counts)

        _finalized_at = d.pop("finalized_at", UNSET)
        finalized_at: datetime.datetime | Unset
        if isinstance(_finalized_at, Unset):
            finalized_at = UNSET
        else:
            finalized_at = datetime.datetime.fromisoformat(_finalized_at)

        recovery_rate = d.pop("recovery_rate", UNSET)

        accounts_available = d.pop("accounts_available", UNSET)

        release_recovery_progress = cls(
            from_=from_,
            until=until,
            observed_until=observed_until,
            status=status,
            counts=counts,
            finalized_at=finalized_at,
            recovery_rate=recovery_rate,
            accounts_available=accounts_available,
        )

        release_recovery_progress.additional_properties = d
        return release_recovery_progress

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
