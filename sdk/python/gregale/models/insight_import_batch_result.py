from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_import import InsightImport
    from ..models.insight_import_dropped import InsightImportDropped


T = TypeVar("T", bound="InsightImportBatchResult")


@_attrs_define
class InsightImportBatchResult:
    """The import after a batch."""

    import_: InsightImport
    """One import of event history into an environment."""
    accepted: int
    dropped: InsightImportDropped
    """A batch's events that were not stored."""
    replayed: bool
    """The import already held the batch; nothing was added."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        import_ = self.import_.to_dict()

        accepted = self.accepted

        dropped = self.dropped.to_dict()

        replayed = self.replayed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "import": import_,
                "accepted": accepted,
                "dropped": dropped,
                "replayed": replayed,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_import import InsightImport
        from ..models.insight_import_dropped import InsightImportDropped

        d = dict(src_dict)
        import_ = InsightImport.from_dict(d.pop("import"))

        accepted = d.pop("accepted")

        dropped = InsightImportDropped.from_dict(d.pop("dropped"))

        replayed = d.pop("replayed")

        insight_import_batch_result = cls(
            import_=import_,
            accepted=accepted,
            dropped=dropped,
            replayed=replayed,
        )

        insight_import_batch_result.additional_properties = d
        return insight_import_batch_result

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
