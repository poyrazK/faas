from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.retention_follow_up_progress_status import (
    RetentionFollowUpProgressStatus,
    check_retention_follow_up_progress_status,
)
from ..models.retention_follow_up_progress_target_verdict import (
    RetentionFollowUpProgressTargetVerdict,
    check_retention_follow_up_progress_target_verdict,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="RetentionFollowUpProgress")


@_attrs_define
class RetentionFollowUpProgress:
    """Retention follow up progress."""

    from_: datetime.datetime
    """Inclusive start at the time the alert fired."""
    until: datetime.datetime
    """Exclusive end of the follow-up window (in RetentionFollowUpProgress)."""
    observed_until: datetime.datetime
    status: RetentionFollowUpProgressStatus
    accounts: int
    """Accounts captured when the cohort was saved."""
    available: int | Unset = UNSET
    """Saved accounts still available for measurement."""
    returned: int | Unset = UNSET
    """Unique saved accounts that matched the original return event in the window."""
    finalized_at: datetime.datetime | Unset = UNSET
    """When the worker saved the immutable closeout result."""
    target_return_rate_bps: int | Unset = UNSET
    """Optional return rate target in basis points (in RetentionFollowUpProgress)."""
    target_verdict: RetentionFollowUpProgressTargetVerdict | Unset = UNSET
    """Assessment against the original cohort size. Present after a follow-up with a target closes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        observed_until = self.observed_until.isoformat()

        status: str = self.status

        accounts = self.accounts

        available = self.available

        returned = self.returned

        finalized_at: str | Unset = UNSET
        if not isinstance(self.finalized_at, Unset):
            finalized_at = self.finalized_at.isoformat()

        target_return_rate_bps = self.target_return_rate_bps

        target_verdict: str | Unset = UNSET
        if not isinstance(self.target_verdict, Unset):
            target_verdict = self.target_verdict

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "observed_until": observed_until,
                "status": status,
                "accounts": accounts,
            }
        )
        if available is not UNSET:
            field_dict["available"] = available
        if returned is not UNSET:
            field_dict["returned"] = returned
        if finalized_at is not UNSET:
            field_dict["finalized_at"] = finalized_at
        if target_return_rate_bps is not UNSET:
            field_dict["target_return_rate_bps"] = target_return_rate_bps
        if target_verdict is not UNSET:
            field_dict["target_verdict"] = target_verdict

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        observed_until = datetime.datetime.fromisoformat(d.pop("observed_until"))

        status = check_retention_follow_up_progress_status(d.pop("status"))

        accounts = d.pop("accounts")

        available = d.pop("available", UNSET)

        returned = d.pop("returned", UNSET)

        _finalized_at = d.pop("finalized_at", UNSET)
        finalized_at: datetime.datetime | Unset
        if isinstance(_finalized_at, Unset):
            finalized_at = UNSET
        else:
            finalized_at = datetime.datetime.fromisoformat(_finalized_at)

        target_return_rate_bps = d.pop("target_return_rate_bps", UNSET)

        _target_verdict = d.pop("target_verdict", UNSET)
        target_verdict: RetentionFollowUpProgressTargetVerdict | Unset
        if isinstance(_target_verdict, Unset):
            target_verdict = UNSET
        else:
            target_verdict = check_retention_follow_up_progress_target_verdict(_target_verdict)

        retention_follow_up_progress = cls(
            from_=from_,
            until=until,
            observed_until=observed_until,
            status=status,
            accounts=accounts,
            available=available,
            returned=returned,
            finalized_at=finalized_at,
            target_return_rate_bps=target_return_rate_bps,
            target_verdict=target_verdict,
        )

        retention_follow_up_progress.additional_properties = d
        return retention_follow_up_progress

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
