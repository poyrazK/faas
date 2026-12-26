from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.ai_model_allowances import AIModelAllowances
    from ..models.ai_model_supplier import AIModelSupplier
    from ..models.ai_supplied_model import AISuppliedModel


T = TypeVar("T", bound="AIModelCatalog")


@_attrs_define
class AIModelCatalog:
    """Suppliers, models and allowances."""

    suppliers: list[AIModelSupplier]
    models: list[AISuppliedModel]
    allowances: AIModelAllowances
    """The monthly allowance each paid plan includes, in millicents."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        suppliers = []
        for suppliers_item_data in self.suppliers:
            suppliers_item = suppliers_item_data.to_dict()
            suppliers.append(suppliers_item)

        models = []
        for models_item_data in self.models:
            models_item = models_item_data.to_dict()
            models.append(models_item)

        allowances = self.allowances.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "suppliers": suppliers,
                "models": models,
                "allowances": allowances,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ai_model_allowances import AIModelAllowances
        from ..models.ai_model_supplier import AIModelSupplier
        from ..models.ai_supplied_model import AISuppliedModel

        d = dict(src_dict)
        suppliers = []
        _suppliers = d.pop("suppliers")
        for suppliers_item_data in _suppliers:
            suppliers_item = AIModelSupplier.from_dict(suppliers_item_data)

            suppliers.append(suppliers_item)

        models = []
        _models = d.pop("models")
        for models_item_data in _models:
            models_item = AISuppliedModel.from_dict(models_item_data)

            models.append(models_item)

        allowances = AIModelAllowances.from_dict(d.pop("allowances"))

        ai_model_catalog = cls(
            suppliers=suppliers,
            models=models,
            allowances=allowances,
        )

        ai_model_catalog.additional_properties = d
        return ai_model_catalog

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
