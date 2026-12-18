from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.org_get_project_insight_event_catalog_response_200_events_item import (
        OrgGetProjectInsightEventCatalogResponse200EventsItem,
    )


T = TypeVar("T", bound="OrgGetProjectInsightEventCatalogResponse200")


@_attrs_define
class OrgGetProjectInsightEventCatalogResponse200:
    from_: datetime.datetime
    until: datetime.datetime
    events: list[OrgGetProjectInsightEventCatalogResponse200EventsItem]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "events": events,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.org_get_project_insight_event_catalog_response_200_events_item import (
            OrgGetProjectInsightEventCatalogResponse200EventsItem,
        )

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = OrgGetProjectInsightEventCatalogResponse200EventsItem.from_dict(events_item_data)

            events.append(events_item)

        org_get_project_insight_event_catalog_response_200 = cls(
            from_=from_,
            until=until,
            events=events,
        )

        org_get_project_insight_event_catalog_response_200.additional_properties = d
        return org_get_project_insight_event_catalog_response_200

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
