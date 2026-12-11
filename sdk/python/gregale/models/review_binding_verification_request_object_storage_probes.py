from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.restored_object_probe import RestoredObjectProbe


T = TypeVar("T", bound="ReviewBindingVerificationRequestObjectStorageProbes")


@_attrs_define
class ReviewBindingVerificationRequestObjectStorageProbes:
    """Checked restore probes keyed by managed binding prefix. Inputs must match the stored release policy and are omitted
    from the response.

    """

    additional_properties: dict[str, RestoredObjectProbe] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:

        field_dict: dict[str, Any] = {}
        for prop_name, prop in self.additional_properties.items():
            field_dict[prop_name] = prop.to_dict()

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.restored_object_probe import RestoredObjectProbe

        d = dict(src_dict)
        review_binding_verification_request_object_storage_probes = cls()

        additional_properties = {}
        for prop_name, prop_dict in d.items():
            additional_property = RestoredObjectProbe.from_dict(prop_dict)

            additional_properties[prop_name] = additional_property

        review_binding_verification_request_object_storage_probes.additional_properties = additional_properties
        return review_binding_verification_request_object_storage_probes

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> RestoredObjectProbe:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: RestoredObjectProbe) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
