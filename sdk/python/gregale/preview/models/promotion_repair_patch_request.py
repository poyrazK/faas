from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.promotion_repair_patch_request_fixture import PromotionRepairPatchRequestFixture


T = TypeVar("T", bound="PromotionRepairPatchRequest")


@_attrs_define
class PromotionRepairPatchRequest:
    """A proposed source edit to validate against a recorded promotion failure."""

    patch: str | Unset = UNSET
    """Git unified diff."""
    propose: bool | Unset = UNSET
    """Restore and verify the handler from the recorded passing release."""
    fixture: PromotionRepairPatchRequestFixture | Unset = UNSET
    """Optional synthetic test values."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        patch = self.patch

        propose = self.propose

        fixture: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fixture, Unset):
            fixture = self.fixture.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if patch is not UNSET:
            field_dict["patch"] = patch
        if propose is not UNSET:
            field_dict["propose"] = propose
        if fixture is not UNSET:
            field_dict["fixture"] = fixture

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.promotion_repair_patch_request_fixture import PromotionRepairPatchRequestFixture

        d = dict(src_dict)
        patch = d.pop("patch", UNSET)

        propose = d.pop("propose", UNSET)

        _fixture = d.pop("fixture", UNSET)
        fixture: PromotionRepairPatchRequestFixture | Unset
        if isinstance(_fixture, Unset):
            fixture = UNSET
        else:
            fixture = PromotionRepairPatchRequestFixture.from_dict(_fixture)

        promotion_repair_patch_request = cls(
            patch=patch,
            propose=propose,
            fixture=fixture,
        )

        promotion_repair_patch_request.additional_properties = d
        return promotion_repair_patch_request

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
