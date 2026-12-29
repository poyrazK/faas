from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.request_analytics_telemetry_gap import RequestAnalyticsTelemetryGap, check_request_analytics_telemetry_gap
from ..models.request_analytics_timeseries_response_bucket import (
    RequestAnalyticsTimeseriesResponseBucket,
    check_request_analytics_timeseries_response_bucket,
)
from ..models.request_analytics_timeseries_response_group_by import (
    RequestAnalyticsTimeseriesResponseGroupBy,
    check_request_analytics_timeseries_response_group_by,
)
from ..models.request_analytics_timeseries_response_method import (
    RequestAnalyticsTimeseriesResponseMethod,
    check_request_analytics_timeseries_response_method,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.request_analytics_timeseries_point import RequestAnalyticsTimeseriesPoint
    from ..models.request_analytics_timeseries_series import RequestAnalyticsTimeseriesSeries
    from ..models.request_analytics_window_totals import RequestAnalyticsWindowTotals


T = TypeVar("T", bound="RequestAnalyticsTimeseriesResponse")


@_attrs_define
class RequestAnalyticsTimeseriesResponse:
    """Zero-filled UTC request analytics for
    `GET /v1/apps/{slug}/analytics/timeseries`. The effective window is
    half-open [from, until) and bounded by plan retention.

    """

    slug: str
    since: str
    """Effective series lookback after retention clamping."""
    from_: datetime.datetime
    """First instant represented by the series."""
    until: datetime.datetime
    """Exclusive end instant represented by the series."""
    window_clamped: bool
    """Indicates the series start was limited by plan retention."""
    bucket: RequestAnalyticsTimeseriesResponseBucket
    """UTC bucket size."""
    points: list[RequestAnalyticsTimeseriesPoint]
    as_of: datetime.datetime
    """UTC time when the series response was assembled."""
    route: str | Unset = UNSET
    """Exact bounded route-label filter when a route-level series was requested."""
    method: RequestAnalyticsTimeseriesResponseMethod | Unset = UNSET
    """Exact method filter when a route-level series was requested."""
    window_totals: RequestAnalyticsWindowTotals | Unset = UNSET
    """Whole-window totals for the selected route and method. Percentiles are computed over the combined request
    population."""
    group_by: RequestAnalyticsTimeseriesResponseGroupBy | Unset = UNSET
    status: str | Unset = UNSET
    """The `status` filter the series was read with (a code or a class); absent when the series counts every
    status."""
    country: str | Unset = UNSET
    """The `country` filter the series was read with, if any."""
    consumer_id: str | Unset = UNSET
    """The `consumer_id` filter the series was read with, if any."""
    unlisted_requests: int | Unset = UNSET
    """Requests of the series window whose country or consumer was not kept; the filtered series can be short by up
    to this many. Absent when it is zero."""
    series: list[RequestAnalyticsTimeseriesSeries] | Unset = UNSET
    telemetry_complete: bool | Unset = UNSET
    """Same as on the analytics overview: true when every gateway delivered the series window, judged up to two
    minutes before `as_of`."""
    telemetry_gaps: list[RequestAnalyticsTelemetryGap] | Unset = UNSET
    """Why requests in the series window may be missing. Empty or absent when the window is complete."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        slug = self.slug

        since = self.since

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        window_clamped = self.window_clamped

        bucket: str = self.bucket

        points = []
        for points_item_data in self.points:
            points_item = points_item_data.to_dict()
            points.append(points_item)

        as_of = self.as_of.isoformat()

        route = self.route

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        window_totals: dict[str, Any] | Unset = UNSET
        if not isinstance(self.window_totals, Unset):
            window_totals = self.window_totals.to_dict()

        group_by: str | Unset = UNSET
        if not isinstance(self.group_by, Unset):
            group_by = self.group_by

        status = self.status

        country = self.country

        consumer_id = self.consumer_id

        unlisted_requests = self.unlisted_requests

        series: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.series, Unset):
            series = []
            for series_item_data in self.series:
                series_item = series_item_data.to_dict()
                series.append(series_item)

        telemetry_complete = self.telemetry_complete

        telemetry_gaps: list[str] | Unset = UNSET
        if not isinstance(self.telemetry_gaps, Unset):
            telemetry_gaps = []
            for telemetry_gaps_item_data in self.telemetry_gaps:
                telemetry_gaps_item: str = telemetry_gaps_item_data
                telemetry_gaps.append(telemetry_gaps_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "slug": slug,
                "since": since,
                "from": from_,
                "until": until,
                "window_clamped": window_clamped,
                "bucket": bucket,
                "points": points,
                "as_of": as_of,
            }
        )
        if route is not UNSET:
            field_dict["route"] = route
        if method is not UNSET:
            field_dict["method"] = method
        if window_totals is not UNSET:
            field_dict["window_totals"] = window_totals
        if group_by is not UNSET:
            field_dict["group_by"] = group_by
        if status is not UNSET:
            field_dict["status"] = status
        if country is not UNSET:
            field_dict["country"] = country
        if consumer_id is not UNSET:
            field_dict["consumer_id"] = consumer_id
        if unlisted_requests is not UNSET:
            field_dict["unlisted_requests"] = unlisted_requests
        if series is not UNSET:
            field_dict["series"] = series
        if telemetry_complete is not UNSET:
            field_dict["telemetry_complete"] = telemetry_complete
        if telemetry_gaps is not UNSET:
            field_dict["telemetry_gaps"] = telemetry_gaps

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.request_analytics_timeseries_point import RequestAnalyticsTimeseriesPoint
        from ..models.request_analytics_timeseries_series import RequestAnalyticsTimeseriesSeries
        from ..models.request_analytics_window_totals import RequestAnalyticsWindowTotals

        d = dict(src_dict)
        slug = d.pop("slug")

        since = d.pop("since")

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        window_clamped = d.pop("window_clamped")

        bucket = check_request_analytics_timeseries_response_bucket(d.pop("bucket"))

        points = []
        _points = d.pop("points")
        for points_item_data in _points:
            points_item = RequestAnalyticsTimeseriesPoint.from_dict(points_item_data)

            points.append(points_item)

        as_of = datetime.datetime.fromisoformat(d.pop("as_of"))

        route = d.pop("route", UNSET)

        _method = d.pop("method", UNSET)
        method: RequestAnalyticsTimeseriesResponseMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_request_analytics_timeseries_response_method(_method)

        _window_totals = d.pop("window_totals", UNSET)
        window_totals: RequestAnalyticsWindowTotals | Unset
        if isinstance(_window_totals, Unset):
            window_totals = UNSET
        else:
            window_totals = RequestAnalyticsWindowTotals.from_dict(_window_totals)

        _group_by = d.pop("group_by", UNSET)
        group_by: RequestAnalyticsTimeseriesResponseGroupBy | Unset
        if isinstance(_group_by, Unset):
            group_by = UNSET
        else:
            group_by = check_request_analytics_timeseries_response_group_by(_group_by)

        status = d.pop("status", UNSET)

        country = d.pop("country", UNSET)

        consumer_id = d.pop("consumer_id", UNSET)

        unlisted_requests = d.pop("unlisted_requests", UNSET)

        _series = d.pop("series", UNSET)
        series: list[RequestAnalyticsTimeseriesSeries] | Unset = UNSET
        if _series is not UNSET:
            series = []
            for series_item_data in _series:
                series_item = RequestAnalyticsTimeseriesSeries.from_dict(series_item_data)

                series.append(series_item)

        telemetry_complete = d.pop("telemetry_complete", UNSET)

        _telemetry_gaps = d.pop("telemetry_gaps", UNSET)
        telemetry_gaps: list[RequestAnalyticsTelemetryGap] | Unset = UNSET
        if _telemetry_gaps is not UNSET:
            telemetry_gaps = []
            for telemetry_gaps_item_data in _telemetry_gaps:
                telemetry_gaps_item = check_request_analytics_telemetry_gap(telemetry_gaps_item_data)

                telemetry_gaps.append(telemetry_gaps_item)

        request_analytics_timeseries_response = cls(
            slug=slug,
            since=since,
            from_=from_,
            until=until,
            window_clamped=window_clamped,
            bucket=bucket,
            points=points,
            as_of=as_of,
            route=route,
            method=method,
            window_totals=window_totals,
            group_by=group_by,
            status=status,
            country=country,
            consumer_id=consumer_id,
            unlisted_requests=unlisted_requests,
            series=series,
            telemetry_complete=telemetry_complete,
            telemetry_gaps=telemetry_gaps,
        )

        request_analytics_timeseries_response.additional_properties = d
        return request_analytics_timeseries_response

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
