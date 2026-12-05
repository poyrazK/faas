from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.route_release_verdict_status import RouteReleaseVerdictStatus, check_route_release_verdict_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_release_verdict_signal import RouteReleaseVerdictSignal


T = TypeVar("T", bound="RouteReleaseVerdict")


@_attrs_define
class RouteReleaseVerdict:
    """Advisory assessment using the current configured route budget and complete observed minutes shared by both releases."""

    status: RouteReleaseVerdictStatus
    reason: str
    shared_minutes: int
    signals: list[RouteReleaseVerdictSignal]
    budget_source: str | Unset = UNSET
    budget_revision: int | Unset = UNSET
    minimum_shared_minutes: int | Unset = UNSET
    """Shared settled minutes required before evaluating the budget."""
    telemetry_gaps: list[str] | Unset = UNSET
    """Reasons the selected window could not be confirmed, including pending ingestion or missing coverage."""
    from_: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET
    baseline_requests: int | Unset = UNSET
    candidate_requests: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        reason = self.reason

        shared_minutes = self.shared_minutes

        signals = []
        for signals_item_data in self.signals:
            signals_item = signals_item_data.to_dict()
            signals.append(signals_item)

        budget_source = self.budget_source

        budget_revision = self.budget_revision

        minimum_shared_minutes = self.minimum_shared_minutes

        telemetry_gaps: list[str] | Unset = UNSET
        if not isinstance(self.telemetry_gaps, Unset):
            telemetry_gaps = self.telemetry_gaps

        from_: str | Unset = UNSET
        if not isinstance(self.from_, Unset):
            from_ = self.from_.isoformat()

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        baseline_requests = self.baseline_requests

        candidate_requests = self.candidate_requests

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "reason": reason,
                "shared_minutes": shared_minutes,
                "signals": signals,
            }
        )
        if budget_source is not UNSET:
            field_dict["budget_source"] = budget_source
        if budget_revision is not UNSET:
            field_dict["budget_revision"] = budget_revision
        if minimum_shared_minutes is not UNSET:
            field_dict["minimum_shared_minutes"] = minimum_shared_minutes
        if telemetry_gaps is not UNSET:
            field_dict["telemetry_gaps"] = telemetry_gaps
        if from_ is not UNSET:
            field_dict["from"] = from_
        if until is not UNSET:
            field_dict["until"] = until
        if baseline_requests is not UNSET:
            field_dict["baseline_requests"] = baseline_requests
        if candidate_requests is not UNSET:
            field_dict["candidate_requests"] = candidate_requests

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_verdict_signal import RouteReleaseVerdictSignal

        d = dict(src_dict)
        status = check_route_release_verdict_status(d.pop("status"))

        reason = d.pop("reason")

        shared_minutes = d.pop("shared_minutes")

        signals = []
        _signals = d.pop("signals")
        for signals_item_data in _signals:
            signals_item = RouteReleaseVerdictSignal.from_dict(signals_item_data)

            signals.append(signals_item)

        budget_source = d.pop("budget_source", UNSET)

        budget_revision = d.pop("budget_revision", UNSET)

        minimum_shared_minutes = d.pop("minimum_shared_minutes", UNSET)

        telemetry_gaps = cast(list[str], d.pop("telemetry_gaps", UNSET))

        _from_ = d.pop("from", UNSET)
        from_: datetime.datetime | Unset
        if isinstance(_from_, Unset):
            from_ = UNSET
        else:
            from_ = datetime.datetime.fromisoformat(_from_)

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        baseline_requests = d.pop("baseline_requests", UNSET)

        candidate_requests = d.pop("candidate_requests", UNSET)

        route_release_verdict = cls(
            status=status,
            reason=reason,
            shared_minutes=shared_minutes,
            signals=signals,
            budget_source=budget_source,
            budget_revision=budget_revision,
            minimum_shared_minutes=minimum_shared_minutes,
            telemetry_gaps=telemetry_gaps,
            from_=from_,
            until=until,
            baseline_requests=baseline_requests,
            candidate_requests=candidate_requests,
        )

        route_release_verdict.additional_properties = d
        return route_release_verdict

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
