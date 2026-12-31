from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.edge_waf_field_exclusion import EdgeWAFFieldExclusion


T = TypeVar("T", bound="EdgeWAFExclusionsRequest")


@_attrs_define
class EdgeWAFExclusionsRequest:
    """CRS rule IDs and field exclusions to add to and remove from a kind=waf rule's exclude_rule_ids and exclude_fields."""

    add: list[int] | Unset = UNSET
    remove: list[int] | Unset = UNSET
    add_fields: list[EdgeWAFFieldExclusion] | Unset = UNSET
    remove_fields: list[EdgeWAFFieldExclusion] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        add: list[int] | Unset = UNSET
        if not isinstance(self.add, Unset):
            add = self.add

        remove: list[int] | Unset = UNSET
        if not isinstance(self.remove, Unset):
            remove = self.remove

        add_fields: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.add_fields, Unset):
            add_fields = []
            for add_fields_item_data in self.add_fields:
                add_fields_item = add_fields_item_data.to_dict()
                add_fields.append(add_fields_item)

        remove_fields: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.remove_fields, Unset):
            remove_fields = []
            for remove_fields_item_data in self.remove_fields:
                remove_fields_item = remove_fields_item_data.to_dict()
                remove_fields.append(remove_fields_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if add is not UNSET:
            field_dict["add"] = add
        if remove is not UNSET:
            field_dict["remove"] = remove
        if add_fields is not UNSET:
            field_dict["add_fields"] = add_fields
        if remove_fields is not UNSET:
            field_dict["remove_fields"] = remove_fields

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.edge_waf_field_exclusion import EdgeWAFFieldExclusion

        d = dict(src_dict)
        add = cast(list[int], d.pop("add", UNSET))

        remove = cast(list[int], d.pop("remove", UNSET))

        _add_fields = d.pop("add_fields", UNSET)
        add_fields: list[EdgeWAFFieldExclusion] | Unset = UNSET
        if _add_fields is not UNSET:
            add_fields = []
            for add_fields_item_data in _add_fields:
                add_fields_item = EdgeWAFFieldExclusion.from_dict(add_fields_item_data)

                add_fields.append(add_fields_item)

        _remove_fields = d.pop("remove_fields", UNSET)
        remove_fields: list[EdgeWAFFieldExclusion] | Unset = UNSET
        if _remove_fields is not UNSET:
            remove_fields = []
            for remove_fields_item_data in _remove_fields:
                remove_fields_item = EdgeWAFFieldExclusion.from_dict(remove_fields_item_data)

                remove_fields.append(remove_fields_item)

        edge_waf_exclusions_request = cls(
            add=add,
            remove=remove,
            add_fields=add_fields,
            remove_fields=remove_fields,
        )

        edge_waf_exclusions_request.additional_properties = d
        return edge_waf_exclusions_request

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
