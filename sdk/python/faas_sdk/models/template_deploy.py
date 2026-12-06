from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.template_deploy_type import TemplateDeployType, check_template_deploy_type
from ..types import UNSET, Unset

T = TypeVar("T", bound="TemplateDeploy")


@_attrs_define
class TemplateDeploy:
    """How the console deploys a starter that needs no setup (ADR-20261206162856):
    upload GET /v1/templates/{name}/archive, setting runtime and handler
    for a function starter. Present only on such starters, and only while
    the one_click_starters platform flag is on; absent, the starter keeps
    the CLI step.

    """

    type_: TemplateDeployType
    runtime: str | Unset = UNSET
    """The function runtime, e.g. node22. Function starters only."""
    handler: str | Unset = UNSET
    """The function handler. Function starters only."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        type_: str = self.type_

        runtime = self.runtime

        handler = self.handler

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "type": type_,
            }
        )
        if runtime is not UNSET:
            field_dict["runtime"] = runtime
        if handler is not UNSET:
            field_dict["handler"] = handler

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        type_ = check_template_deploy_type(d.pop("type"))

        runtime = d.pop("runtime", UNSET)

        handler = d.pop("handler", UNSET)

        template_deploy = cls(
            type_=type_,
            runtime=runtime,
            handler=handler,
        )

        template_deploy.additional_properties = d
        return template_deploy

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
