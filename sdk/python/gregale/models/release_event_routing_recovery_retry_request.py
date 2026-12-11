from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRoutingRecoveryRetryRequest")


@_attrs_define
class ReleaseEventRoutingRecoveryRetryRequest:
    """Confirms a retry of eligible routing failures in the selected incident recovery job."""

    job_id: UUID
    acceptance_id: str
    """Exact receipt acceptance ID as a decimal string."""
    expected_accepted_at: datetime.datetime
    """Original acceptance timestamp with its recorded precision."""
    expected_generation: str
    """Failed routing generation as a decimal string."""
    defer_on_capacity: bool | Unset = UNSET
    """Save the confirmed retry if the active backfill limit is reached. Defaults to false."""

    def to_dict(self) -> dict[str, Any]:
        job_id = str(self.job_id)

        acceptance_id = self.acceptance_id

        expected_accepted_at = self.expected_accepted_at.isoformat()

        expected_generation = self.expected_generation

        defer_on_capacity = self.defer_on_capacity

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "job_id": job_id,
                "acceptance_id": acceptance_id,
                "expected_accepted_at": expected_accepted_at,
                "expected_generation": expected_generation,
            }
        )
        if defer_on_capacity is not UNSET:
            field_dict["defer_on_capacity"] = defer_on_capacity

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        job_id = UUID(d.pop("job_id"))

        acceptance_id = d.pop("acceptance_id")

        expected_accepted_at = datetime.datetime.fromisoformat(d.pop("expected_accepted_at"))

        expected_generation = d.pop("expected_generation")

        defer_on_capacity = d.pop("defer_on_capacity", UNSET)

        release_event_routing_recovery_retry_request = cls(
            job_id=job_id,
            acceptance_id=acceptance_id,
            expected_accepted_at=expected_accepted_at,
            expected_generation=expected_generation,
            defer_on_capacity=defer_on_capacity,
        )

        return release_event_routing_recovery_retry_request
