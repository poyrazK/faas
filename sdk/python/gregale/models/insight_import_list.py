from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_import import InsightImport
    from ..models.insight_import_allowance import InsightImportAllowance
    from ..models.insight_import_names import InsightImportNames


T = TypeVar("T", bound="InsightImportList")


@_attrs_define
class InsightImportList:
    """An environment's event history imports, newest first."""

    imports: list[InsightImport]
    allowance: InsightImportAllowance
    """The account's import allowance for the calendar month (UTC), separate from its monthly event quota."""
    earliest: datetime.datetime
    """The earliest event time an import can hold now."""
    names: InsightImportNames
    """The event names and property keys an environment holds. An import adds no new one past events_max or
    properties_max; live events may."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        imports = []
        for imports_item_data in self.imports:
            imports_item = imports_item_data.to_dict()
            imports.append(imports_item)

        allowance = self.allowance.to_dict()

        earliest = self.earliest.isoformat()

        names = self.names.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "imports": imports,
                "allowance": allowance,
                "earliest": earliest,
                "names": names,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_import import InsightImport
        from ..models.insight_import_allowance import InsightImportAllowance
        from ..models.insight_import_names import InsightImportNames

        d = dict(src_dict)
        imports = []
        _imports = d.pop("imports")
        for imports_item_data in _imports:
            imports_item = InsightImport.from_dict(imports_item_data)

            imports.append(imports_item)

        allowance = InsightImportAllowance.from_dict(d.pop("allowance"))

        earliest = datetime.datetime.fromisoformat(d.pop("earliest"))

        names = InsightImportNames.from_dict(d.pop("names"))

        insight_import_list = cls(
            imports=imports,
            allowance=allowance,
            earliest=earliest,
            names=names,
        )

        insight_import_list.additional_properties = d
        return insight_import_list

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
