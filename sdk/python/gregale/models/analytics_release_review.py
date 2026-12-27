from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.analytics_release_review_summary_kind import (
    AnalyticsReleaseReviewSummaryKind,
    check_analytics_release_review_summary_kind,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.funnel_deployment_comparison_evidence import FunnelDeploymentComparisonEvidence
    from ..models.funnel_release_comparison_evidence import FunnelReleaseComparisonEvidence
    from ..models.insight_funnel import InsightFunnel
    from ..models.insight_funnel_request import InsightFunnelRequest
    from ..models.insight_requests import InsightRequests
    from ..models.retention_release_evidence import RetentionReleaseEvidence


T = TypeVar("T", bound="AnalyticsReleaseReview")


@_attrs_define
class AnalyticsReleaseReview:
    """Analytics release review."""

    id: UUID
    flag: str
    config_version: int
    report_name: str
    created_at: datetime.datetime
    report_key: str
    requested_from: datetime.datetime
    kind: AnalyticsReleaseReviewSummaryKind | Unset = UNSET
    """Older funnel reviews may omit the kind."""
    release_id: UUID | Unset = UNSET
    """Release ID for a saved release comparison."""
    app: str | Unset = UNSET
    """App slug for a saved deploy comparison."""
    change_id: UUID | Unset = UNSET
    """Deploy ID from the deployment-changes list for a saved deploy comparison."""
    query: InsightFunnelRequest | Unset = UNSET
    """A funnel query."""
    funnel: InsightFunnel | Unset = UNSET
    """A funnel result with its optional live cohort comparison."""
    requests: InsightRequests | Unset = UNSET
    """Request telemetry by flag value."""
    retention: RetentionReleaseEvidence | Unset = UNSET
    """Retention release evidence."""
    release_comparison: FunnelReleaseComparisonEvidence | Unset = UNSET
    """An exact before-and-after funnel comparison observed at a fixed time."""
    deployment_comparison: FunnelDeploymentComparisonEvidence | Unset = UNSET
    """A before-and-after funnel around a deploy, observed at a fixed time."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        flag = self.flag

        config_version = self.config_version

        report_name = self.report_name

        created_at = self.created_at.isoformat()

        report_key = self.report_key

        requested_from = self.requested_from.isoformat()

        kind: str | Unset = UNSET
        if not isinstance(self.kind, Unset):
            kind = self.kind

        release_id: str | Unset = UNSET
        if not isinstance(self.release_id, Unset):
            release_id = str(self.release_id)

        app = self.app

        change_id: str | Unset = UNSET
        if not isinstance(self.change_id, Unset):
            change_id = str(self.change_id)

        query: dict[str, Any] | Unset = UNSET
        if not isinstance(self.query, Unset):
            query = self.query.to_dict()

        funnel: dict[str, Any] | Unset = UNSET
        if not isinstance(self.funnel, Unset):
            funnel = self.funnel.to_dict()

        requests: dict[str, Any] | Unset = UNSET
        if not isinstance(self.requests, Unset):
            requests = self.requests.to_dict()

        retention: dict[str, Any] | Unset = UNSET
        if not isinstance(self.retention, Unset):
            retention = self.retention.to_dict()

        release_comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.release_comparison, Unset):
            release_comparison = self.release_comparison.to_dict()

        deployment_comparison: dict[str, Any] | Unset = UNSET
        if not isinstance(self.deployment_comparison, Unset):
            deployment_comparison = self.deployment_comparison.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "flag": flag,
                "config_version": config_version,
                "report_name": report_name,
                "created_at": created_at,
                "report_key": report_key,
                "requested_from": requested_from,
            }
        )
        if kind is not UNSET:
            field_dict["kind"] = kind
        if release_id is not UNSET:
            field_dict["release_id"] = release_id
        if app is not UNSET:
            field_dict["app"] = app
        if change_id is not UNSET:
            field_dict["change_id"] = change_id
        if query is not UNSET:
            field_dict["query"] = query
        if funnel is not UNSET:
            field_dict["funnel"] = funnel
        if requests is not UNSET:
            field_dict["requests"] = requests
        if retention is not UNSET:
            field_dict["retention"] = retention
        if release_comparison is not UNSET:
            field_dict["release_comparison"] = release_comparison
        if deployment_comparison is not UNSET:
            field_dict["deployment_comparison"] = deployment_comparison

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.funnel_deployment_comparison_evidence import FunnelDeploymentComparisonEvidence
        from ..models.funnel_release_comparison_evidence import FunnelReleaseComparisonEvidence
        from ..models.insight_funnel import InsightFunnel
        from ..models.insight_funnel_request import InsightFunnelRequest
        from ..models.insight_requests import InsightRequests
        from ..models.retention_release_evidence import RetentionReleaseEvidence

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        flag = d.pop("flag")

        config_version = d.pop("config_version")

        report_name = d.pop("report_name")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        report_key = d.pop("report_key")

        requested_from = datetime.datetime.fromisoformat(d.pop("requested_from"))

        _kind = d.pop("kind", UNSET)
        kind: AnalyticsReleaseReviewSummaryKind | Unset
        if isinstance(_kind, Unset):
            kind = UNSET
        else:
            kind = check_analytics_release_review_summary_kind(_kind)

        _release_id = d.pop("release_id", UNSET)
        release_id: UUID | Unset
        if isinstance(_release_id, Unset):
            release_id = UNSET
        else:
            release_id = UUID(_release_id)

        app = d.pop("app", UNSET)

        _change_id = d.pop("change_id", UNSET)
        change_id: UUID | Unset
        if isinstance(_change_id, Unset):
            change_id = UNSET
        else:
            change_id = UUID(_change_id)

        _query = d.pop("query", UNSET)
        query: InsightFunnelRequest | Unset
        if isinstance(_query, Unset):
            query = UNSET
        else:
            query = InsightFunnelRequest.from_dict(_query)

        _funnel = d.pop("funnel", UNSET)
        funnel: InsightFunnel | Unset
        if isinstance(_funnel, Unset):
            funnel = UNSET
        else:
            funnel = InsightFunnel.from_dict(_funnel)

        _requests = d.pop("requests", UNSET)
        requests: InsightRequests | Unset
        if isinstance(_requests, Unset):
            requests = UNSET
        else:
            requests = InsightRequests.from_dict(_requests)

        _retention = d.pop("retention", UNSET)
        retention: RetentionReleaseEvidence | Unset
        if isinstance(_retention, Unset):
            retention = UNSET
        else:
            retention = RetentionReleaseEvidence.from_dict(_retention)

        _release_comparison = d.pop("release_comparison", UNSET)
        release_comparison: FunnelReleaseComparisonEvidence | Unset
        if isinstance(_release_comparison, Unset):
            release_comparison = UNSET
        else:
            release_comparison = FunnelReleaseComparisonEvidence.from_dict(_release_comparison)

        _deployment_comparison = d.pop("deployment_comparison", UNSET)
        deployment_comparison: FunnelDeploymentComparisonEvidence | Unset
        if isinstance(_deployment_comparison, Unset):
            deployment_comparison = UNSET
        else:
            deployment_comparison = FunnelDeploymentComparisonEvidence.from_dict(_deployment_comparison)

        analytics_release_review = cls(
            id=id,
            flag=flag,
            config_version=config_version,
            report_name=report_name,
            created_at=created_at,
            report_key=report_key,
            requested_from=requested_from,
            kind=kind,
            release_id=release_id,
            app=app,
            change_id=change_id,
            query=query,
            funnel=funnel,
            requests=requests,
            retention=retention,
            release_comparison=release_comparison,
            deployment_comparison=deployment_comparison,
        )

        analytics_release_review.additional_properties = d
        return analytics_release_review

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
