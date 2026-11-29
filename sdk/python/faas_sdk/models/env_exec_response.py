from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.env_exec_response_variables import EnvExecResponseVariables


T = TypeVar("T", bound="EnvExecResponse")


@_attrs_define
class EnvExecResponse:
    """The values `gregale env exec` sets for a non-production environment: plain values merged under sealed ones, as at
    runtime (ADR-20261128195037 §3). Never cached.

    """

    app: str
    scope: str
    variables: EnvExecResponseVariables
    """Every variable of the scope; sealed values win over plain ones."""
    sealed_keys: list[str]
    """The keys whose values were sealed, sorted."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        scope = self.scope

        variables = self.variables.to_dict()

        sealed_keys = self.sealed_keys

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "scope": scope,
                "variables": variables,
                "sealed_keys": sealed_keys,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.env_exec_response_variables import EnvExecResponseVariables

        d = dict(src_dict)
        app = d.pop("app")

        scope = d.pop("scope")

        variables = EnvExecResponseVariables.from_dict(d.pop("variables"))

        sealed_keys = cast(list[str], d.pop("sealed_keys"))

        env_exec_response = cls(
            app=app,
            scope=scope,
            variables=variables,
            sealed_keys=sealed_keys,
        )

        env_exec_response.additional_properties = d
        return env_exec_response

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
