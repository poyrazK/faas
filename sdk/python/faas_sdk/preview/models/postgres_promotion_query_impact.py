from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_query_impact_scope import (
    PostgresPromotionQueryImpactScope,
    check_postgres_promotion_query_impact_scope,
)
from ..models.postgres_promotion_query_impact_status import (
    PostgresPromotionQueryImpactStatus,
    check_postgres_promotion_query_impact_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_observation_window import PostgresObservationWindow
    from ..models.postgres_promotion_query_capture_metadata import PostgresPromotionQueryCaptureMetadata
    from ..models.postgres_query_comparison import PostgresQueryComparison


T = TypeVar("T", bound="PostgresPromotionQueryImpact")


@_attrs_define
class PostgresPromotionQueryImpact:
    """The observed query change between the preceding and promoted releases."""

    scope: PostgresPromotionQueryImpactScope
    status: PostgresPromotionQueryImpactStatus
    code: str
    promotion_id: UUID | Unset = UNSET
    next_action: str | Unset = UNSET
    previous_release_id: UUID | Unset = UNSET
    target_release_id: UUID | Unset = UNSET
    cutover_at: datetime.datetime | Unset = UNSET
    before: PostgresObservationWindow | Unset = UNSET
    """The bounds and data coverage of a PostgreSQL comparison interval."""
    after: PostgresObservationWindow | Unset = UNSET
    """The bounds and data coverage of a PostgreSQL comparison interval."""
    comparison: PostgresQueryComparison | Unset = UNSET
    """A comparison of ranked query fingerprints using matched database windows."""
    retry_at: datetime.datetime | Unset = UNSET
    """Earliest time to check for more comparison evidence."""
    capture: PostgresPromotionQueryCaptureMetadata | Unset = UNSET
    """Identity, observation times and notification state for the retained promotion capture."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        scope: str = self.scope

        status: str = self.status

        code = self.code

        promotion_id: str | Unset = UNSET
        if not isinstance(self.promotion_id, Unset):
            promotion_id = str(self.promotion_id)

        next_action = self.next_action

        previous_release_id: str | Unset = UNSET
        if not isinstance(self.previous_release_id, Unset):
            previous_release_id = str(self.previous_release_id)

        target_release_id: str | Unset = UNSET
        if not isinstance(self.target_release_id, Unset):
            target_release_id = str(self.target_release_id)

        cutover_at: str | Unset = UNSET
        if not isinstance(self.cutover_at, Unset):
            cutover_at = self.cutover_at.isoformat()

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison, Unset):
            comparison = self.comparison.to_dict()

        retry_at: str | Unset = UNSET
        if not isinstance(self.retry_at, Unset):
            retry_at = self.retry_at.isoformat()

        capture: dict[str, Any] | Unset = UNSET
        if not isinstance(self.capture, Unset):
            capture = self.capture.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "scope": scope,
                "status": status,
                "code": code,
            }
        )
        if promotion_id is not UNSET:
            field_dict["promotion_id"] = promotion_id
        if next_action is not UNSET:
            field_dict["next_action"] = next_action
        if previous_release_id is not UNSET:
            field_dict["previous_release_id"] = previous_release_id
        if target_release_id is not UNSET:
            field_dict["target_release_id"] = target_release_id
        if cutover_at is not UNSET:
            field_dict["cutover_at"] = cutover_at
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after
        if comparison is not UNSET:
            field_dict["comparison"] = comparison
        if retry_at is not UNSET:
            field_dict["retry_at"] = retry_at
        if capture is not UNSET:
            field_dict["capture"] = capture

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_observation_window import PostgresObservationWindow
        from ..models.postgres_promotion_query_capture_metadata import PostgresPromotionQueryCaptureMetadata
        from ..models.postgres_query_comparison import PostgresQueryComparison

        d = dict(src_dict)
        scope = check_postgres_promotion_query_impact_scope(d.pop("scope"))

        status = check_postgres_promotion_query_impact_status(d.pop("status"))

        code = d.pop("code")

        _promotion_id = d.pop("promotion_id", UNSET)
        promotion_id: UUID | Unset
        if isinstance(_promotion_id, Unset):
            promotion_id = UNSET
        else:
            promotion_id = UUID(_promotion_id)

        next_action = d.pop("next_action", UNSET)

        _previous_release_id = d.pop("previous_release_id", UNSET)
        previous_release_id: UUID | Unset
        if isinstance(_previous_release_id, Unset):
            previous_release_id = UNSET
        else:
            previous_release_id = UUID(_previous_release_id)

        _target_release_id = d.pop("target_release_id", UNSET)
        target_release_id: UUID | Unset
        if isinstance(_target_release_id, Unset):
            target_release_id = UNSET
        else:
            target_release_id = UUID(_target_release_id)

        _cutover_at = d.pop("cutover_at", UNSET)
        cutover_at: datetime.datetime | Unset
        if isinstance(_cutover_at, Unset):
            cutover_at = UNSET
        else:
            cutover_at = datetime.datetime.fromisoformat(_cutover_at)

        _before = d.pop("before", UNSET)
        before: PostgresObservationWindow | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = PostgresObservationWindow.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: PostgresObservationWindow | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = PostgresObservationWindow.from_dict(_after)

        _comparison = d.pop("comparison", UNSET)
        comparison: PostgresQueryComparison | Unset
        if isinstance(_comparison, Unset):
            comparison = UNSET
        else:
            comparison = PostgresQueryComparison.from_dict(_comparison)

        _retry_at = d.pop("retry_at", UNSET)
        retry_at: datetime.datetime | Unset
        if isinstance(_retry_at, Unset):
            retry_at = UNSET
        else:
            retry_at = datetime.datetime.fromisoformat(_retry_at)

        _capture = d.pop("capture", UNSET)
        capture: PostgresPromotionQueryCaptureMetadata | Unset
        if isinstance(_capture, Unset):
            capture = UNSET
        else:
            capture = PostgresPromotionQueryCaptureMetadata.from_dict(_capture)

        postgres_promotion_query_impact = cls(
            scope=scope,
            status=status,
            code=code,
            promotion_id=promotion_id,
            next_action=next_action,
            previous_release_id=previous_release_id,
            target_release_id=target_release_id,
            cutover_at=cutover_at,
            before=before,
            after=after,
            comparison=comparison,
            retry_at=retry_at,
            capture=capture,
        )

        postgres_promotion_query_impact.additional_properties = d
        return postgres_promotion_query_impact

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
