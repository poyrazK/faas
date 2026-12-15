from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.debug_compare_before_after_request import DebugCompareBeforeAfterRequest
    from ..models.debug_compare_rollout_stage_request import DebugCompareRolloutStageRequest
    from ..models.debug_compare_saved_windows import DebugCompareSavedWindows


T = TypeVar("T", bound="DebugCompareRequest")


@_attrs_define
class DebugCompareRequest:
    """POST body for /v1/apps/{slug}/debug/compare."""

    source: UUID
    """Source deployment id."""
    mirror: UUID
    """Mirror deployment id."""
    route: None | str | Unset = UNSET
    """Optional exact-match route filter."""
    since: None | str | Unset = UNSET
    """Lookback duration (e.g. '24h'). Defaults to 1h for a shared window or 30m per side with before_after."""
    until: None | str | Unset = UNSET
    """Window end (RFC3339). Defaults to the settled telemetry cutoff for a shared window."""
    before_after: DebugCompareBeforeAfterRequest | Unset = UNSET
    """Supply both RFC3339 ends for manual windows or leave both empty to use a recorded full handoff."""
    rollout_stage: DebugCompareRolloutStageRequest | Unset = UNSET
    """List recorded stages, select an exact stage ID, select the latest occurrence of a step, or use an empty
    object for the latest recorded stage."""
    windows: DebugCompareSavedWindows | Unset = UNSET
    """Exact effective windows from an earlier comparison. Replaces since and until."""
    trace_breakdown: bool | Unset = UNSET
    """Include the slow-request trace breakdown for one exact route. Requires route and a comparison window."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source = str(self.source)

        mirror = str(self.mirror)

        route: None | str | Unset
        if isinstance(self.route, Unset):
            route = UNSET
        else:
            route = self.route

        since: None | str | Unset
        if isinstance(self.since, Unset):
            since = UNSET
        else:
            since = self.since

        until: None | str | Unset
        if isinstance(self.until, Unset):
            until = UNSET
        else:
            until = self.until

        before_after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before_after, Unset):
            before_after = self.before_after.to_dict()

        rollout_stage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollout_stage, Unset):
            rollout_stage = self.rollout_stage.to_dict()

        windows: dict[str, Any] | Unset = UNSET
        if not isinstance(self.windows, Unset):
            windows = self.windows.to_dict()

        trace_breakdown = self.trace_breakdown

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "mirror": mirror,
            }
        )
        if route is not UNSET:
            field_dict["route"] = route
        if since is not UNSET:
            field_dict["since"] = since
        if until is not UNSET:
            field_dict["until"] = until
        if before_after is not UNSET:
            field_dict["before_after"] = before_after
        if rollout_stage is not UNSET:
            field_dict["rollout_stage"] = rollout_stage
        if windows is not UNSET:
            field_dict["windows"] = windows
        if trace_breakdown is not UNSET:
            field_dict["trace_breakdown"] = trace_breakdown

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.debug_compare_before_after_request import DebugCompareBeforeAfterRequest
        from ..models.debug_compare_rollout_stage_request import DebugCompareRolloutStageRequest
        from ..models.debug_compare_saved_windows import DebugCompareSavedWindows

        d = dict(src_dict)
        source = UUID(d.pop("source"))

        mirror = UUID(d.pop("mirror"))

        def _parse_route(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        route = _parse_route(d.pop("route", UNSET))

        def _parse_since(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        since = _parse_since(d.pop("since", UNSET))

        def _parse_until(data: object) -> None | str | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            return cast(None | str | Unset, data)

        until = _parse_until(d.pop("until", UNSET))

        _before_after = d.pop("before_after", UNSET)
        before_after: DebugCompareBeforeAfterRequest | Unset
        if isinstance(_before_after, Unset):
            before_after = UNSET
        else:
            before_after = DebugCompareBeforeAfterRequest.from_dict(_before_after)

        _rollout_stage = d.pop("rollout_stage", UNSET)
        rollout_stage: DebugCompareRolloutStageRequest | Unset
        if isinstance(_rollout_stage, Unset):
            rollout_stage = UNSET
        else:
            rollout_stage = DebugCompareRolloutStageRequest.from_dict(_rollout_stage)

        _windows = d.pop("windows", UNSET)
        windows: DebugCompareSavedWindows | Unset
        if isinstance(_windows, Unset):
            windows = UNSET
        else:
            windows = DebugCompareSavedWindows.from_dict(_windows)

        trace_breakdown = d.pop("trace_breakdown", UNSET)

        debug_compare_request = cls(
            source=source,
            mirror=mirror,
            route=route,
            since=since,
            until=until,
            before_after=before_after,
            rollout_stage=rollout_stage,
            windows=windows,
            trace_breakdown=trace_breakdown,
        )

        debug_compare_request.additional_properties = d
        return debug_compare_request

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
