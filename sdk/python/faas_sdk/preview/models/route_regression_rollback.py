from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_regression_rollback_reason import RouteRegressionRollbackReason
from ..models.route_regression_rollback_status import RouteRegressionRollbackStatus
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_regression_rollback_check import RouteRegressionRollbackCheck
    from ..models.route_regression_rollback_comparison import (
        RouteRegressionRollbackComparison,
    )


T = TypeVar("T", bound="RouteRegressionRollback")


@_attrs_define
class RouteRegressionRollback:
    """Verification across up to four settled production windows after a completed rollback.

    Attributes:
        operation_id (UUID):
        deployment_id (UUID):
        cutover_at (datetime.datetime):
        from_ (datetime.datetime):
        until (datetime.datetime):
        status (RouteRegressionRollbackStatus):
        reason (RouteRegressionRollbackReason | Unset):
        checked_at (datetime.datetime | Unset):
        comparison (RouteRegressionRollbackComparison | Unset):
        follow_up_pending (bool | Unset): A route or retained customer verdict still needs further observation.
        checks (list[RouteRegressionRollbackCheck] | Unset):
    """

    operation_id: UUID
    deployment_id: UUID
    cutover_at: datetime.datetime
    from_: datetime.datetime
    until: datetime.datetime
    status: RouteRegressionRollbackStatus
    reason: RouteRegressionRollbackReason | Unset = UNSET
    checked_at: datetime.datetime | Unset = UNSET
    comparison: RouteRegressionRollbackComparison | Unset = UNSET
    follow_up_pending: bool | Unset = UNSET
    checks: list[RouteRegressionRollbackCheck] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation_id = str(self.operation_id)

        deployment_id = str(self.deployment_id)

        cutover_at = self.cutover_at.isoformat()

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        status = self.status.value

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason.value

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison, Unset):
            comparison = self.comparison.to_dict()

        follow_up_pending = self.follow_up_pending

        checks: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.checks, Unset):
            checks = []
            for checks_item_data in self.checks:
                checks_item = checks_item_data.to_dict()
                checks.append(checks_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation_id": operation_id,
                "deployment_id": deployment_id,
                "cutover_at": cutover_at,
                "from": from_,
                "until": until,
                "status": status,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if comparison is not UNSET:
            field_dict["comparison"] = comparison
        if follow_up_pending is not UNSET:
            field_dict["follow_up_pending"] = follow_up_pending
        if checks is not UNSET:
            field_dict["checks"] = checks

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_regression_rollback_check import (
            RouteRegressionRollbackCheck,
        )
        from ..models.route_regression_rollback_comparison import (
            RouteRegressionRollbackComparison,
        )

        d = dict(src_dict)
        operation_id = UUID(d.pop("operation_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        cutover_at = datetime.datetime.fromisoformat(d.pop("cutover_at"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        status = RouteRegressionRollbackStatus(d.pop("status"))

        _reason = d.pop("reason", UNSET)
        reason: RouteRegressionRollbackReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = RouteRegressionRollbackReason(_reason)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        _comparison = d.pop("comparison", UNSET)
        comparison: RouteRegressionRollbackComparison | Unset
        if isinstance(_comparison, Unset):
            comparison = UNSET
        else:
            comparison = RouteRegressionRollbackComparison.from_dict(_comparison)

        follow_up_pending = d.pop("follow_up_pending", UNSET)

        _checks = d.pop("checks", UNSET)
        checks: list[RouteRegressionRollbackCheck] | Unset = UNSET
        if _checks is not UNSET:
            checks = []
            for checks_item_data in _checks:
                checks_item = RouteRegressionRollbackCheck.from_dict(checks_item_data)

                checks.append(checks_item)

        route_regression_rollback = cls(
            operation_id=operation_id,
            deployment_id=deployment_id,
            cutover_at=cutover_at,
            from_=from_,
            until=until,
            status=status,
            reason=reason,
            checked_at=checked_at,
            comparison=comparison,
            follow_up_pending=follow_up_pending,
            checks=checks,
        )

        route_regression_rollback.additional_properties = d
        return route_regression_rollback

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
