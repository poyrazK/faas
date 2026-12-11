from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.image_base_layers_item import ImageBaseLayersItem


T = TypeVar("T", bound="ImageBase")


@_attrs_define
class ImageBase:
    """The app's latest uploaded local image: its manifest digest and the layers a redeploy may leave out with
    reuse_image_base.

    """

    manifest_digest: str
    layers: list[ImageBaseLayersItem]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        manifest_digest = self.manifest_digest

        layers = []
        for layers_item_data in self.layers:
            layers_item = layers_item_data.to_dict()
            layers.append(layers_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "manifest_digest": manifest_digest,
                "layers": layers,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.image_base_layers_item import ImageBaseLayersItem

        d = dict(src_dict)
        manifest_digest = d.pop("manifest_digest")

        layers = []
        _layers = d.pop("layers")
        for layers_item_data in _layers:
            layers_item = ImageBaseLayersItem.from_dict(layers_item_data)

            layers.append(layers_item)

        image_base = cls(
            manifest_digest=manifest_digest,
            layers=layers,
        )

        image_base.additional_properties = d
        return image_base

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
