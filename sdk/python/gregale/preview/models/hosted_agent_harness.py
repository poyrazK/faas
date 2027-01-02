from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_harness_models import HostedAgentHarnessModels


T = TypeVar("T", bound="HostedAgentHarness")


@_attrs_define
class HostedAgentHarness:
    """A Gregale harness preset, or an image and the command it runs."""

    preset: str | Unset = UNSET
    image: str | Unset = UNSET
    run: list[str] | Unset = UNSET
    models: HostedAgentHarnessModels | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preset = self.preset

        image = self.image

        run: list[str] | Unset = UNSET
        if not isinstance(self.run, Unset):
            run = self.run

        models: dict[str, Any] | Unset = UNSET
        if not isinstance(self.models, Unset):
            models = self.models.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if preset is not UNSET:
            field_dict["preset"] = preset
        if image is not UNSET:
            field_dict["image"] = image
        if run is not UNSET:
            field_dict["run"] = run
        if models is not UNSET:
            field_dict["models"] = models

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_harness_models import HostedAgentHarnessModels

        d = dict(src_dict)
        preset = d.pop("preset", UNSET)

        image = d.pop("image", UNSET)

        run = cast(list[str], d.pop("run", UNSET))

        _models = d.pop("models", UNSET)
        models: HostedAgentHarnessModels | Unset
        if isinstance(_models, Unset):
            models = UNSET
        else:
            models = HostedAgentHarnessModels.from_dict(_models)

        hosted_agent_harness = cls(
            preset=preset,
            image=image,
            run=run,
            models=models,
        )

        hosted_agent_harness.additional_properties = d
        return hosted_agent_harness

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
