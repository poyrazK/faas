from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_task_response import AppTaskResponse


T = TypeVar("T", bound="RedisSessionResponse")


@_attrs_define
class RedisSessionResponse:
    """An interactive connection to a cache and the one-time credential that attaches to it."""

    cache: str
    app: str
    read_only: bool
    address: str
    task: AppTaskResponse
    """App-scoped receipt for a deployment-attached command. Scheduler lease
    data, rootfs storage keys, and image digests are intentionally omitted.
    """
    environment: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cache = self.cache

        app = self.app

        read_only = self.read_only

        address = self.address

        task = self.task.to_dict()

        environment = self.environment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cache": cache,
                "app": app,
                "read_only": read_only,
                "address": address,
                "task": task,
            }
        )
        if environment is not UNSET:
            field_dict["environment"] = environment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_task_response import AppTaskResponse

        d = dict(src_dict)
        cache = d.pop("cache")

        app = d.pop("app")

        read_only = d.pop("read_only")

        address = d.pop("address")

        task = AppTaskResponse.from_dict(d.pop("task"))

        environment = d.pop("environment", UNSET)

        redis_session_response = cls(
            cache=cache,
            app=app,
            read_only=read_only,
            address=address,
            task=task,
            environment=environment,
        )

        redis_session_response.additional_properties = d
        return redis_session_response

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
