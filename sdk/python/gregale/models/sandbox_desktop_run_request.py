from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_desktop_run_request_inputs import SandboxDesktopRunRequestInputs


T = TypeVar("T", bound="SandboxDesktopRunRequest")


@_attrs_define
class SandboxDesktopRunRequest:
    """A goal for a model to work through in an open sandbox session, and the model integration that pays for it."""

    integration_id: str
    model: str
    goal: str | Unset = UNSET
    schema: Any | Unset = UNSET
    max_steps: int | Unset = UNSET
    view: str | Unset = UNSET
    confirm: str | Unset = UNSET
    recipe: str | Unset = UNSET
    inputs: SandboxDesktopRunRequestInputs | Unset = UNSET
    skip_answer: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        integration_id = self.integration_id

        model = self.model

        goal = self.goal

        schema = self.schema

        max_steps = self.max_steps

        view = self.view

        confirm = self.confirm

        recipe = self.recipe

        inputs: dict[str, Any] | Unset = UNSET
        if not isinstance(self.inputs, Unset):
            inputs = self.inputs.to_dict()

        skip_answer = self.skip_answer

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "integration_id": integration_id,
                "model": model,
            }
        )
        if goal is not UNSET:
            field_dict["goal"] = goal
        if schema is not UNSET:
            field_dict["schema"] = schema
        if max_steps is not UNSET:
            field_dict["max_steps"] = max_steps
        if view is not UNSET:
            field_dict["view"] = view
        if confirm is not UNSET:
            field_dict["confirm"] = confirm
        if recipe is not UNSET:
            field_dict["recipe"] = recipe
        if inputs is not UNSET:
            field_dict["inputs"] = inputs
        if skip_answer is not UNSET:
            field_dict["skip_answer"] = skip_answer

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_desktop_run_request_inputs import SandboxDesktopRunRequestInputs

        d = dict(src_dict)
        integration_id = d.pop("integration_id")

        model = d.pop("model")

        goal = d.pop("goal", UNSET)

        schema = d.pop("schema", UNSET)

        max_steps = d.pop("max_steps", UNSET)

        view = d.pop("view", UNSET)

        confirm = d.pop("confirm", UNSET)

        recipe = d.pop("recipe", UNSET)

        _inputs = d.pop("inputs", UNSET)
        inputs: SandboxDesktopRunRequestInputs | Unset
        if isinstance(_inputs, Unset):
            inputs = UNSET
        else:
            inputs = SandboxDesktopRunRequestInputs.from_dict(_inputs)

        skip_answer = d.pop("skip_answer", UNSET)

        sandbox_desktop_run_request = cls(
            integration_id=integration_id,
            model=model,
            goal=goal,
            schema=schema,
            max_steps=max_steps,
            view=view,
            confirm=confirm,
            recipe=recipe,
            inputs=inputs,
            skip_answer=skip_answer,
        )

        sandbox_desktop_run_request.additional_properties = d
        return sandbox_desktop_run_request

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
