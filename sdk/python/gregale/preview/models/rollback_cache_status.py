from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollback_cache_status_first_hit_state import (
    RollbackCacheStatusFirstHitState,
    check_rollback_cache_status_first_hit_state,
)
from ..models.rollback_cache_status_status import RollbackCacheStatusStatus, check_rollback_cache_status_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="RollbackCacheStatus")


@_attrs_define
class RollbackCacheStatus:
    """Background cache work tied to the exact production rollback. The traffic switch completes independently."""

    status: RollbackCacheStatusStatus
    receipt_id: UUID | Unset = UNSET
    first_hit_state: RollbackCacheStatusFirstHitState | Unset = UNSET
    """Whether the gateway observed a fresh cache hit within the first minute of this rollback."""
    first_fresh_hit_ms: int | Unset = UNSET
    """Milliseconds from cutover to the first observed fresh hit, sampled during the first minute."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        receipt_id: str | Unset = UNSET
        if not isinstance(self.receipt_id, Unset):
            receipt_id = str(self.receipt_id)

        first_hit_state: str | Unset = UNSET
        if not isinstance(self.first_hit_state, Unset):
            first_hit_state = self.first_hit_state

        first_fresh_hit_ms = self.first_fresh_hit_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if receipt_id is not UNSET:
            field_dict["receipt_id"] = receipt_id
        if first_hit_state is not UNSET:
            field_dict["first_hit_state"] = first_hit_state
        if first_fresh_hit_ms is not UNSET:
            field_dict["first_fresh_hit_ms"] = first_fresh_hit_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        status = check_rollback_cache_status_status(d.pop("status"))

        _receipt_id = d.pop("receipt_id", UNSET)
        receipt_id: UUID | Unset
        if isinstance(_receipt_id, Unset):
            receipt_id = UNSET
        else:
            receipt_id = UUID(_receipt_id)

        _first_hit_state = d.pop("first_hit_state", UNSET)
        first_hit_state: RollbackCacheStatusFirstHitState | Unset
        if isinstance(_first_hit_state, Unset):
            first_hit_state = UNSET
        else:
            first_hit_state = check_rollback_cache_status_first_hit_state(_first_hit_state)

        first_fresh_hit_ms = d.pop("first_fresh_hit_ms", UNSET)

        rollback_cache_status = cls(
            status=status,
            receipt_id=receipt_id,
            first_hit_state=first_hit_state,
            first_fresh_hit_ms=first_fresh_hit_ms,
        )

        rollback_cache_status.additional_properties = d
        return rollback_cache_status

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
