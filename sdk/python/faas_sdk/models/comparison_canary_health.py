from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.comparison_canary_health_sample_status import (
    ComparisonCanaryHealthSampleStatus,
    check_comparison_canary_health_sample_status,
)
from ..models.comparison_canary_health_status import ComparisonCanaryHealthStatus, check_comparison_canary_health_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.rollout_decision import RolloutDecision


T = TypeVar("T", bound="ComparisonCanaryHealth")


@_attrs_define
class ComparisonCanaryHealth:
    """Latest recorded canary observation for the exact candidate and predecessor. The current production split is a
    separate snapshot.

    """

    candidate_deployment_id: UUID
    predecessor_deployment_id: UUID
    status: ComparisonCanaryHealthStatus
    hold_rule: str | Unset = UNSET
    """Rollout rule holding the observed current step."""
    observation: RolloutDecision | Unset = UNSET
    """Evidence behind one decision about a rollout: why a canary stage advanced, is held, or was aborted. Worker
    decisions contain aggregates. Control-plane decisions can also include retained-event evidence."""
    observation_audit_id: str | Unset = UNSET
    observed_traffic_percent: float | Unset = UNSET
    """Candidate share of sampled production requests across the exact pair. Synthetic probes are excluded."""
    sample_status: ComparisonCanaryHealthSampleStatus | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        candidate_deployment_id = str(self.candidate_deployment_id)

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        status: str = self.status

        hold_rule = self.hold_rule

        observation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.observation, Unset):
            observation = self.observation.to_dict()

        observation_audit_id = self.observation_audit_id

        observed_traffic_percent = self.observed_traffic_percent

        sample_status: str | Unset = UNSET
        if not isinstance(self.sample_status, Unset):
            sample_status = self.sample_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "candidate_deployment_id": candidate_deployment_id,
                "predecessor_deployment_id": predecessor_deployment_id,
                "status": status,
            }
        )
        if hold_rule is not UNSET:
            field_dict["hold_rule"] = hold_rule
        if observation is not UNSET:
            field_dict["observation"] = observation
        if observation_audit_id is not UNSET:
            field_dict["observation_audit_id"] = observation_audit_id
        if observed_traffic_percent is not UNSET:
            field_dict["observed_traffic_percent"] = observed_traffic_percent
        if sample_status is not UNSET:
            field_dict["sample_status"] = sample_status

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollout_decision import RolloutDecision

        d = dict(src_dict)
        candidate_deployment_id = UUID(d.pop("candidate_deployment_id"))

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        status = check_comparison_canary_health_status(d.pop("status"))

        hold_rule = d.pop("hold_rule", UNSET)

        _observation = d.pop("observation", UNSET)
        observation: RolloutDecision | Unset
        if isinstance(_observation, Unset):
            observation = UNSET
        else:
            observation = RolloutDecision.from_dict(_observation)

        observation_audit_id = d.pop("observation_audit_id", UNSET)

        observed_traffic_percent = d.pop("observed_traffic_percent", UNSET)

        _sample_status = d.pop("sample_status", UNSET)
        sample_status: ComparisonCanaryHealthSampleStatus | Unset
        if isinstance(_sample_status, Unset):
            sample_status = UNSET
        else:
            sample_status = check_comparison_canary_health_sample_status(_sample_status)

        comparison_canary_health = cls(
            candidate_deployment_id=candidate_deployment_id,
            predecessor_deployment_id=predecessor_deployment_id,
            status=status,
            hold_rule=hold_rule,
            observation=observation,
            observation_audit_id=observation_audit_id,
            observed_traffic_percent=observed_traffic_percent,
            sample_status=sample_status,
        )

        comparison_canary_health.additional_properties = d
        return comparison_canary_health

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
