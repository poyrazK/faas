from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.secret_group_link import SecretGroupLink


T = TypeVar("T", bound="SecretGroupLinksResponse")


@_attrs_define
class SecretGroupLinksResponse:
    """One secret group's links."""

    group: str
    links: list[SecretGroupLink]
    limit: int
    """The SecretGroupLinkCountMax limit."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        group = self.group

        links = []
        for links_item_data in self.links:
            links_item = links_item_data.to_dict()
            links.append(links_item)

        limit = self.limit

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "group": group,
                "links": links,
                "limit": limit,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_group_link import SecretGroupLink

        d = dict(src_dict)
        group = d.pop("group")

        links = []
        _links = d.pop("links")
        for links_item_data in _links:
            links_item = SecretGroupLink.from_dict(links_item_data)

            links.append(links_item)

        limit = d.pop("limit")

        secret_group_links_response = cls(
            group=group,
            links=links,
            limit=limit,
        )

        secret_group_links_response.additional_properties = d
        return secret_group_links_response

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
