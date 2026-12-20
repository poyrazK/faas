from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_response import DeploymentResponse


T = TypeVar("T", bound="DeploymentListResponse")


@_attrs_define
class DeploymentListResponse:
    """Pass next_cursor unchanged as before on the same endpoint. Use
    next_before only for older servers that omit next_cursor. If both
    are absent, the page is terminal. A full final page can be followed
    by an empty page. A snapshot pins insertion membership only.
    Visibility and deployment state are evaluated on each page.

    """

    items: list[DeploymentResponse]
    next_before: datetime.datetime | None | Unset = UNSET
    production_graph_deployment_id: UUID | Unset = UNSET
    """The app's deployment in the active Production release graph, when requested on an app's first deployment
    page."""
    production_graph_candidate_deployment_id: UUID | Unset = UNSET
    """The app's deployment in the Production canary graph while it is receiving traffic."""
    next_cursor: str | Unset = UNSET
    """Opaque boundary including the last visible deployment's creation time and ID."""
    snapshot: str | Unset = UNSET
    """Opaque insertion snapshot bound to the account, app and filters. Omitted for live history."""
    filters_applied: bool | Unset = UNSET
    """True when the app history API applies a status, environment, since or until filter. Omitted for unfiltered
    and commit-only requests."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_before: None | str | Unset
        if isinstance(self.next_before, Unset):
            next_before = UNSET
        elif isinstance(self.next_before, datetime.datetime):
            next_before = self.next_before.isoformat()
        else:
            next_before = self.next_before

        production_graph_deployment_id: str | Unset = UNSET
        if not isinstance(self.production_graph_deployment_id, Unset):
            production_graph_deployment_id = str(self.production_graph_deployment_id)

        production_graph_candidate_deployment_id: str | Unset = UNSET
        if not isinstance(self.production_graph_candidate_deployment_id, Unset):
            production_graph_candidate_deployment_id = str(self.production_graph_candidate_deployment_id)

        next_cursor = self.next_cursor

        snapshot = self.snapshot

        filters_applied = self.filters_applied

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "items": items,
            }
        )
        if next_before is not UNSET:
            field_dict["next_before"] = next_before
        if production_graph_deployment_id is not UNSET:
            field_dict["production_graph_deployment_id"] = production_graph_deployment_id
        if production_graph_candidate_deployment_id is not UNSET:
            field_dict["production_graph_candidate_deployment_id"] = production_graph_candidate_deployment_id
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor
        if snapshot is not UNSET:
            field_dict["snapshot"] = snapshot
        if filters_applied is not UNSET:
            field_dict["filters_applied"] = filters_applied

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_response import DeploymentResponse

        d = dict(src_dict)
        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = DeploymentResponse.from_dict(items_item_data)

            items.append(items_item)

        def _parse_next_before(data: object) -> datetime.datetime | None | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, str):
                    raise TypeError()
                next_before_type_0 = datetime.datetime.fromisoformat(data)

                return next_before_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(datetime.datetime | None | Unset, data)

        next_before = _parse_next_before(d.pop("next_before", UNSET))

        _production_graph_deployment_id = d.pop("production_graph_deployment_id", UNSET)
        production_graph_deployment_id: UUID | Unset
        if isinstance(_production_graph_deployment_id, Unset):
            production_graph_deployment_id = UNSET
        else:
            production_graph_deployment_id = UUID(_production_graph_deployment_id)

        _production_graph_candidate_deployment_id = d.pop("production_graph_candidate_deployment_id", UNSET)
        production_graph_candidate_deployment_id: UUID | Unset
        if isinstance(_production_graph_candidate_deployment_id, Unset):
            production_graph_candidate_deployment_id = UNSET
        else:
            production_graph_candidate_deployment_id = UUID(_production_graph_candidate_deployment_id)

        next_cursor = d.pop("next_cursor", UNSET)

        snapshot = d.pop("snapshot", UNSET)

        filters_applied = d.pop("filters_applied", UNSET)

        deployment_list_response = cls(
            items=items,
            next_before=next_before,
            production_graph_deployment_id=production_graph_deployment_id,
            production_graph_candidate_deployment_id=production_graph_candidate_deployment_id,
            next_cursor=next_cursor,
            snapshot=snapshot,
            filters_applied=filters_applied,
        )

        deployment_list_response.additional_properties = d
        return deployment_list_response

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
