from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.route_release_verdict import RouteReleaseVerdict
    from ..models.route_traffic_window import RouteTrafficWindow


T = TypeVar("T", bound="RouteReleaseComparison")


@_attrs_define
class RouteReleaseComparison:
    """Observed traffic and an optional advisory verdict for an exact baseline and candidate deployment pair."""

    baseline_deployment_id: UUID
    candidate_deployment_id: UUID
    baseline: RouteTrafficWindow
    """Half-open comparison window with independent coverage. The request count, error rate and p95 are omitted if
    the full window is unavailable."""
    candidate: RouteTrafficWindow
    """Half-open comparison window with independent coverage. The request count, error rate and p95 are omitted if
    the full window is unavailable."""
    verdict: RouteReleaseVerdict | Unset = UNSET
    """Advisory assessment using the current configured route budget and complete observed minutes shared by both
    releases."""
    evidence_sha256: str | Unset = UNSET
    """Digest of the settled comparison evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        baseline_deployment_id = str(self.baseline_deployment_id)

        candidate_deployment_id = str(self.candidate_deployment_id)

        baseline = self.baseline.to_dict()

        candidate = self.candidate.to_dict()

        verdict: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verdict, Unset):
            verdict = self.verdict.to_dict()

        evidence_sha256 = self.evidence_sha256

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "baseline_deployment_id": baseline_deployment_id,
                "candidate_deployment_id": candidate_deployment_id,
                "baseline": baseline,
                "candidate": candidate,
            }
        )
        if verdict is not UNSET:
            field_dict["verdict"] = verdict
        if evidence_sha256 is not UNSET:
            field_dict["evidence_sha256"] = evidence_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_verdict import RouteReleaseVerdict
        from ..models.route_traffic_window import RouteTrafficWindow

        d = dict(src_dict)
        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        candidate_deployment_id = UUID(d.pop("candidate_deployment_id"))

        baseline = RouteTrafficWindow.from_dict(d.pop("baseline"))

        candidate = RouteTrafficWindow.from_dict(d.pop("candidate"))

        _verdict = d.pop("verdict", UNSET)
        verdict: RouteReleaseVerdict | Unset
        if isinstance(_verdict, Unset):
            verdict = UNSET
        else:
            verdict = RouteReleaseVerdict.from_dict(_verdict)

        evidence_sha256 = d.pop("evidence_sha256", UNSET)

        route_release_comparison = cls(
            baseline_deployment_id=baseline_deployment_id,
            candidate_deployment_id=candidate_deployment_id,
            baseline=baseline,
            candidate=candidate,
            verdict=verdict,
            evidence_sha256=evidence_sha256,
        )

        route_release_comparison.additional_properties = d
        return route_release_comparison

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
