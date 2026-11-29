from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.workspace_route_regression_outcome import WorkspaceRouteRegressionOutcome
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_monitor_regression_incident import (
        RouteMonitorRegressionIncident,
    )
    from ..models.route_regression_customer_summary import (
        RouteRegressionCustomerSummary,
    )
    from ..models.route_regression_rollback import RouteRegressionRollback


T = TypeVar("T", bound="WorkspaceRouteRegression")


@_attrs_define
class WorkspaceRouteRegression:
    """
    Attributes:
        app (str): App slug.
        deployment_id (UUID):
        incident (RouteMonitorRegressionIncident): A route's latest regression, ordered by conservative estimated impact
            among open incidents.
        outcome (WorkspaceRouteRegressionOutcome | Unset): Latest saved outcome in the history view.
        updated_at (datetime.datetime | Unset): Latest saved update in the history view.
        rollback (RouteRegressionRollback | Unset): Verification of the first full settled production window after a
            completed rollback.
        customer_impact (RouteRegressionCustomerSummary | Unset): Saved customer counts and identity coverage for the
            opening comparison.
    """

    app: str
    deployment_id: UUID
    incident: RouteMonitorRegressionIncident
    outcome: WorkspaceRouteRegressionOutcome | Unset = UNSET
    updated_at: datetime.datetime | Unset = UNSET
    rollback: RouteRegressionRollback | Unset = UNSET
    customer_impact: RouteRegressionCustomerSummary | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        deployment_id = str(self.deployment_id)

        incident = self.incident.to_dict()

        outcome: str | Unset = UNSET
        if not isinstance(self.outcome, Unset):
            outcome = self.outcome.value

        updated_at: str | Unset = UNSET
        if not isinstance(self.updated_at, Unset):
            updated_at = self.updated_at.isoformat()

        rollback: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollback, Unset):
            rollback = self.rollback.to_dict()

        customer_impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.customer_impact, Unset):
            customer_impact = self.customer_impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "deployment_id": deployment_id,
                "incident": incident,
            }
        )
        if outcome is not UNSET:
            field_dict["outcome"] = outcome
        if updated_at is not UNSET:
            field_dict["updated_at"] = updated_at
        if rollback is not UNSET:
            field_dict["rollback"] = rollback
        if customer_impact is not UNSET:
            field_dict["customer_impact"] = customer_impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_monitor_regression_incident import (
            RouteMonitorRegressionIncident,
        )
        from ..models.route_regression_customer_summary import (
            RouteRegressionCustomerSummary,
        )
        from ..models.route_regression_rollback import RouteRegressionRollback

        d = dict(src_dict)
        app = d.pop("app")

        deployment_id = UUID(d.pop("deployment_id"))

        incident = RouteMonitorRegressionIncident.from_dict(d.pop("incident"))

        _outcome = d.pop("outcome", UNSET)
        outcome: WorkspaceRouteRegressionOutcome | Unset
        if isinstance(_outcome, Unset):
            outcome = UNSET
        else:
            outcome = WorkspaceRouteRegressionOutcome(_outcome)

        _updated_at = d.pop("updated_at", UNSET)
        updated_at: datetime.datetime | Unset
        if isinstance(_updated_at, Unset):
            updated_at = UNSET
        else:
            updated_at = datetime.datetime.fromisoformat(_updated_at)

        _rollback = d.pop("rollback", UNSET)
        rollback: RouteRegressionRollback | Unset
        if isinstance(_rollback, Unset):
            rollback = UNSET
        else:
            rollback = RouteRegressionRollback.from_dict(_rollback)

        _customer_impact = d.pop("customer_impact", UNSET)
        customer_impact: RouteRegressionCustomerSummary | Unset
        if isinstance(_customer_impact, Unset):
            customer_impact = UNSET
        else:
            customer_impact = RouteRegressionCustomerSummary.from_dict(_customer_impact)

        workspace_route_regression = cls(
            app=app,
            deployment_id=deployment_id,
            incident=incident,
            outcome=outcome,
            updated_at=updated_at,
            rollback=rollback,
            customer_impact=customer_impact,
        )

        workspace_route_regression.additional_properties = d
        return workspace_route_regression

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
