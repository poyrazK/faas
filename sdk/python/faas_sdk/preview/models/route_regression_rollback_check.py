from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_regression_rollback_check_reason import (
    RouteRegressionRollbackCheckReason,
)
from ..models.route_regression_rollback_check_status import (
    RouteRegressionRollbackCheckStatus,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_regression_customer_recovery import (
        RouteRegressionCustomerRecovery,
    )


T = TypeVar("T", bound="RouteRegressionRollbackCheck")


@_attrs_define
class RouteRegressionRollbackCheck:
    """An attempted post-rollback verification. Each measured window starts at the rollback's fixed from time.

    Attributes:
        checked_at (datetime.datetime):
        status (RouteRegressionRollbackCheckStatus):
        until (datetime.datetime | Unset):
        reason (RouteRegressionRollbackCheckReason | Unset):
        requests (int | Unset):
        customer_recovery (RouteRegressionCustomerRecovery | Unset):
    """

    checked_at: datetime.datetime
    status: RouteRegressionRollbackCheckStatus
    until: datetime.datetime | Unset = UNSET
    reason: RouteRegressionRollbackCheckReason | Unset = UNSET
    requests: int | Unset = UNSET
    customer_recovery: RouteRegressionCustomerRecovery | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        checked_at = self.checked_at.isoformat()

        status = self.status.value

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason.value

        requests = self.requests

        customer_recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.customer_recovery, Unset):
            customer_recovery = self.customer_recovery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "checked_at": checked_at,
                "status": status,
            }
        )
        if until is not UNSET:
            field_dict["until"] = until
        if reason is not UNSET:
            field_dict["reason"] = reason
        if requests is not UNSET:
            field_dict["requests"] = requests
        if customer_recovery is not UNSET:
            field_dict["customer_recovery"] = customer_recovery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_regression_customer_recovery import (
            RouteRegressionCustomerRecovery,
        )

        d = dict(src_dict)
        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        status = RouteRegressionRollbackCheckStatus(d.pop("status"))

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        _reason = d.pop("reason", UNSET)
        reason: RouteRegressionRollbackCheckReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = RouteRegressionRollbackCheckReason(_reason)

        requests = d.pop("requests", UNSET)

        _customer_recovery = d.pop("customer_recovery", UNSET)
        customer_recovery: RouteRegressionCustomerRecovery | Unset
        if isinstance(_customer_recovery, Unset):
            customer_recovery = UNSET
        else:
            customer_recovery = RouteRegressionCustomerRecovery.from_dict(_customer_recovery)

        route_regression_rollback_check = cls(
            checked_at=checked_at,
            status=status,
            until=until,
            reason=reason,
            requests=requests,
            customer_recovery=customer_recovery,
        )

        route_regression_rollback_check.additional_properties = d
        return route_regression_rollback_check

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
