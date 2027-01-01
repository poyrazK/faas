from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="SandboxBrowserRunRecipe")


@_attrs_define
class SandboxBrowserRunRecipe:
    """How the repeat of a saved browser run went."""

    name: str
    revision: int
    steps: int
    state: str
    stopped_at_step: int | Unset = UNSET
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        revision = self.revision

        steps = self.steps

        state = self.state

        stopped_at_step = self.stopped_at_step

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "revision": revision,
                "steps": steps,
                "state": state,
            }
        )
        if stopped_at_step is not UNSET:
            field_dict["stopped_at_step"] = stopped_at_step
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        revision = d.pop("revision")

        steps = d.pop("steps")

        state = d.pop("state")

        stopped_at_step = d.pop("stopped_at_step", UNSET)

        reason = d.pop("reason", UNSET)

        sandbox_browser_run_recipe = cls(
            name=name,
            revision=revision,
            steps=steps,
            state=state,
            stopped_at_step=stopped_at_step,
            reason=reason,
        )

        sandbox_browser_run_recipe.additional_properties = d
        return sandbox_browser_run_recipe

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
