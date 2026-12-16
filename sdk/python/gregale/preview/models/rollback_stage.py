from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.rollback_live_traffic import RollbackLiveTraffic
    from ..models.rollback_regression_guard import RollbackRegressionGuard
    from ..models.rollback_routing import RollbackRouting
    from ..models.rollback_stage_comparison import RollbackStageComparison


T = TypeVar("T", bound="RollbackStage")


@_attrs_define
class RollbackStage:
    """One partial traffic split in a progressive rollback. The 100% result is recorded on the operation."""

    traffic_percent: int
    """ Percentage assigned to the target during this stage, either 10 or 50. """
    started_at: datetime.datetime
    successes: int
    """ Consecutive healthy probe rounds on the exact target at this split. """
    traffic: RollbackLiveTraffic
    """ Restored production route checks over two consecutive one-minute windows. Latency evidence identifies a
    breached route or the route closest to its p95 budget on success. """
    healthy_since: datetime.datetime | Unset = UNSET
    last_healthy_at: datetime.datetime | Unset = UNSET
    routing: RollbackRouting | Unset = UNSET
    """ Gateway acknowledgement of one routing generation. """
    comparison: RollbackStageComparison | Unset = UNSET
    """ Diagnostic comparison of the target and predecessor during a confirmed partial split. """
    regression_guard: RollbackRegressionGuard | Unset = UNSET
    """ Relative comparison decision for an acknowledged partial rollback split. """
    restored_at: datetime.datetime | Unset = UNSET
    """ When the gateways confirmed that the predecessor returned to 100%. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        traffic_percent = self.traffic_percent

        started_at = self.started_at.isoformat()

        successes = self.successes

        traffic = self.traffic.to_dict()

        healthy_since: str | Unset = UNSET
        if not isinstance(self.healthy_since, Unset):
            healthy_since = self.healthy_since.isoformat()

        last_healthy_at: str | Unset = UNSET
        if not isinstance(self.last_healthy_at, Unset):
            last_healthy_at = self.last_healthy_at.isoformat()

        routing: dict[str, Any] | Unset = UNSET
        if not isinstance(self.routing, Unset):
            routing = self.routing.to_dict()

        comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison, Unset):
            comparison = self.comparison.to_dict()

        regression_guard: dict[str, Any] | Unset = UNSET
        if not isinstance(self.regression_guard, Unset):
            regression_guard = self.regression_guard.to_dict()

        restored_at: str | Unset = UNSET
        if not isinstance(self.restored_at, Unset):
            restored_at = self.restored_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "traffic_percent": traffic_percent,
                "started_at": started_at,
                "successes": successes,
                "traffic": traffic,
            }
        )
        if healthy_since is not UNSET:
            field_dict["healthy_since"] = healthy_since
        if last_healthy_at is not UNSET:
            field_dict["last_healthy_at"] = last_healthy_at
        if routing is not UNSET:
            field_dict["routing"] = routing
        if comparison is not UNSET:
            field_dict["comparison"] = comparison
        if regression_guard is not UNSET:
            field_dict["regression_guard"] = regression_guard
        if restored_at is not UNSET:
            field_dict["restored_at"] = restored_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollback_live_traffic import RollbackLiveTraffic
        from ..models.rollback_regression_guard import RollbackRegressionGuard
        from ..models.rollback_routing import RollbackRouting
        from ..models.rollback_stage_comparison import RollbackStageComparison

        d = dict(src_dict)
        traffic_percent = d.pop("traffic_percent")

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        successes = d.pop("successes")

        traffic = RollbackLiveTraffic.from_dict(d.pop("traffic"))

        _healthy_since = d.pop("healthy_since", UNSET)
        healthy_since: datetime.datetime | Unset
        if isinstance(_healthy_since, Unset):
            healthy_since = UNSET
        else:
            healthy_since = datetime.datetime.fromisoformat(_healthy_since)

        _last_healthy_at = d.pop("last_healthy_at", UNSET)
        last_healthy_at: datetime.datetime | Unset
        if isinstance(_last_healthy_at, Unset):
            last_healthy_at = UNSET
        else:
            last_healthy_at = datetime.datetime.fromisoformat(_last_healthy_at)

        _routing = d.pop("routing", UNSET)
        routing: RollbackRouting | Unset
        if isinstance(_routing, Unset):
            routing = UNSET
        else:
            routing = RollbackRouting.from_dict(_routing)

        _comparison = d.pop("comparison", UNSET)
        comparison: RollbackStageComparison | Unset
        if isinstance(_comparison, Unset):
            comparison = UNSET
        else:
            comparison = RollbackStageComparison.from_dict(_comparison)

        _regression_guard = d.pop("regression_guard", UNSET)
        regression_guard: RollbackRegressionGuard | Unset
        if isinstance(_regression_guard, Unset):
            regression_guard = UNSET
        else:
            regression_guard = RollbackRegressionGuard.from_dict(_regression_guard)

        _restored_at = d.pop("restored_at", UNSET)
        restored_at: datetime.datetime | Unset
        if isinstance(_restored_at, Unset):
            restored_at = UNSET
        else:
            restored_at = datetime.datetime.fromisoformat(_restored_at)

        rollback_stage = cls(
            traffic_percent=traffic_percent,
            started_at=started_at,
            successes=successes,
            traffic=traffic,
            healthy_since=healthy_since,
            last_healthy_at=last_healthy_at,
            routing=routing,
            comparison=comparison,
            regression_guard=regression_guard,
            restored_at=restored_at,
        )

        rollback_stage.additional_properties = d
        return rollback_stage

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
