from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.preview_request_lookup import PreviewRequestLookup


T = TypeVar("T", bound="PreviewVerificationDiagnostics")


@_attrs_define
class PreviewVerificationDiagnostics:
    """Signed-in evidence and read-only lookup for an automatic preview check's original failed response."""

    url: str
    lookup: PreviewRequestLookup
    """The app, workload, deployment and request identifiers used to retrieve retained preview diagnostics."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        url = self.url

        lookup = self.lookup.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "url": url,
                "lookup": lookup,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_request_lookup import PreviewRequestLookup

        d = dict(src_dict)
        url = d.pop("url")

        lookup = PreviewRequestLookup.from_dict(d.pop("lookup"))

        preview_verification_diagnostics = cls(
            url=url,
            lookup=lookup,
        )

        preview_verification_diagnostics.additional_properties = d
        return preview_verification_diagnostics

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
