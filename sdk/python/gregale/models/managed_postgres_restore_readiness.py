from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.managed_postgres_restore_readiness_status import (
    ManagedPostgresRestoreReadinessStatus,
    check_managed_postgres_restore_readiness_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_restore_range import ManagedPostgresRestoreRange


T = TypeVar("T", bound="ManagedPostgresRestoreReadiness")


@_attrs_define
class ManagedPostgresRestoreReadiness:
    """Evidence about restore bounds from the single-database metadata read. Provider retention settings establish a time
    limit. Recovering data at a given point is verified by restoring a copy.

    """

    status: ManagedPostgresRestoreReadinessStatus
    code: str
    """Stable reason for the restore readiness status."""
    detail: str
    """Explanation of the provider observation or source eligibility."""
    configured_window_seconds: int
    effective_window_seconds: int | Unset = UNSET
    """The smaller of the configured and observed retention windows. Zero means provider restore history is
    disabled."""
    range_: ManagedPostgresRestoreRange | Unset = UNSET
    """Retention-based time bounds for a restore from the source database."""
    observed_at: datetime.datetime | Unset = UNSET
    """When the provider retention lookup completed successfully."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        code = self.code

        detail = self.detail

        configured_window_seconds = self.configured_window_seconds

        effective_window_seconds = self.effective_window_seconds

        range_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.range_, Unset):
            range_ = self.range_.to_dict()

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "code": code,
                "detail": detail,
                "configured_window_seconds": configured_window_seconds,
            }
        )
        if effective_window_seconds is not UNSET:
            field_dict["effective_window_seconds"] = effective_window_seconds
        if range_ is not UNSET:
            field_dict["range"] = range_
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_restore_range import ManagedPostgresRestoreRange

        d = dict(src_dict)
        status = check_managed_postgres_restore_readiness_status(d.pop("status"))

        code = d.pop("code")

        detail = d.pop("detail")

        configured_window_seconds = d.pop("configured_window_seconds")

        effective_window_seconds = d.pop("effective_window_seconds", UNSET)

        _range_ = d.pop("range", UNSET)
        range_: ManagedPostgresRestoreRange | Unset
        if isinstance(_range_, Unset):
            range_ = UNSET
        else:
            range_ = ManagedPostgresRestoreRange.from_dict(_range_)

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        managed_postgres_restore_readiness = cls(
            status=status,
            code=code,
            detail=detail,
            configured_window_seconds=configured_window_seconds,
            effective_window_seconds=effective_window_seconds,
            range_=range_,
            observed_at=observed_at,
        )

        managed_postgres_restore_readiness.additional_properties = d
        return managed_postgres_restore_readiness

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
