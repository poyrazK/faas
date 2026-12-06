from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.template_view_category import TemplateViewCategory, check_template_view_category
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.template_deploy import TemplateDeploy


T = TypeVar("T", bound="TemplateView")


@_attrs_define
class TemplateView:
    """A starter template entry from GET /v1/templates."""

    name: str
    """The template name — matches the CLI's template names verbatim."""
    category: TemplateViewCategory
    """Customer-facing group label (templates.CategoryFor)."""
    description: str
    """One-line customer-facing blurb."""
    deploy: TemplateDeploy | Unset = UNSET
    """How the console deploys a starter that needs no setup (ADR-20261206162856):
    upload GET /v1/templates/{name}/archive, setting runtime and handler
    for a function starter. Present only on such starters, and only while
    the one_click_starters platform flag is on; absent, the starter keeps
    the CLI step.
    """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        category: str = self.category

        description = self.description

        deploy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.deploy, Unset):
            deploy = self.deploy.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "category": category,
                "description": description,
            }
        )
        if deploy is not UNSET:
            field_dict["deploy"] = deploy

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.template_deploy import TemplateDeploy

        d = dict(src_dict)
        name = d.pop("name")

        category = check_template_view_category(d.pop("category"))

        description = d.pop("description")

        _deploy = d.pop("deploy", UNSET)
        deploy: TemplateDeploy | Unset
        if isinstance(_deploy, Unset):
            deploy = UNSET
        else:
            deploy = TemplateDeploy.from_dict(_deploy)

        template_view = cls(
            name=name,
            category=category,
            description=description,
            deploy=deploy,
        )

        template_view.additional_properties = d
        return template_view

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
