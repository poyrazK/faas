from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_deploy_plan_canary_preparation_policy import (
    CacheDeployPlanCanaryPreparationPolicy,
    check_cache_deploy_plan_canary_preparation_policy,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_deploy_plan_wake_refill_controls import CacheDeployPlanWakeRefillControls
    from ..models.cache_deploy_plan_wake_refill_evidence import CacheDeployPlanWakeRefillEvidence
    from ..models.cache_wake_refill_impact import CacheWakeRefillImpact


T = TypeVar("T", bound="CacheDeployPlan")


@_attrs_define
class CacheDeployPlan:
    """The public routes and wake policy for automatic cache refresh after a production cutover."""

    enabled: bool
    """Enable the group for future full production cutovers. False removes the saved selection."""
    refill_after_wake: bool | Unset = UNSET
    """Refill missing or near-expiry routes during an existing production wake window."""
    version: str | Unset = UNSET
    """Saved plan version used to identify stale candidate checks."""
    host: str | Unset = UNSET
    """Exact verified production hostname. Defaults to the app's Gregale hostname."""
    rule_ids: list[str] | Unset = UNSET
    """Required when enabled. Distinct rules for exact public GET paths on the same hostname."""
    allow_wake: bool | Unset = False
    retain_previous: bool | Unset = False
    """Keep an eligible previously verified snapshot for undo."""
    notification_channel_ids: list[UUID] | Unset = UNSET
    """Optional Slack or email channels in this account for terminal production refresh failures and actionable
    canary cache holds."""
    canary_preparation_policy: CacheDeployPlanCanaryPreparationPolicy | Unset = UNSET
    """Prepare the saved group at the final production canary step. Omit to refresh after cutover. On preparation
    failure hold the split or continue with regular refresh."""
    wake_refill_controls: CacheDeployPlanWakeRefillControls | Unset = UNSET
    """Per-rule after-wake settings keyed by cache rule ID."""
    wake_refill_evidence: CacheDeployPlanWakeRefillEvidence | Unset = UNSET
    """Completed freshness windows and observed use over the last seven days of the current plan."""
    wake_refill_impact: CacheWakeRefillImpact | Unset = UNSET
    """Refill and wake observations before and after the route was paused."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        enabled = self.enabled

        refill_after_wake = self.refill_after_wake

        version = self.version

        host = self.host

        rule_ids: list[str] | Unset = UNSET
        if not isinstance(self.rule_ids, Unset):
            rule_ids = self.rule_ids

        allow_wake = self.allow_wake

        retain_previous = self.retain_previous

        notification_channel_ids: list[str] | Unset = UNSET
        if not isinstance(self.notification_channel_ids, Unset):
            notification_channel_ids = []
            for notification_channel_ids_item_data in self.notification_channel_ids:
                notification_channel_ids_item = str(notification_channel_ids_item_data)
                notification_channel_ids.append(notification_channel_ids_item)

        canary_preparation_policy: str | Unset = UNSET
        if not isinstance(self.canary_preparation_policy, Unset):
            canary_preparation_policy = self.canary_preparation_policy

        wake_refill_controls: dict[str, Any] | Unset = UNSET
        if not isinstance(self.wake_refill_controls, Unset):
            wake_refill_controls = self.wake_refill_controls.to_dict()

        wake_refill_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.wake_refill_evidence, Unset):
            wake_refill_evidence = self.wake_refill_evidence.to_dict()

        wake_refill_impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.wake_refill_impact, Unset):
            wake_refill_impact = self.wake_refill_impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "enabled": enabled,
            }
        )
        if refill_after_wake is not UNSET:
            field_dict["refill_after_wake"] = refill_after_wake
        if version is not UNSET:
            field_dict["version"] = version
        if host is not UNSET:
            field_dict["host"] = host
        if rule_ids is not UNSET:
            field_dict["rule_ids"] = rule_ids
        if allow_wake is not UNSET:
            field_dict["allow_wake"] = allow_wake
        if retain_previous is not UNSET:
            field_dict["retain_previous"] = retain_previous
        if notification_channel_ids is not UNSET:
            field_dict["notification_channel_ids"] = notification_channel_ids
        if canary_preparation_policy is not UNSET:
            field_dict["canary_preparation_policy"] = canary_preparation_policy
        if wake_refill_controls is not UNSET:
            field_dict["wake_refill_controls"] = wake_refill_controls
        if wake_refill_evidence is not UNSET:
            field_dict["wake_refill_evidence"] = wake_refill_evidence
        if wake_refill_impact is not UNSET:
            field_dict["wake_refill_impact"] = wake_refill_impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_deploy_plan_wake_refill_controls import CacheDeployPlanWakeRefillControls
        from ..models.cache_deploy_plan_wake_refill_evidence import CacheDeployPlanWakeRefillEvidence
        from ..models.cache_wake_refill_impact import CacheWakeRefillImpact

        d = dict(src_dict)
        enabled = d.pop("enabled")

        refill_after_wake = d.pop("refill_after_wake", UNSET)

        version = d.pop("version", UNSET)

        host = d.pop("host", UNSET)

        rule_ids = cast(list[str], d.pop("rule_ids", UNSET))

        allow_wake = d.pop("allow_wake", UNSET)

        retain_previous = d.pop("retain_previous", UNSET)

        _notification_channel_ids = d.pop("notification_channel_ids", UNSET)
        notification_channel_ids: list[UUID] | Unset = UNSET
        if _notification_channel_ids is not UNSET:
            notification_channel_ids = []
            for notification_channel_ids_item_data in _notification_channel_ids:
                notification_channel_ids_item = UUID(notification_channel_ids_item_data)

                notification_channel_ids.append(notification_channel_ids_item)

        _canary_preparation_policy = d.pop("canary_preparation_policy", UNSET)
        canary_preparation_policy: CacheDeployPlanCanaryPreparationPolicy | Unset
        if isinstance(_canary_preparation_policy, Unset):
            canary_preparation_policy = UNSET
        else:
            canary_preparation_policy = check_cache_deploy_plan_canary_preparation_policy(_canary_preparation_policy)

        _wake_refill_controls = d.pop("wake_refill_controls", UNSET)
        wake_refill_controls: CacheDeployPlanWakeRefillControls | Unset
        if isinstance(_wake_refill_controls, Unset):
            wake_refill_controls = UNSET
        else:
            wake_refill_controls = CacheDeployPlanWakeRefillControls.from_dict(_wake_refill_controls)

        _wake_refill_evidence = d.pop("wake_refill_evidence", UNSET)
        wake_refill_evidence: CacheDeployPlanWakeRefillEvidence | Unset
        if isinstance(_wake_refill_evidence, Unset):
            wake_refill_evidence = UNSET
        else:
            wake_refill_evidence = CacheDeployPlanWakeRefillEvidence.from_dict(_wake_refill_evidence)

        _wake_refill_impact = d.pop("wake_refill_impact", UNSET)
        wake_refill_impact: CacheWakeRefillImpact | Unset
        if isinstance(_wake_refill_impact, Unset):
            wake_refill_impact = UNSET
        else:
            wake_refill_impact = CacheWakeRefillImpact.from_dict(_wake_refill_impact)

        cache_deploy_plan = cls(
            enabled=enabled,
            refill_after_wake=refill_after_wake,
            version=version,
            host=host,
            rule_ids=rule_ids,
            allow_wake=allow_wake,
            retain_previous=retain_previous,
            notification_channel_ids=notification_channel_ids,
            canary_preparation_policy=canary_preparation_policy,
            wake_refill_controls=wake_refill_controls,
            wake_refill_evidence=wake_refill_evidence,
            wake_refill_impact=wake_refill_impact,
        )

        cache_deploy_plan.additional_properties = d
        return cache_deploy_plan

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
