from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.canary_cache_recovery import CanaryCacheRecovery
    from ..models.comparison_canary_advance_guard import ComparisonCanaryAdvanceGuard
    from ..models.profile_gate_override import ProfileGateOverride
    from ..models.rollout_decision import RolloutDecision


T = TypeVar("T", bound="AdvanceCanaryRequest")


@_attrs_define
class AdvanceCanaryRequest:
    """Body for POST /v1/deployments/{id}/canary/advance. expected_step is the persisted canary step observed by the
    progression worker; APID derives the next traffic percentage and rejects stale observations.

    """

    expected_step: int
    """The canary_step the caller read before requesting the next stage."""
    profile_gate_rollback: bool | Unset = False
    """Reserved for the lease-bound internal worker. Public requests reject true. Rollback intent cannot fall back
    to promotion when gate context changes."""
    profile_gate_override: ProfileGateOverride | Unset = UNSET
    """Audited customer exception bound to the current profiling policy revision."""
    decision: RolloutDecision | Unset = UNSET
    """Evidence behind one decision about a rollout: why a canary stage advanced, is held, or was aborted. Worker
    decisions contain aggregates. Control-plane decisions can also include retained-event evidence."""
    comparison_advance: ComparisonCanaryAdvanceGuard | Unset = UNSET
    """Exact reviewed candidate step, traffic split and intended next stage of an accepted balanced comparison."""
    cache_recovery: CanaryCacheRecovery | Unset = UNSET
    """One recovery choice for a failed preparation on this release."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        expected_step = self.expected_step

        profile_gate_rollback = self.profile_gate_rollback

        profile_gate_override: dict[str, Any] | Unset = UNSET
        if not isinstance(self.profile_gate_override, Unset):
            profile_gate_override = self.profile_gate_override.to_dict()

        decision: dict[str, Any] | Unset = UNSET
        if not isinstance(self.decision, Unset):
            decision = self.decision.to_dict()

        comparison_advance: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_advance, Unset):
            comparison_advance = self.comparison_advance.to_dict()

        cache_recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cache_recovery, Unset):
            cache_recovery = self.cache_recovery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "expected_step": expected_step,
            }
        )
        if profile_gate_rollback is not UNSET:
            field_dict["profile_gate_rollback"] = profile_gate_rollback
        if profile_gate_override is not UNSET:
            field_dict["profile_gate_override"] = profile_gate_override
        if decision is not UNSET:
            field_dict["decision"] = decision
        if comparison_advance is not UNSET:
            field_dict["comparison_advance"] = comparison_advance
        if cache_recovery is not UNSET:
            field_dict["cache_recovery"] = cache_recovery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.canary_cache_recovery import CanaryCacheRecovery
        from ..models.comparison_canary_advance_guard import ComparisonCanaryAdvanceGuard
        from ..models.profile_gate_override import ProfileGateOverride
        from ..models.rollout_decision import RolloutDecision

        d = dict(src_dict)
        expected_step = d.pop("expected_step")

        profile_gate_rollback = d.pop("profile_gate_rollback", UNSET)

        _profile_gate_override = d.pop("profile_gate_override", UNSET)
        profile_gate_override: ProfileGateOverride | Unset
        if isinstance(_profile_gate_override, Unset):
            profile_gate_override = UNSET
        else:
            profile_gate_override = ProfileGateOverride.from_dict(_profile_gate_override)

        _decision = d.pop("decision", UNSET)
        decision: RolloutDecision | Unset
        if isinstance(_decision, Unset):
            decision = UNSET
        else:
            decision = RolloutDecision.from_dict(_decision)

        _comparison_advance = d.pop("comparison_advance", UNSET)
        comparison_advance: ComparisonCanaryAdvanceGuard | Unset
        if isinstance(_comparison_advance, Unset):
            comparison_advance = UNSET
        else:
            comparison_advance = ComparisonCanaryAdvanceGuard.from_dict(_comparison_advance)

        _cache_recovery = d.pop("cache_recovery", UNSET)
        cache_recovery: CanaryCacheRecovery | Unset
        if isinstance(_cache_recovery, Unset):
            cache_recovery = UNSET
        else:
            cache_recovery = CanaryCacheRecovery.from_dict(_cache_recovery)

        advance_canary_request = cls(
            expected_step=expected_step,
            profile_gate_rollback=profile_gate_rollback,
            profile_gate_override=profile_gate_override,
            decision=decision,
            comparison_advance=comparison_advance,
            cache_recovery=cache_recovery,
        )

        advance_canary_request.additional_properties = d
        return advance_canary_request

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
