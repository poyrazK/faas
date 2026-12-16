from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_route_observation import PreviewRouteObservation
    from ..models.preview_route_production import PreviewRouteProduction
    from ..models.preview_route_publication import PreviewRoutePublication


T = TypeVar("T", bound="PreviewRouteComparison")


@_attrs_define
class PreviewRouteComparison:
    """The verdict and recorded responses from checking the same route on two preview deployments."""

    app_id: str
    workload_app_id: str
    before: PreviewRouteObservation
    """An HTTP observation tied to one deployment and commit."""
    after: PreviewRouteObservation
    """An HTTP observation tied to one deployment and commit."""
    recovered: bool
    """The selected release returned a 2xx response."""
    comparison_url: str
    publication: PreviewRoutePublication | Unset = UNSET
    """The tracking result for a preview route comparison handed off to a release."""
    production: PreviewRouteProduction | Unset = UNSET
    """Production serving evidence associated with the verified preview route."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = self.app_id

        workload_app_id = self.workload_app_id

        before = self.before.to_dict()

        after = self.after.to_dict()

        recovered = self.recovered

        comparison_url = self.comparison_url

        publication: dict[str, Any] | Unset = UNSET
        if not isinstance(self.publication, Unset):
            publication = self.publication.to_dict()

        production: dict[str, Any] | Unset = UNSET
        if not isinstance(self.production, Unset):
            production = self.production.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "workload_app_id": workload_app_id,
                "before": before,
                "after": after,
                "recovered": recovered,
                "comparison_url": comparison_url,
            }
        )
        if publication is not UNSET:
            field_dict["publication"] = publication
        if production is not UNSET:
            field_dict["production"] = production

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_route_observation import PreviewRouteObservation
        from ..models.preview_route_production import PreviewRouteProduction
        from ..models.preview_route_publication import PreviewRoutePublication

        d = dict(src_dict)
        app_id = d.pop("app_id")

        workload_app_id = d.pop("workload_app_id")

        before = PreviewRouteObservation.from_dict(d.pop("before"))

        after = PreviewRouteObservation.from_dict(d.pop("after"))

        recovered = d.pop("recovered")

        comparison_url = d.pop("comparison_url")

        _publication = d.pop("publication", UNSET)
        publication: PreviewRoutePublication | Unset
        if isinstance(_publication, Unset):
            publication = UNSET
        else:
            publication = PreviewRoutePublication.from_dict(_publication)

        _production = d.pop("production", UNSET)
        production: PreviewRouteProduction | Unset
        if isinstance(_production, Unset):
            production = UNSET
        else:
            production = PreviewRouteProduction.from_dict(_production)

        preview_route_comparison = cls(
            app_id=app_id,
            workload_app_id=workload_app_id,
            before=before,
            after=after,
            recovered=recovered,
            comparison_url=comparison_url,
            publication=publication,
            production=production,
        )

        preview_route_comparison.additional_properties = d
        return preview_route_comparison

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
